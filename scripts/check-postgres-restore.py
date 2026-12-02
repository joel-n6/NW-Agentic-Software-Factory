#!/usr/bin/env python3
"""Cold PostgreSQL restore drill for synthetic admissions or a completed delivery."""

import argparse
from contextlib import ExitStack
import hashlib
import json
import os
from pathlib import Path
import platform
import secrets
import shutil
import signal
import socket
import subprocess
import tarfile
import tempfile
import time


SERVER = "1.32.2"
CLI = "1.10.1"
POSTGRES = "18.7"
ASSETS = {
    "temporal": (SERVER, f"temporal_{SERVER}_darwin_arm64.tar.gz",
                 "6c34c8ac087da20234ad90568e9485703af876de6e1be4aa26b6d9fba408b2f0"),
    "cli": (CLI, f"temporal_cli_{CLI}_darwin_arm64.tar.gz",
            "94f7f982b26438e8abbde6000ba471b694be6a2413b31f6162f87a9f9c48c738"),
}
TARGETS = ("a", "b")


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def free_ports(count):
    # Reserve distinct ports during selection. Keep membership below the
    # host's ephemeral range so bootstrap traffic cannot take those ports.
    with ExitStack() as stack:
        bound = []
        for _ in range(count):
            sock = stack.enter_context(socket.socket())
            for attempt in range(100):
                try:
                    sock.bind(("127.0.0.1", 18000 + secrets.randbelow(13000)))
                    break
                except OSError:
                    if attempt == 99:
                        raise RuntimeError("cannot select free loopback ports") from None
            bound.append(sock.getsockname()[1])
        return bound


class Lab:
    def __init__(self, root, args):
        self.root = root
        self.pg = args.pg_bin.resolve(strict=True)
        self.factory = args.factory_bin.resolve(strict=True)
        self.database = root / "pg-original"
        self.pair = root / "pair"
        self.secret = secrets.token_urlsafe(32)
        self.pg_socket = root / "socket"
        self.pg_socket.mkdir()
        self.env = {
            "PATH": os.defpath + ":/opt/homebrew/bin",
            "LC_ALL": "C",
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_CONFIG_NOSYSTEM": "1",
        }
        self.pg_port, self.frontend, *self.service_ports = free_ports(9)
        self.address = f"127.0.0.1:{self.frontend}"
        self.processes = {}

    def run(self, *args, timeout=25, check=True, extra_env=None, input_bytes=None):
        # The only password consumers get the private value in their own
        # environment or through a pipe.
        env = self.env | (extra_env or {})
        result = subprocess.run(args, cwd=self.root, env=env, input=input_bytes, capture_output=True, timeout=timeout)
        if check and result.returncode != 0:
            raise RuntimeError(f"{Path(args[0]).name} failed with exit {result.returncode}")
        return result

    def stage(self, repo, supplied, members):
        version, asset, expected = ASSETS[repo]
        archive = supplied
        if archive is None:
            archive = self.root / asset
            url = f"https://github.com/temporalio/{repo}/releases/download/v{version}/{asset}"
            self.run("curl", "-q", "--proto", "=https", "--proto-redir", "=https", "--fail", "--silent",
                     "--show-error", "--location", "--output", archive, url, timeout=180)
        # Stage from the verified bytes in our private directory, with no
        # general archive extraction or executable selection from the caller.
        path = self.root / f"verified-{repo}.tar.gz"
        with path.open("xb") as dest, archive.open("rb") as src:
            shutil.copyfileobj(src, dest)
        with path.open("rb") as stream:
            require(hashlib.file_digest(stream, "sha256").hexdigest() == expected,
                    f"{repo} archive SHA-256 mismatch")
        with tarfile.open(path) as release:
            for name in members:
                member = release.getmember(name)
                require(member.isfile(), f"missing release file {name}")
                with release.extractfile(member) as src, (self.root / name).open("xb") as dest:
                    shutil.copyfileobj(src, dest)
                (self.root / name).chmod(0o700)

    def pg_command(self, executable, *args, **kwargs):
        return self.run(self.pg / executable, *args, **kwargs)

    def cli(self, *args):
        return self.run(self.root / "temporal", "--disable-config-env", "--disable-config-file",
                        "--address", self.address, *args, timeout=12)

    def start(self, name, *args, extra_env=None):
        require(name not in self.processes, f"duplicate {name} start")
        with (self.root / f"{name}.log").open("ab") as log:
            self.processes[name] = subprocess.Popen(
                args, cwd=self.root, env=self.env | (extra_env or {}), stdout=log, stderr=log, start_new_session=True
            )

    def stop(self):
        failures = []
        for name, signum in (("poller", signal.SIGTERM), ("temporal", signal.SIGTERM),
                             ("postgres", signal.SIGINT)):
            proc = self.processes.pop(name, None)
            if proc is None:
                continue
            try:
                if proc.poll() is None:
                    proc.send_signal(signum)
                status = proc.wait(timeout=30)
                if status != 0:
                    failures.append(f"{name} exit {status}")
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait(timeout=5)
                failures.append(f"{name} shutdown timeout")
        require(not failures, "; ".join(failures))

    def ready(self, name, check):
        deadline = time.monotonic() + 65
        while time.monotonic() < deadline and self.processes[name].poll() is None:
            try:
                if check():
                    return
            except (RuntimeError, subprocess.TimeoutExpired):
                pass
            time.sleep(0.25)
        raise RuntimeError(f"{name} never became ready")

    def start_postgres(self):
        self.start("postgres", self.pg / "postgres", "-D", self.database, "-h", "127.0.0.1",
                   "-p", str(self.pg_port), "-k", self.pg_socket, "-c", "unix_socket_permissions=0700")
        self.ready("postgres", lambda: self.pg_command(
            "pg_isready", "-h", self.pg_socket, "-p", str(self.pg_port),
            "-U", "factory_lab", "-d", "postgres", "-t", "1", timeout=2, check=False
        ).returncode == 0)

    def start_temporal(self):
        self.start("temporal", self.root / "temporal-server", "--config-file",
                   self.root / "server.yaml", "--allow-no-auth", "start",
                   extra_env={"FACTORY_LAB_PG_PASSWORD": self.secret})
        self.ready("temporal", lambda: self.cli("operator", "cluster", "health") is not None)

    def prepare(self, args):
        self.stage("temporal", args.server_archive, ("temporal-server", "temporal-sql-tool"))
        self.stage("cli", args.cli_archive, ("temporal",))
        for executable in ("postgres", "initdb", "pg_isready", "createdb"):
            version = self.pg_command(executable, "--version").stdout.decode().split()
            require(len(version) > 2 and version[2] == POSTGRES, f"{executable} must be PostgreSQL {POSTGRES}")
        self.pg_command("initdb", "-D", self.database, "--no-locale", "-E", "UTF8", "-U",
                        "factory_lab", "-A", "scram-sha-256", "--pwfile", "/dev/stdin",
                        input_bytes=(self.secret + "\n").encode())
        self.start_postgres()
        stores = {}
        for name in ("temporal", "visibility"):
            self.pg_command("createdb", "-h", self.pg_socket, "-p", str(self.pg_port), "-U",
                            "factory_lab", name, extra_env={"PGPASSWORD": self.secret})
            sql = (self.root / "temporal-sql-tool", "--plugin", "postgres12", "--endpoint",
                   "127.0.0.1", "--port", str(self.pg_port), "--user", "factory_lab", "--db", name)
            sql_env = {"SQL_PASSWORD": self.secret}
            self.run(*sql, "setup-schema", "--version", "0.0", extra_env=sql_env)
            self.run(*sql, "update-schema", "--schema-name", f"postgresql/v12/{name}", extra_env=sql_env)
            stores[name] = {"sql": {"pluginName": "postgres12", "databaseName": name,
                                    "connectAddr": f"127.0.0.1:{self.pg_port}",
                                    "connectProtocol": "tcp", "user": "factory_lab",
                                    "password": "INSERT_PASSWORD_TEMPLATE", "maxConns": 5, "maxIdleConns": 2}}
        services = {}
        for index, name in enumerate(("frontend", "matching", "history", "worker")):
            services[name] = {"rpc": {
                "bindOnLocalHost": True,
                "grpcPort": self.frontend if index == 0 else self.service_ports[index - 1],
                "membershipPort": self.service_ports[3 + index],
            }}
        template = json.dumps({
            "log": {"stdout": True, "level": "warn"},
            "persistence": {"numHistoryShards": 4, "defaultStore": "temporal",
                            "visibilityStore": "visibility", "datastores": stores},
            "global": {"membership": {"maxJoinDuration": "10s", "broadcastAddress": "127.0.0.1"}},
            "services": services,
            "clusterMetadata": {"enableGlobalNamespace": False, "failoverVersionIncrement": 10,
                                "masterClusterName": "active", "currentClusterName": "active",
                                "clusterInformation": {"active": {"enabled": True, "initialFailoverVersion": 1,
                                                                   "rpcName": "frontend", "rpcAddress": self.address}}},
            "publicClient": {"hostPort": self.address},
        })
        # The pinned server expands its own configuration template at startup.
        template = template.replace('"INSERT_PASSWORD_TEMPLATE"', '{{ env "FACTORY_LAB_PG_PASSWORD" | quote }}')
        (self.root / "server.yaml").write_text("# enable-template\n" + template)

    def start_poller(self):
        self.start("poller", self.factory / "factoryd", "--enrollment", self.pair / "enrollment-a.json")

    def task(self, command, target, receipt=None, checkpoint=None, denied=None):
        args = [self.factory / "factory", command, "--enrollment", self.pair / f"enrollment-{target}.json",
                "--receipt", self.pair / f"receipt-{receipt or target}.json"]
        if command != "enroll":
            args.extend(["--manifest", self.pair / f"manifest-{target}.json"])
        if checkpoint:
            args.extend(["--checkpoint", self.root / f"checkpoint-{checkpoint}.json"])
        result = self.run(*args, check=denied is None)
        if denied is not None:
            require(result.returncode == 1 and not result.stdout and json.loads(result.stderr).get("code") == denied,
                    f"{target} did not report expected refusal {denied}")
            return denied
        return json.loads(result.stdout)

    def snapshot(self, name):
        self.stop()
        require(not (self.database / "postmaster.pid").exists(), "refusing a live PostgreSQL directory")
        shutil.copytree(self.database, self.root / name)

    def restore(self, name):
        self.stop()
        self.database = self.root / f"restore-{name}"
        shutil.copytree(self.root / name, self.database)
        self.start_postgres()
        self.start_temporal()

    def parent_history(self, receipt):
        return self.cli("workflow", "show", "--workflow-id", receipt["workflow_id"],
                        "--run-id", receipt["run_id"], "--output", "json").stdout

    def rehearsal(self, args):
        self.prepare(args)
        self.start_temporal()
        self.cli("operator", "namespace", "create", "--namespace", "default", "--retention", "72h")
        self.run(self.factory / "factory", "fixture", "--dir", self.pair, "--port", str(self.frontend),
                 "--object-format", "sha256", "--project-mode", "shared")
        self.start_poller()
        receipts = {repo: self.task("enroll", repo) for repo in TARGETS}
        self.ready("poller", lambda: all(
            b"workflowtaskcompleted" in self.parent_history(receipt).lower().replace(b"_", b"")
            for receipt in receipts.values()
        ))
        self.snapshot("before-tasks")

        self.start_postgres()
        self.start_temporal()
        self.start_poller()
        for repo in TARGETS:
            self.task("submit", repo)
        records = {}
        deadline = time.monotonic() + 65
        while time.monotonic() < deadline:
            records = {repo: self.task("status", repo) for repo in TARGETS}
            if all(record["state"] == "SUCCEEDED" for record in records.values()):
                break
            time.sleep(0.5)
        require(records and all(record["state"] == "SUCCEEDED" for record in records.values()),
                "fixture tasks did not complete")
        a, b = (records[key] for key in TARGETS)
        require(a["scope"]["repository_id"] != b["scope"]["repository_id"] and
                a["scope"]["project_id"] == b["scope"]["project_id"] and a["task_id"] == b["task_id"] and
                a["submission_id"] == b["submission_id"] and a["run"] != b["run"],
                "fixture did not exercise colliding local IDs in distinct scopes")
        for repo, record in records.items():
            (self.root / f"checkpoint-{repo}.json").write_text(json.dumps(record))
        originals = {repo: self.parent_history(receipt) for repo, receipt in receipts.items()}
        self.snapshot("after-tasks")

        self.restore("after-tasks")
        restored = {}
        for repo, peer in (("a", "b"), ("b", "a")):
            record = self.task("restore-check", repo, checkpoint=repo)
            require(record == records[repo], f"{repo} did not recover the exact checkpoint and evidence")
            require(self.parent_history(receipts[repo]) == originals[repo], f"{repo} parent history changed")
            self.task("restore-check", repo, checkpoint=peer, denied="conflict")
            self.task("restore-check", repo, receipt=peer, checkpoint=repo, denied="conflict")
            restored[repo] = {
                "parent_run": {key: receipts[repo][key] for key in ("workflow_id", "run_id")},
                "child_run": record["run"],
                "artifact_sha256": record["artifact"]["sha256"],
            }
        self.restore("before-tasks")
        older = {}
        for repo in TARGETS:
            before = self.parent_history(receipts[repo])
            older[repo] = self.task("restore-check", repo, checkpoint=repo, denied="missing_lineage")
            require(self.parent_history(receipts[repo]) == before, "refusal changed the original parent")
        return {"versions": {"server": SERVER, "cli": CLI, "postgres": POSTGRES},
                "restored_without_poller": restored, "older_snapshot": older,
                "swapped_checkpoints_and_receipts": "conflict"}

    def rehearsal_delivery(self, args):
        seed = args.delivery_seed.resolve(strict=True)
        require(seed.is_file() and os.access(seed, os.X_OK), "delivery seed must be the compiled integration test")
        self.prepare(args)
        self.start_temporal()
        self.cli("operator", "namespace", "create", "--namespace", "default", "--retention", "72h")

        def seed_phase(phase):
            self.run(seed, "-test.run", "^TestSeedPhysicalDelivery$", timeout=90, extra_env={
                "FACTORY_TEST_PG_DELIVERY_ROOT": str(self.root),
                "FACTORY_TEST_PG_DELIVERY_FACTORY": str(self.factory / "factory"),
                "FACTORY_TEST_PG_DELIVERY_PORT": str(self.frontend),
                "FACTORY_TEST_PG_DELIVERY_PHASE": phase,
            })

        seed_phase("enroll")
        target = json.loads((self.root / "delivery-target.json").read_bytes())
        receipt = json.loads(Path(target["receipt"]).read_bytes())
        self.snapshot("before-delivery")
        self.start_postgres()
        self.start_temporal()
        seed_phase("deliver")
        checkpoint = self.root / "delivery-checkpoint.json"
        expected = json.loads(checkpoint.read_bytes())
        histories = [self.parent_history(ref) for ref in (receipt, expected["run"])]
        self.snapshot("after-delivery")

        def inspect(path, denied=None):
            require(set(self.processes) == {"postgres", "temporal"}, "restore requires stopped pollers")
            result = self.run(self.factory / "factory", "restore-check", "--enrollment", target["enrollment"],
                              "--receipt", target["receipt"], "--manifest", target["manifest"], "--checkpoint", path,
                              "--candidate-root", self.root / "candidates", check=denied is None)
            if denied is not None:
                require(result.returncode == 1 and not result.stdout and json.loads(result.stderr).get("code") == denied,
                        f"delivery did not report expected refusal {denied}")
                return denied
            return json.loads(result.stdout)

        self.restore("after-delivery")
        restored = inspect(checkpoint)
        require(restored == expected and restored["state"] == "SUCCEEDED", "cold delivery differs from its saved handoff")
        require(histories == [self.parent_history(ref) for ref in (receipt, expected["run"])],
                "parent or child history changed")
        foreign = self.root / "mismatched-delivery-checkpoint.json"
        wrong = json.loads(checkpoint.read_bytes())
        wrong["delivery"]["call"]["candidate_revision"] = wrong["delivery"]["call"]["base_revision"]
        foreign.write_text(json.dumps(wrong))
        mismatch = inspect(foreign, "conflict")
        evidence = Path(json.loads(Path(target["enrollment"]).read_bytes())["evidence_root"])
        approvals = list(evidence.glob("*/review-*/evidence.json"))
        require(len(approvals) == 1, "expected one retained synthetic approval")
        approval = approvals[0]
        raw_approval = approval.read_bytes()
        approval.unlink()
        missing_approval = inspect(checkpoint, "evidence_lost")
        approval.write_bytes(raw_approval)

        self.restore("before-delivery")
        older_parent = self.parent_history(receipt)
        older = inspect(checkpoint, "missing_lineage")
        require(self.parent_history(receipt) == older_parent, "refusal changed the earlier parent")
        review = restored["delivery"]["receipt"]["review_input"]
        return {"versions": {"server": SERVER, "cli": CLI, "postgres": POSTGRES}, "synthetic_delivery": {
            "parent_run": {key: receipt[key] for key in ("workflow_id", "run_id")},
            "child_run": restored["run"], "candidate_revision": review["candidate_revision"],
            "artifact_sha256": restored["artifact"]["sha256"], "bundle_sha256": review["bundle"]["sha256"],
            "review_sha256": restored["delivery"]["receipt"]["evidence_sha256"],
            "pollers_during_restore": 0, "matching_histories": True, "mismatched_checkpoint": mismatch,
            "older_snapshot": older, "missing_approval_evidence": missing_approval,
        }}


def interrupt(_signum, _frame):
    raise KeyboardInterrupt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--factory-bin", type=Path, required=True, help="directory with factory and factoryd")
    parser.add_argument("--pg-bin", type=Path, required=True, help="directory with PostgreSQL 18.7 tools")
    parser.add_argument("--server-archive", type=Path, help="verify and use this cached Temporal Server release asset")
    parser.add_argument("--cli-archive", type=Path, help="verify and use this cached Temporal CLI release asset")
    parser.add_argument("--delivery-seed", type=Path, help="run the completed-delivery drill with the compiled integration test")
    args = parser.parse_args()
    if platform.system() != "Darwin" or platform.machine() != "arm64" or os.geteuid() == 0:
        parser.error("this rehearsal runs as a non-root user on macOS arm64")
    os.umask(0o077)
    signal.signal(signal.SIGTERM, interrupt)
    try:
        with tempfile.TemporaryDirectory(prefix="factory-pg-", dir="/tmp") as temp:
            lab = Lab(Path(temp).resolve(), args)
            try:
                result = lab.rehearsal_delivery(args) if args.delivery_seed else lab.rehearsal(args)
            finally:
                lab.stop()
    except KeyboardInterrupt:
        parser.exit(130, "PostgreSQL rehearsal interrupted\n")
    except (OSError, RuntimeError, ValueError, subprocess.SubprocessError, tarfile.TarError) as exc:
        parser.exit(1, f"PostgreSQL rehearsal failed: {exc}\n")
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
