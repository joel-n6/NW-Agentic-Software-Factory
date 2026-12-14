"""Record one predeclared synthetic delivery at a time, without provider access."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import tarfile
import time

FIXTURE = Path(__file__).with_name("check-supervised-gateway.py")
CASES = ("cold-a", "warm-a", "cold-b", "warm-b")
DIGEST = re.compile("[a-f0-9]{64}")


def projection(receipt, archive_sha, revision, fmt):
    delivery = receipt["delivery"]
    exported = delivery["redacted_owner_export"]
    result = exported["delivery"]
    distribution = receipt["distribution"]
    if not (receipt["synthetic_only"] is True and distribution["archive_sha256"] == archive_sha
            and distribution["source_revision"] == revision and delivery["git_object_format"] == fmt
            and all(delivery[field] is True for field in ("independent_restore", "cold_restore_check",
                    "enrolled_source_unchanged", "unenrolled_peer_unchanged", "installed_ownership"))
            and exported["state"] == "SUCCEEDED" and exported["kind"] == "delivery"
            and re.fullmatch("[0-9a-f]+", result["candidate_revision"])
            and len(result["candidate_revision"]) == hashlib.new(fmt).digest_size * 2
            and DIGEST.fullmatch(result["recorded_verification_sha256"])
            and DIGEST.fullmatch(result["recorded_bundle_sha256"])):
        raise ValueError("incomplete handoff proof")
    return {key: result[key] for key in ("candidate_revision", "recorded_verification_sha256",
                                         "recorded_bundle_sha256")}


def stages(stderr):
    return [value.decode() for value in re.findall(
        rb"(?m)^SYNTHETIC_PROGRESS (launch_unconfirmed|worker_observed|files_verified|profile_verified|review|upstream)$",
        stderr)]


def record(path, row):
    with path.open("x", encoding="utf-8") as stream:
        json.dump(row, stream, sort_keys=True)
        stream.write("\n")
        stream.flush()
        os.fsync(stream.fileno())


def run_fixture(command, timeout=900, grace=90):
    # Interrupt the Python driver first so it can cancel work, close the
    # installation and remove its guest bridge before we reap descendants.
    with subprocess.Popen(command, start_new_session=True, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE) as child:
        try:
            stdout, stderr = child.communicate(timeout=timeout)
        except (subprocess.TimeoutExpired, KeyboardInterrupt) as error:
            child.send_signal(signal.SIGINT)
            try:
                _, stderr = child.communicate(timeout=grace)
            except subprocess.TimeoutExpired:
                # Pipes might still be open in descendants.
                stop_group(child.pid)
                _, stderr = child.communicate()
            else:
                # Children with redirected output do not hold our pipes open.
                stop_group(child.pid)
            if isinstance(error, subprocess.TimeoutExpired):
                error.stderr = stderr
            raise
        return subprocess.CompletedProcess(command, child.returncode, stdout, stderr)


def stop_group(pid):
    try:
        os.killpg(pid, signal.SIGKILL)
    except ProcessLookupError:
        pass


def checkout_revision():
    return subprocess.check_output(["git", "rev-parse", "--verify", "HEAD^{commit}"],
                                   cwd=FIXTURE.resolve().parents[1], text=True).strip()


def trial_preference(settings):
    factory, directory = settings
    if not factory.is_absolute() or not directory.is_absolute():
        raise ValueError("use absolute paths for the factory CLI and settings directory")
    # Let the installed CLI validate the owner-only store. Keep its contents out of trial records.
    result = subprocess.run([str(factory), "settings", "show", "--settings", str(directory)],
                            capture_output=True, timeout=15)
    if result.returncode:
        raise ValueError("cannot read the selected installation settings")
    config = json.loads(result.stdout)["config"]
    enabled = config.get("include_git_sha256_trials", False)
    if not isinstance(enabled, bool):
        raise ValueError("invalid Git trial preference")
    return enabled


def run(args):
    root = args.results
    root.mkdir(mode=0o700, exist_ok=True)
    if root.is_symlink() or root.stat().st_uid != os.getuid() or root.stat().st_mode & 0o077:
        raise ValueError("use a private results directory")
    if not DIGEST.fullmatch(args.sha256) or args.revision != checkout_revision():
        raise ValueError("supply the complete checkout revision and archive digest")
    with args.archive.open("rb") as stream:
        if hashlib.file_digest(stream, "sha256").hexdigest() != args.sha256:
            raise ValueError("archive digest mismatch before trial")
        stream.seek(0)
        with tarfile.open(fileobj=stream, mode="r:gz") as archive:
            revisions = [entry for entry in archive if entry.name == "REVISION"]
            expected = (args.revision + "\n").encode()
            if len(revisions) != 1 or not revisions[0].isfile() or revisions[0].size != len(expected):
                raise ValueError("missing or ambiguous distribution revision")
            with archive.extractfile(revisions[0]) as source:
                if source.read() != expected:
                    raise ValueError("archive revision differs from checkout")
    include_sha256 = trial_preference(args.settings) if args.settings else args.include_sha256
    formats = {case: "sha256" if include_sha256 and case.endswith("-b") else "sha1"
               for case in CASES}
    plan = dict(object_formats=formats, archive_sha256=args.sha256, revision=args.revision, cases=list(CASES),
                fixture_sha256=hashlib.sha256(FIXTURE.read_bytes()).hexdigest(),
                gateway_sha256=hashlib.sha256(args.gateway.read_bytes()).hexdigest())
    if not (root / "plan.json").exists():
        record(root / "plan.json", plan)
    if json.loads((root / "plan.json").read_bytes()) != plan:
        raise ValueError("trial inputs changed")
    fmt = formats[args.case]
    attempt = 2 if args.retry else 1
    for earlier in CASES[:CASES.index(args.case)]:
        prior = root / (earlier + "-1.json")
        if not prior.exists():
            raise ValueError("complete earlier delivery cases in plan order")
        result = json.loads(prior.read_bytes())
        if (result.get("case") != earlier or result.get("attempt") != 1
                or result.get("object_format") != formats[earlier] or result.get("outcome") != "passed"):
            raise ValueError("reconcile the failed series before starting a new one")
    if args.retry and any((root / (later + "-1.start.json")).exists()
                          for later in CASES[CASES.index(args.case)+1:]):
        raise ValueError("a later trial already started")
    if args.retry:
        prior = json.loads((root / (args.case + "-1.json")).read_bytes())
        if prior.get("object_format") != fmt or prior["outcome"] not in ("failed", "timeout", "invalid_receipt"):
            raise ValueError("retry requires a recorded failure")
    prefix = args.case + "-" + str(attempt)
    row = dict(case=args.case, attempt=attempt, object_format=fmt, started_utc=int(time.time()))
    record(root / (prefix + ".start.json"), row)
    try:
        result = run_fixture([sys.executable, "-I", str(FIXTURE), str(args.lima_home), str(args.gateway),
                                 "--public-task-delivery", "--object-format", fmt, "--verified-distribution",
                                 str(args.archive), args.sha256])
        row["stages"] = stages(result.stderr)
        if result.returncode:
            row.update(outcome="failed", exit_code=result.returncode)
        else:
            proof = projection(json.loads(result.stdout), args.sha256, args.revision, fmt)
            row.update(outcome="passed", **proof)
    except subprocess.TimeoutExpired as error:
        row.update(outcome="timeout", stages=stages(error.stderr or b""))
    except OSError:
        row.update(outcome="failed")
    except (KeyError, TypeError, ValueError):
        row.update(outcome="invalid_receipt")
    row["finished_utc"] = int(time.time())
    record(root / (prefix + ".json"), row)
    print(json.dumps(row, sort_keys=True))
    return int(row["outcome"] != "passed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    for name in ("results", "lima_home", "gateway", "archive"):
        parser.add_argument(name, type=Path)
    parser.add_argument("sha256")
    parser.add_argument("revision")
    parser.add_argument("case", choices=CASES)
    source = parser.add_mutually_exclusive_group()
    source.add_argument("--settings", nargs=2, type=Path, metavar=("FACTORY", "DIRECTORY"),
                        help="Read the release trial preference using the installed CLI and its Settings directory")
    source.add_argument("--include-sha256", action="store_true",
                        help="Use Git SHA-256 for both B cases. Set on every invocation in this series.")
    parser.add_argument("--retry", action="store_true")
    raise SystemExit(run(parser.parse_args()))
