#!/usr/bin/env python3
"""Opt-in F06 check on two disposable external Dolt servers (macOS arm64)."""

import argparse
import concurrent.futures
import hashlib
import json
import os
from pathlib import Path
import platform
import socket
import subprocess
import tempfile
import time

BEADS_SHA256 = "e657e1f04aedcb4188d923d49cda1f3477aba94175eaae8c4c611fbb04f6fdb7"
DOLT_SHA256 = "831e12cd0d0c59d277fe2e986360e71f26f7c0d683157229ef534af8ca65b27d"
ROOT = Path(__file__).resolve().parent.parent


def verify(executable, digest):
    with executable.open("rb") as f:
        if hashlib.file_digest(f, "sha256").hexdigest() != digest:
            raise RuntimeError("fixture executable digest does not match the qualified release")


class Lab:
    def __init__(self, root, bd, dolt, factory):
        self.root, self.bd, self.dolt, self.factory = root, bd, dolt, factory
        self.processes = []
        home = root / "home"
        home.mkdir(mode=0o700)
        self.env = {
            "PATH": f"{bd.parent}:{dolt.parent}:/usr/bin:/bin",
            "HOME": str(home), "XDG_CONFIG_HOME": str(home), "XDG_CACHE_HOME": str(home),
            "TMPDIR": str(home), "USER": "fixture",
            "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_ALLOW_PROTOCOL": "", "BD_DISABLE_METRICS": "1",
            "BD_OTEL_ENABLED": "false", "BD_NO_HOOKS": "1", "BD_NON_INTERACTIVE": "1",
            "BEADS_DOLT_AUTO_START": "0",
        }
        for option in ["versioncheck.disabled", "metrics.disabled"]:
            self.run(root, dolt, "config", "--global", "--add", option, "true")

    def run(self, cwd, *args, check=True):
        result = subprocess.run([str(arg) for arg in args], cwd=cwd, env=self.env,
                                capture_output=True, text=True, timeout=30)
        if check and result.returncode:
            raise RuntimeError(f"fixture command failed with exit {result.returncode}: {result.stderr[:400]}")
        return result

    def start(self, key):
        work = self.root / f"workspace-{key}"
        store = self.root / f"dolt-{key}"
        work.mkdir(mode=0o700)
        store.mkdir(mode=0o700)
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        with (self.root / f"server-{key}.log").open("w") as out:
            process = subprocess.Popen([
                str(self.dolt), "sql-server", "--host", "127.0.0.1", "--port", str(port), "--data-dir", str(store),
            ], cwd=store, env=self.env, stdout=out, stderr=subprocess.STDOUT)
        self.processes.append(process)
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            if process.poll() is not None:
                raise RuntimeError("disposable Dolt server exited during startup")
            try:
                with socket.create_connection(("127.0.0.1", port), timeout=0.5) as conn:
                    if conn.recv(256):
                        break
            except (ConnectionError, TimeoutError):
                time.sleep(0.1)
        else:
            raise RuntimeError("disposable Dolt server did not start")
        self.run(work, "git", "init", "--template=", "--initial-branch=main")
        self.run(work, "git", "config", "--local", "beads.role", "maintainer")
        self.run(work, self.bd, "--sandbox", "--actor", "fixture", "init", "--prefix", "lab",
                 "--non-interactive", "--skip-agents", "--skip-hooks", "--server", "--external",
                 "--server-host", "127.0.0.1", "--server-port", port)
        metadata = json.loads((work / ".beads/metadata.json").read_text())
        return {
            "scope": {"project_id": "fixture", "repository_id": f"repo-{key}", "source_id": "beads"},
            "workspace": str(work), "beads_project_id": metadata["project_id"], "port": port, "database": "lab",
        }

    def bd_write(self, source, actor, *args, check=True):
        return self.run(source["workspace"], self.bd, "--sandbox", "--json", "--actor", actor, *args, check=check)

    def working_hash(self, source):
        rows = json.loads(self.run(source["workspace"], self.bd, "--readonly", "--sandbox", "--json", "sql",
                                   "SELECT DOLT_HASHOF_DB() AS working_hash").stdout)
        return rows[0]["working_hash"]

    def read(self, config, source, operation, *args, check=True):
        scope = source["scope"]
        return self.run(self.root, self.factory, operation, "--config", config,
                        "--project-id", scope["project_id"], "--repository-id", scope["repository_id"],
                        "--source-id", scope["source_id"], *args, check=check)

    def cleanup(self):
        for process in self.processes:
            if process.poll() is None:
                process.terminate()
        for process in self.processes:
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


def must(condition, explanation):
    if not condition:
        raise RuntimeError(explanation)


def exercise(lab):
    a, b = [lab.start(key) for key in ("a", "b")]
    config = lab.root / "config.json"
    config.write_text(json.dumps({"schema_version": 1, "beads_executable": str(lab.bd), "sources": [a, b]}))

    def ready(source):
        result = json.loads(lab.read(config, source, "ready").stdout)
        must(result["scope"] == source["scope"] and result["mode"] == "read-only",
             "ready result has the wrong source or mode")
        must(result["dolt_version"] == "2.7.3" and result["beads_version"] == "1.3.4",
             "ready result has unqualified tool versions")
        return {entry["id"] for entry in result["issues"]}

    def show(source, bead):
        result = json.loads(lab.read(config, source, "show", "--issue-id", bead).stdout)
        entry, = result["issues"]
        must(result["scope"] == source["scope"] and entry["id"] == bead, "show result crossed an exact source or ID")
        return entry

    for key, source in [("a", a), ("b", b)]:
        for name, extra in [
            ("same", []), ("blocker", []), ("blocked", ["--deps", "lab-blocker"]),
            ("deferred", ["--defer", "+1h"]), ("human", []), ("race", []), ("stale", []),
        ]:
            lab.bd_write(source, "fixture", "create", "--id", f"lab-{name}", f"{key} {name}", *extra)
        lab.bd_write(source, "human", "update", "lab-human", "--claim")
        before = lab.working_hash(source)
        must(ready(source) == {"lab-blocker", "lab-race", "lab-same", "lab-stale"}, "incorrect ready membership")
        must(show(source, "lab-same")["title"] == f"{key} same", "colliding IDs crossed a store")
        must(show(source, "lab-human")["assignee"] == "human", "foreign claim did not round trip")
        must(lab.working_hash(source) == before, "adapter changed the Dolt working root")

    bad_config = lab.root / "wrong-route.json"
    bad_config.write_text(json.dumps({"schema_version": 1, "beads_executable": str(lab.bd),
                                     "sources": [{**a, "port": b["port"]}]}))
    rejected = lab.read(bad_config, a, "ready", check=False)
    must(rejected.returncode != 0 and json.loads(rejected.stderr)["code"] == "conflict",
         "adapter accepted a changed source route")

    foreign = lab.bd_write(a, "other", "update", "lab-human", "--claim", check=False)
    must(foreign.returncode != 0 and show(a, "lab-human")["assignee"] == "human", "foreign claim was displaced")

    # Exercise the upstream write primitives only on these synthetic fixtures.
    actors = ["owner-a", "owner-b"]
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as executor:
        calls = [executor.submit(lab.bd_write, a, actor, "update", "lab-race", "--claim", check=False)
                 for actor in actors]
        winners = [actor for actor, call in zip(actors, calls) if call.result().returncode == 0]
    winner, = winners
    claimed = show(a, "lab-race")
    must(claimed["assignee"] == winner and not show(b, "lab-race").get("assignee"),
         "claim did not preserve store scope or single ownership")
    lab.bd_write(a, winner, "update", "lab-race", "--claim")
    must(show(a, "lab-race")["revision"] == claimed["revision"], "same-owner replay changed revision")
    guard = lab.bd_write(a, winner, "update", "lab-race", "--if-assignee=other", "--if-status=in_progress",
                         "--status=blocked", check=False)
    must(guard.returncode == 13 and show(a, "lab-race")["status"] == "in_progress", "owner/status guard did not fence")

    lab.bd_write(a, "fixture", "update", "lab-race", "--assignee=intervening-owner", "--force")
    must(show(a, "lab-race")["assignee"] == "intervening-owner", "owner transfer did not take effect")
    lab.bd_write(a, "fixture", "update", "lab-race", f"--assignee={winner}", "--force")
    returned = show(a, "lab-race")
    must(returned["assignee"] == winner and returned["status"] == "in_progress"
         and returned["revision"] != claimed["revision"], "the ownership round trip did not change the revision")
    lab.bd_write(a, winner, "update", "lab-race", f"--if-assignee={winner}", "--if-status=in_progress",
                 "--status=blocked")
    must(show(a, "lab-race")["status"] == "blocked", "the stale generation guard did not reproduce")

    must("lab-stale" in ready(a), "the stale-read fixture never began ready")
    lab.bd_write(a, "fixture", "label", "add", "lab-stale", "factory-claim-collision")
    lab.bd_write(a, "fixture", "create", "--id", "lab-decoy", "Different task with the same label")
    lab.bd_write(a, "human", "dep", "add", "lab-stale", "lab-blocker")
    must("lab-stale" not in ready(a), "the dependency did not invalidate readiness")
    lab.bd_write(a, "fixture", "label", "add", "lab-decoy", "factory-claim-collision")
    claimed_by_label = json.loads(lab.bd_write(a, "label-claimer", "ready", "--claim",
                                              "--label=factory-claim-collision").stdout)
    must([issue["id"] for issue in claimed_by_label] == ["lab-decoy"]
         and show(a, "lab-stale")["status"] == "open",
         "the claim filter did not reproduce the different ready issue")
    lab.bd_write(a, "stale-reader", "update", "lab-stale", "--claim")
    must(show(a, "lab-stale")["status"] == "in_progress" and show(b, "lab-stale")["status"] == "open",
         "the pinned stale-readiness failure did not reproduce")

    first_server, _ = lab.processes
    first_server.terminate()
    first_server.wait(timeout=5)
    unavailable = lab.read(config, a, "ready", check=False)
    must(unavailable.returncode != 0 and not unavailable.stdout and json.loads(unavailable.stderr)["code"] == "unknown",
         "an unavailable source looked like a successful empty result")
    must("lab-same" in ready(b) and show(b, "lab-same")["title"] == "b same",
         "an unavailable store interrupted a separate enrollment")
    print("Beads read intake passed on two separate stores, including a one-store outage. "
          "Claim tests reproduced stale readiness, a colliding selector, and a stale ownership generation.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bd", required=True, type=lambda p: Path(p).resolve())
    parser.add_argument("--dolt", required=True, type=lambda p: Path(p).resolve())
    args = parser.parse_args()
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        parser.error("the qualified binaries require macOS arm64")
    verify(args.bd, BEADS_SHA256)
    verify(args.dolt, DOLT_SHA256)
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="factory-beads-check-") as temporary:
        root = Path(temporary).resolve()
        factory = root / "factory-beads"
        test_env = {**os.environ, "FACTORY_BEADS_TEST_BINARY": str(args.bd)}
        subprocess.run(["go", "test", "-count=1", "-run", "^TestQualifiedBeadsReplacementRefusedAfterOpen$",
                        "./internal/adapters/beads"], cwd=ROOT, env=test_env, check=True)
        subprocess.run(["go", "build", "-o", str(factory), "./cmd/factory-beads"], cwd=ROOT, check=True)
        lab = Lab(root, args.bd, args.dolt, factory)
        try:
            exercise(lab)
        finally:
            lab.cleanup()


if __name__ == "__main__":
    main()
