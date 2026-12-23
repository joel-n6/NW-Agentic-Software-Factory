"""Recheck an imported test commit without checking it out or running it on the host."""
import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import re
import runpy
import subprocess
import sys
import textwrap

ROOT = Path(__file__).resolve().parents[1]
QUEUE = runpy.run_path(str(ROOT / "scripts/subscription-queue.py"))
WORKER = runpy.run_path(str(QUEUE["BUILDER"]))
read = QUEUE["read_regular"]
sha = WORKER["sha"]
TARGET = WORKER["TARGET"]


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def git(*args):
    result = WORKER["bounded"](["/usr/bin/git", "--no-replace-objects", "-C", str(ROOT), *args],
                               timeout=10, limit=1048576)
    result.check_returncode()
    return result.stdout


def candidate_bytes(base, revision):
    require(re.fullmatch("[0-9a-f]+", revision) and re.fullmatch("[0-9a-f]+", base),
            "expected full commit identities")
    require(git("rev-parse", "--verify", "HEAD").strip() == base.encode(), "wrong base")
    require(git("rev-parse", "--verify", revision + "^{commit}").strip() == revision.encode(),
            "candidate must be a full commit identity")
    headers = git("cat-file", "commit", revision).partition(b"\n\n")[0].split(b"\n")
    require([h for h in headers if h.startswith(b"parent ")] == [b"parent " + base.encode()],
            "candidate must have only the enrolled parent")

    def tree(oid):
        entries = git("ls-tree", "-rzt", oid).split(b"\0")
        # Retain tree entries too, so adding an empty directory cannot pass.
        unchanged = []
        target = None
        for entry in entries[:-1]:
            info, path = entry.split(b"\t", 1)
            if path == b"tests":
                require(info.startswith(b"040000 tree "), "invalid test directory")
            elif path == TARGET.encode():
                require(target is None and info.startswith(b"100644 blob "), "unexpected test mode")
                target = info.split()[-1]
            else:
                unchanged.append(entry)
        require(target and not entries[-1], "missing test")
        return unchanged, target

    original, old = tree(base)
    changed, new = tree(revision)
    require(original == changed and old != new, "candidate must change only the enrolled test")
    return git("cat-file", "blob", new.decode("ascii"))


def exact(raw, expected):
    # Match the worker's encoded bytes, rejecting duplicate or extra fields.
    require(raw == json.dumps(expected).encode(), "inconsistent worker record")


def snapshot(directory, uid, pin, revision):
    require(directory.is_absolute() and directory.resolve() == directory and directory.stat().st_uid == uid
            and not directory.stat().st_mode & 0o077 and uid > 0 and not os.path.lexists(directory / "cancel"),
            "queue unavailable or cancelled")
    actual, issue, scope = QUEUE["fingerprint"](directory, uid)
    require(pin == actual and issue.strip(), "job enrollment changed")
    base = scope["base_revision"]
    before = read(ROOT / TARGET, 8192)
    require(scope == dict(file=TARGET, base_revision=base, preimage_sha256=sha(before)), "scope changed")
    require(isinstance(base, str) and re.fullmatch("[0-9a-f]+", base), "invalid base")
    WORKER["verify_base"](scope)
    folder = directory / "attempt"
    require(folder.resolve() == folder and folder.stat().st_uid == uid and not folder.stat().st_mode & 0o077,
            "invalid attempt directory")
    names = {"request.json", "builder.json", "proposal.txt", "attempt-1.json",
             "attempt-2.json", "attempt-1.txt", "attempt-2.txt"}
    files = {}
    with os.scandir(folder) as entries:
        for entry in entries:
            require(entry.name in names and entry.is_file(follow_symlinks=False), "unexpected attempt entry")
            files[entry.name] = read(folder / entry.name, 8192)
    exact(files["request.json"], dict(criteria=sha(issue), scope_sha256=sha(json.dumps(scope, sort_keys=True).encode()),
          builder_sha256=sha(read(QUEUE["BUILDER"], 131072)), image=WORKER["IMAGE"],
          codex_sha256=WORKER["DIGEST"], auth="chatgpt-keyring"))
    proposal = files["proposal.txt"]
    require(candidate_bytes(base, revision) == proposal, "restored candidate differs from proposal")
    report = json.loads(files["builder.json"])
    count, elapsed = report["attempts"], report["elapsed_seconds"]
    require(type(count) is int and count in (1, 2) and type(elapsed) in (int, float)
            and math.isfinite(elapsed) and elapsed > 0, "invalid attempt count or duration")
    exact(files["builder.json"], dict(model=WORKER["MODEL"], codex_sha256=WORKER["DIGEST"],
          criteria=sha(issue), base=base, proposal_sha256=sha(proposal), elapsed_seconds=elapsed,
          billing="chatgpt-subscription", credit_usage="unknown", attempts=count))
    expected = {"request.json", "builder.json", "proposal.txt"}
    replay = []
    for index in range(1, count + 1):
        record, source = f"attempt-{index}.json", f"attempt-{index}.txt"
        expected.add(record)
        if index < count and source not in files:
            exact(files[record], {"outcome": "invalid syntax"})
            continue
        expected.add(source)
        data = files[source]
        prefix = before + WORKER["FIXTURE"].encode()
        require(data.startswith(prefix) and data == WORKER["render"](before, textwrap.dedent(
            data[len(prefix):].decode("ascii"))), "unexpected test body")
        outcome = json.loads(files[record])["outcome"]
        exact(files[record], dict(proposal_sha256=sha(data), outcome=outcome))
        require((outcome == "passed") == (index == count), "inconsistent attempt sequence")
        replay.append((data, outcome))
    require(set(files) == expected and replay[-1][0] == proposal, "unexpected attempts or final bytes")
    digest = hashlib.sha256()
    for name in sorted(files):
        digest.update(name.encode() + b"\0" + hashlib.sha256(files[name]).digest())
    return replay, dict(base=base, candidate=revision, queue_sha256=pin, criteria=sha(issue),
                        proposal_sha256=sha(proposal), verifier_image=WORKER["IMAGE"],
                        records_sha256=digest.hexdigest(), reported_attempts=count, reported_seconds=elapsed,
                        billing="chatgpt-subscription", credit_usage="unknown")


def verify(directory, uid, pin, revision):
    evidence = snapshot(directory, uid, pin, revision)
    replay, receipt = evidence
    for data, outcome in replay:
        require((WORKER["verify"](ROOT, data) or "passed") == outcome, "verifier outcome changed")
    require(snapshot(directory, uid, pin, revision) == evidence, "evidence changed during verification")
    return dict(receipt, replayed_proposals=len(replay), state="candidate_reproduced")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--job", required=True, type=Path)
    parser.add_argument("--pin", required=True)
    parser.add_argument("--candidate", required=True)
    args = parser.parse_args()
    os.environ.clear()
    os.environ.update(HOME=str(Path.home()), PATH="/usr/local/bin:/usr/bin:/bin",
                      DOCKER_HOST=f"unix://{Path.home()}/.docker/run/docker.sock")
    try:
        print(json.dumps(verify(args.job, os.getuid(), args.pin, args.candidate)))
    except (ValueError, OSError, KeyError, TypeError, OverflowError, SyntaxError, RecursionError,
            subprocess.SubprocessError):
        sys.exit("Candidate verification failed. Retain the job and reconcile before retrying.")
