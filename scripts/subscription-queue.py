"""One pinned subscription proposal. Neither role may publish GitHub checks."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[1]
BUILDER = ROOT / "scripts/build-trial-test.py"
DOCKER = "/usr/local/bin/docker"


def fingerprint(directory, uid):
    """Run at enrollment over reviewed input. Pin the result in both launch jobs."""
    issue = (directory / "issue.txt").read_bytes()
    raw = (directory / "scope.json").read_bytes()
    scope = json.loads(raw)
    inputs = [str(uid).encode(), str(directory).encode(), issue, raw, BUILDER.read_bytes(),
              Path(__file__).read_bytes()]
    digest = hashlib.sha256(b"nwaf-subscription-queue-v1")
    for data in inputs:
        digest.update(hashlib.sha256(data).digest())
    return digest.hexdigest(), issue, scope


def boot_id():
    return subprocess.check_output(["/usr/sbin/sysctl", "-n", "kern.bootsessionuuid"],
                                   timeout=5, text=True).strip()


def console_user():
    return os.stat("/dev/console").st_uid


def verify_base(worker, scope):
    # Only the reviewed, detached public checkout may supply the verifier.
    def git(*args):
        return subprocess.check_output(["/usr/bin/git", "-C", str(ROOT), *args],
                                       timeout=10, stderr=subprocess.DEVNULL)

    head = git("rev-parse", "--verify", "HEAD").decode().strip()
    if head != scope["base_revision"]:
        raise ValueError("stale builder checkout")
    for name in (*worker["SOURCES"], "scripts/build-trial-test.py", "scripts/subscription-queue.py"):
        path = ROOT / name
        if path.resolve() != path or git("show", head + ":" + name) != path.read_bytes():
            raise ValueError("checkout inputs changed")


def ready(worker):
    # Never ask the CLI to log in or pull an image from a login agent.
    try:
        result = subprocess.run([DOCKER, "image", "inspect", worker["IMAGE"]],
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10)
        if result.returncode:
            return False
        worker["check_subscription"]()
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return False
    return True


def dispatch(role, directory, uid, expected):
    if (uid <= 0 or os.getuid() != uid or directory.resolve() != directory
            or directory.stat().st_uid != uid or directory.stat().st_mode & 0o077):
        raise ValueError("private operator queue required")
    claim = directory / "attempt"
    if os.path.lexists(claim):
        return "already claimed"
    if os.path.lexists(directory / "cancel"):
        return "cancelled"
    pin, issue, scope = fingerprint(directory, uid)
    if pin != expected:
        raise ValueError("queue inputs changed")
    boot = boot_id()
    if not boot or not all(c in "0123456789abcdefABCDEF-" for c in boot):
        raise ValueError("invalid boot identity")
    ticket = directory / f"waiting-{boot}-{pin}"
    if role == "controller":
        # A boot ticket never consumes a generation attempt or reads a credential.
        ticket.mkdir(mode=0o700, exist_ok=True)
        return "queued"
    if role != "worker":
        raise ValueError("unknown queue role")
    if not ticket.is_dir() or ticket.is_symlink() or console_user() != uid:
        return "waiting for controller or login"
    worker = runpy.run_path(str(BUILDER))
    verify_base(worker, scope)
    if not ready(worker):
        return "waiting for subscription or verifier"
    before = (ROOT / worker["TARGET"]).read_bytes()

    def guard():
        verify_base(worker, scope)
        if (console_user() != uid or not ticket.is_dir() or ticket.is_symlink()
                or boot_id() != boot or os.path.lexists(directory / "cancel")
                or fingerprint(directory, uid)[0] != expected):
            raise ValueError("queue revoked or session changed")

    guard()
    # build creates claim with an exclusive mkdir before the first model call.
    # Preserve failures and interrupted attempts for reconciliation.
    worker["build"](issue, before, scope, worker["sha"](issue), claim, guard=guard)
    return "proposal verified"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("role", choices=("controller", "worker"))
    parser.add_argument("directory", type=Path)
    parser.add_argument("uid", type=int)
    parser.add_argument("pin")
    args = parser.parse_args()
    if sys.platform != "darwin":
        parser.error("requires macOS launchd")
    os.umask(0o077)
    os.environ.clear()
    os.environ.update(HOME=str(Path.home()), PATH="/usr/local/bin:/usr/bin:/bin",
                      DOCKER_HOST=f"unix://{Path.home()}/.docker/run/docker.sock")
    print(dispatch(args.role, args.directory, args.uid, args.pin))
