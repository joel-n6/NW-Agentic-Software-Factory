"""Run from the protected base. Restore only the PR's exact test blob as data."""
import json
from pathlib import Path
import runpy
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[1]
J = runpy.run_path(str(ROOT / "scripts/journey_proposal.py"))


def main(base, head):
    def git(*args):
        return subprocess.check_output(["git", *args], timeout=15)

    for revision in (base, head):
        if (not revision.isalnum() or
                git("rev-parse", "--verify", revision + "^{commit}").decode().strip() != revision):
            raise ValueError("unexpected revision")
    if git("diff", "--no-renames", "--name-only", "-z", base, head) != J["TARGET"].encode() + b"\0":
        raise ValueError("unexpected changed paths")
    blob = head + ":" + J["TARGET"]
    if (not git("ls-tree", head, J["TARGET"]).startswith(b"100644 blob ") or
            int(git("cat-file", "-s", blob)) > 16384):
        raise ValueError("expected a bounded regular test")
    candidate = git("cat-file", "blob", blob)
    J["QUEUE"]["DOCKER"] = "/usr/bin/docker"
    subprocess.run([J["QUEUE"]["DOCKER"], "pull", "--platform=linux/amd64", J["WORKER"]["IMAGE"]],
                   timeout=120, check=True)
    deadline = time.monotonic() + 100
    report = J["replay"](ROOT, candidate, guard=lambda: deadline - time.monotonic())
    print(json.dumps(dict(base=base, head=head, replay=report)))


if __name__ == "__main__":
    main(*sys.argv[1:])
