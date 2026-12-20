"""Owner-operated, one-use local #40 proposal. No scheduling or publication."""
import argparse
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import time

HERE = Path(__file__).resolve()
QUEUE = runpy.run_path(str(HERE.with_name("subscription-queue.py")))
WORKER = runpy.run_path(str(QUEUE["BUILDER"]))
ROOT = QUEUE["ROOT"]
read = QUEUE["read_regular"]
sha = WORKER["sha"]
ISSUE = "https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/40"
CRITERIA = WORKER["ISSUE_40"]
TARGET = "tests/test_delivery_fixture_object_format.py"
PREIMAGE = "5ed7739a0563762fdb8736cc5350316764486a72b772c7b5bf12b26ee1ecb6be"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def record(path, data):
    raw = json.dumps(data, sort_keys=True).encode()
    with path.open("xb") as stream:
        stream.write(raw)
        stream.flush()
        os.fsync(stream.fileno())
    parent = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(parent)
    finally:
        os.close(parent)
    return sha(raw)


def timestamp():
    return datetime.now(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def validate_epoch(factory, grant):
    result = subprocess.run([factory, "validate-epoch", "issue-40", grant["issued"], grant["expires"]],
                            capture_output=True, timeout=10)
    require(result.returncode == 0 and result.stdout == b"epoch valid\n", "invalid or expired enrollment")


def inputs(job, base):
    uid = os.getuid()
    require(uid > 0 and job.resolve() == job and job.is_dir() and job.stat().st_uid == uid
            and not job.stat().st_mode & 0o077 and not job.is_relative_to(ROOT), "private job required")
    require(not os.path.lexists(job / "cancel"), "cancelled")
    pin, issue, scope = QUEUE["fingerprint"](job, uid)
    require(sha(issue) == CRITERIA and scope == dict(base_revision=base, file=TARGET, preimage_sha256=PREIMAGE)
            and WORKER["TARGET"] == TARGET, "unapproved task or scope")
    before = read(ROOT / TARGET, 8192)
    require(sha(before) == PREIMAGE, "unexpected test file")
    WORKER["verify_base"](scope)
    return pin, issue, scope, before


def identity(factory, base, pin):
    require(factory.is_absolute() and factory.resolve() == factory, "absolute factory binary required")
    with factory.open("rb") as stream:
        binary = hashlib.file_digest(stream, "sha256").hexdigest()
    return dict(version=1, issue=ISSUE, criteria=CRITERIA, file=TARGET, preimage=PREIMAGE,
                base=base, checkout=str(ROOT), queue=pin, runner=sha(read(HERE, 131072)),
                factory_sha256=binary, max_attempts=2, billing="chatgpt-subscription")


def enroll(job, factory, base, hours):
    pin, _, _, _ = inputs(job, base)
    require(set(os.listdir(job)) == {"issue.txt", "scope.json"}, "fresh job required")
    grant = identity(factory, base, pin)
    issued = timestamp()
    end = datetime.fromisoformat(issued) + timedelta(hours=hours)
    grant.update(issued=issued, expires=end.isoformat().replace("+00:00", "Z"))
    validate_epoch(factory, grant)
    return record(job / "single-run.json", grant)


def execute(job, factory, expected):
    raw = read(job / "single-run.json", 16384)
    require(sha(raw) == expected, "enrollment digest changed")
    grant = json.loads(raw)
    pin, issue, scope, before = inputs(job, grant["base"])
    require(grant == dict(identity(factory, grant["base"], pin), issued=grant["issued"],
                          expires=grant["expires"]), "enrollment inputs changed")
    validate_epoch(factory, grant)
    start = datetime.fromisoformat(grant["issued"]).timestamp()
    end = datetime.fromisoformat(grant["expires"]).timestamp()
    deadline = time.monotonic() + (end - time.time())

    def guard():
        require(QUEUE["console_user"]() == os.getuid(), "operator session required")
        require(read(job / "single-run.json", 16384) == raw and inputs(job, grant["base"])[0] == pin,
                "enrollment changed")
        now = time.time()
        remaining = min(end - now, deadline - time.monotonic())
        require(start <= now and remaining > 0, "enrollment expired or clock changed")
        return remaining

    guard()
    require(not any(os.path.lexists(job / name) for name in ("attempt", "claimed.json", "result.json")),
            "already claimed")
    require(QUEUE["ready"](WORKER, guard=guard), "subscription or verifier unavailable")
    guard()
    # Exclusive creation before generation. Even an interrupted claim consumes this run.
    record(job / "claimed.json", dict(enrollment=expected, started=timestamp()))
    try:
        WORKER["build"](issue, before, scope, CRITERIA, job / "attempt", guard=guard)
        proposal = sha(read(job / "attempt/proposal.txt", 8192))
        guard()
    except BaseException as error:
        record(job / "result.json", dict(enrollment=expected, state="held",
                                         reason=type(error).__name__, finished=timestamp()))
        raise
    return record(job / "result.json", dict(enrollment=expected, state="verified_local_proposal",
                                            proposal_sha256=proposal, finished=timestamp()))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--job", type=Path, required=True)
    parser.add_argument("--factory", type=Path, required=True)
    commands = parser.add_subparsers(dest="command", required=True)
    enrollment = commands.add_parser("enroll")
    enrollment.add_argument("--base", required=True)
    enrollment.add_argument("--hours", type=int, choices=range(1, 25), default=24)
    commands.add_parser("run").add_argument("--enrollment-sha256", required=True)
    args = parser.parse_args()
    if sys.platform != "darwin":
        parser.error("requires a signed-in macOS operator")
    os.umask(0o077)
    home = str(Path.home())
    os.environ.clear()
    os.environ.update(HOME=home, PATH="/usr/local/bin:/usr/bin:/bin",
                      DOCKER_HOST=f"unix://{home}/.docker/run/docker.sock")
    try:
        if args.command == "enroll":
            print(enroll(args.job, args.factory, args.base, args.hours))
        else:
            print(execute(args.job, args.factory, args.enrollment_sha256))
    except (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError) as error:
        parser.exit(1, f"Single run stopped ({type(error).__name__}). Preserve the job and inspect its evidence.\n")
