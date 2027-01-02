"""Deliver a controller-admitted #156 request to the signed-in proposal worker."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import runpy
import time

HERE = Path(__file__).resolve().parent
J = runpy.run_path(str(HERE / "journey_proposal.py"))
QUEUE = J["QUEUE"]
read = QUEUE["read_regular"]
digest = J["digest"]
SCRIPTS = ("journey_worker.py", "journey_dispatch.py", "journey_proposal.py", "subscription-once.py",
           "subscription-queue.py", "build-trial-test.py", "trial_limits.py")


def identity(job, root, base, uid, boot, revision, issued, expires):
    """Compute at admission. The service must retain the expected digest separately."""
    if not base or not boot or not revision or uid <= 0:
        raise ValueError("incomplete admission")
    return dict(version=1, repository="joel-n6/NW-Agentic-Software-Factory", issue=156,
                criteria=J["CRITERIA"], target=J["TARGET"], inputs=J["PINS"], base=base,
                branch="joel/unattended-156-integration", model=J["WORKER"]["MODEL"],
                provider="chatgpt-subscription", attempts=1, uid=uid, boot=boot,
                revision=revision, issued=issued, expires=expires, directory=str(job),
                checkout=str(root), worker={name: digest(read(HERE / name, 131072)) for name in SCRIPTS})


def check_base(root, base):
    result = J["WORKER"]["bounded"](["/usr/bin/git", "-C", str(root), "rev-parse",
                                     "--show-toplevel", "--verify", "HEAD"], timeout=10)
    if result.returncode or result.stdout.splitlines() != [os.fsencode(root), base.encode("ascii")]:
        raise ValueError("stale checkout")
    J["sources"](root)


def dispatch(job, root, expected, *, authorize):
    """The service checks its own durable claim and live policy at each boundary.

    A boot or session mismatch cannot be repaired by the worker. Never reuse a
    claim on a new boot or infer authority from the local receipt.
    """
    uid = os.getuid()
    if (job.resolve() != job or root.resolve() != root or not job.is_dir()
            or job.is_relative_to(root) or job.stat().st_uid != uid or job.stat().st_mode & 0o077):
        raise ValueError("private queue required")
    raw = read(job / "admission.json", 16384)
    if digest(raw) != expected:
        raise ValueError("admission changed")
    grant = json.loads(raw)
    boot = QUEUE["boot_id"]()
    if grant != identity(job, root, grant["base"], uid, boot, grant["revision"],
                         grant["issued"], grant["expires"]):
        raise ValueError("wrong boot or worker inputs")
    start, end = (datetime.strptime(grant[k], "%Y-%m-%dT%H:%M:%SZ").replace(
        tzinfo=timezone.utc).timestamp() for k in ("issued", "expires"))
    if not 0 < end - start <= 86400:
        raise ValueError("invalid epoch")
    deadline = time.monotonic() + end - time.time()
    issue = read(job / "issue.txt", 4096)
    if digest(issue) != J["CRITERIA"]:
        raise ValueError("criteria changed")

    def guard():
        if (os.path.lexists(job / "cancel") or read(job / "admission.json", 16384) != raw
                or read(job / "issue.txt", 4096) != issue or QUEUE["boot_id"]() != boot
                or QUEUE["console_user"]() != uid):
            raise ValueError("revoked or session changed")
        if authorize(expected) is not True:
            raise ValueError("controller denied dispatch")
        # Readiness and authorization can take time. Validate the checkout
        # again at each guarded effect, including the durable claim.
        check_base(root, grant["base"])
        now = time.time()
        remaining = min(end - now, deadline - time.monotonic())
        if now < start or remaining <= 0:
            raise ValueError("expired dispatch")
        return remaining

    if os.path.lexists(job / "claimed.json"):
        return "claimed"
    if QUEUE["console_user"]() != uid:
        return "waiting"
    guard()
    if not QUEUE["ready"](J["WORKER"], guard=guard):
        guard()
        return "waiting"
    guard()
    J["attempt"](job, root, issue, enrollment=expected, guard=guard)
    guard()
    return "verified_local_proposal"
