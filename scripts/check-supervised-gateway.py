"""Run the opt-in, synthetic native worker to host gateway integration check."""

from contextlib import suppress
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import secrets
import shutil
import socket
import stat
import subprocess
import sys
from tempfile import TemporaryDirectory
import time

REPO = Path(__file__).resolve().parents[1]
BRIDGE = "/run/factory-gateway-fixture"
INSTANCE = "factory-f03"
gateway_fixture = runpy.run_path(str(REPO / "scripts/check-model-gateway.py"))
native_fixture = runpy.run_path(str(REPO / "internal/adapters/lima/native.py"))
profile_fixture = runpy.run_path(str(REPO / "scripts/check-native-profile-fixture.py"))


def save(path, value):
    path.write_text(json.dumps(value))
    return path


def run(*args, cwd=REPO, data=None, env=None):
    if env is None:
        env = {key: os.environ[key] for key in ("HOME", "PATH") if key in os.environ}
    return subprocess.run(args, cwd=cwd, input=data, env=env, capture_output=True,
                          check=True, timeout=75).stdout


def expect_code(code, *args):
    try:
        run(*args)
    except subprocess.CalledProcessError as error:
        assert json.loads(error.stderr)["code"] == code, error.stderr
    else:
        raise RuntimeError(f"expected worker command to fail with {code}")


def build_worker(work):
    env = {key: os.environ[key] for key in ("HOME", "PATH") if key in os.environ}
    env.update(GOCACHE=str(work / "go-cache"), GOENV="off", GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off")
    run("go", "build", "-o", work / "factory", "./cmd/factory", env=env)
    run("go", "build", "-o", work / "factory-worker", "./cmd/factory-worker", env=env)


class Authorizer(gateway_fixture["FixtureHandler"]):
    def do_POST(self):
        data = self.read_body()
        state = self.server.state
        state["callbacks"] += 1
        if (self.path != "/permit/v1/responses"
                or self.headers.get_all("Authorization") != ["Bearer " + state["token"]]
                or self.headers.get_content_type() != "application/json"
                or self.headers.get("Content-Encoding")):
            self.reply(403)
            return
        if "admitted" in state:
            self.reply(409)
            return
        try:
            approved = native_fixture["accepted"](data, state["revision"])
        except (ValueError, TypeError, AttributeError, KeyError, RecursionError):
            approved = False
        if not approved:
            self.reply(403)
            return
        state["admitted"] = data
        self.reply(204)


class Upstream(gateway_fixture["FixtureHandler"]):
    def do_POST(self):
        data = self.read_body()
        state = self.server.state
        state["received"] += 1
        expected = native_fixture["decode"](state["admitted"])
        expected.update(max_output_tokens=64, service_tier="default", store=False)
        if (self.path != "/v1/responses" or native_fixture["decode"](data) != expected
                or self.headers.get_all("Authorization") != ["Bearer dummy-upstream-only"]
                or set(map(str.lower, self.headers)) != gateway_fixture["UPSTREAM_HEADERS"]):
            self.reply(400)
            return
        state["matched"] = True
        if state["mode"] == "outage":
            self.reply(503, Retry_After="7")
        else:
            self.reply(200, native_fixture["response"](), Content_Type="text/event-stream")


def exercise(work, config, guest, port, state, mode):
    directory = work / mode
    directory.mkdir(mode=0o700)
    profile = directory / "profile"
    fixture = REPO / "scripts/check-native-profile-fixture.py"
    bundle = run(sys.executable, "-I", fixture, "--managed", profile, work / "factory",
                 work / "doctor.json").decode().strip()
    profile_fixture["write_worker_request"](Path(bundle), work / "doctor.json", directory, 0)
    request = directory / "launch.json"
    ref = directory / "ref.json"
    launch = json.loads(request.read_text())
    args = ("--request", request, "--profile-config", profile / "config.json",
            "--context-request", profile / "request.json", "--profile-root", profile / "out",
            "--subject-bundle", profile / "project.bundle")
    worker = work / "factory-worker"
    base = save(work / "worker.json", config)
    facts = json.loads(run(worker, "inspect", "--config", base, *args))
    assert facts["effect"]["model_route"] == "synthetic-host-gateway"
    grant = {"schema_version": 1, "grant_id": "reviewed-gateway-fixture", "binding": facts["binding"],
             "effect": facts["effect"], "not_before": launch["issued_at"], "expires_at": launch["deadline"],
             "max_output_bytes": facts["output_limit"]}
    approved = save(directory / "approved.json", {**config, "managed_grant": grant})
    state.clear()
    state.update(token=secrets.token_urlsafe(32), revision=launch["prepared_profile"]["subject_revision"],
                 callbacks=0, received=0, matched=False, mode=mode)
    token = secrets.token_urlsafe(32) if mode == "denied" else state["token"]
    unit = "factory-" + hashlib.sha256(json.dumps(launch["ref"], separators=(",", ":")).encode()).hexdigest() + ".service"
    token_path = f"{BRIDGE}/{unit}.token"
    guest("sh", "-c", 'set -C; umask 077; cat > "$1"; chmod 0400 "$1"', "fixture", token_path,
          data=token.encode() + b"\n")
    complete = False
    try:
        # The transport request itself conveys no approval for a fresh launch.
        expect_code("invalid", worker, "start", "--config", base, *args)
        receipt = json.loads(run(worker, "start", "--config", approved, *args))
        end = time.monotonic() + 50
        while receipt["lease_occupied"] and time.monotonic() < end:
            time.sleep(0.25)
            receipt = json.loads(run(worker, "status", "--config", base, "--ref", ref))
        assert receipt["state"] == "exited" and receipt["unit_name"] == unit and not receipt["lease_occupied"]
        assert receipt["observation"]["stop_proof"] == {"unit_absent": True, "cgroup_absent": True, "start_fenced": True}
        native = receipt["observation"]["native"]
        assert native["companion_absent"] and native["files_verified"] and receipt["authorization"]
        assert native["prepared_profile"] == launch["prepared_profile"]
        assert state["callbacks"] == 1 and state["received"] == (mode != "denied")
        if mode == "success":
            assert receipt["observation"]["exit_code"] == 0 and state["matched"]
            usage = native["result"]
            assert usage["usage_source"] == "synthetic" and (usage["input_tokens"], usage["output_tokens"]) == (12, 4)
        else:
            assert receipt["observation"]["exit_code"] != 0 and "result" not in native
            assert state["matched"] == (mode == "outage")
        if "admitted" in state:
            assert gateway_fixture["request"](port, state["token"], body=state["admitted"])[0] == 409
            assert state["received"] == 1 and state["callbacks"] == 2
        assert json.loads(run(worker, "start", "--config", base, "--request", request)) == receipt
        assert state["callbacks"] == (1 if mode == "denied" else 2)
        complete = True
        return {"case": mode, "receipt": receipt, "upstream_requests": state["received"]}
    finally:
        if not complete:
            with suppress(OSError, subprocess.SubprocessError):
                run(worker, "cancel", "--config", base, "--ref", ref)
        guest("rm", "-f", token_path)


def check(lima_home, gateway_binary):
    assert os.uname().sysname == "Darwin" and os.uname().machine == "arm64"
    if (not lima_home.is_absolute() or not gateway_binary.is_absolute()
            or lima_home != lima_home.resolve() or lima_home == Path.home() / ".lima"
            or not re.match(r"^/private/(?:tmp|var/folders)/", str(lima_home))):
        raise SystemExit("Supply the canonical paths to a disposable Lima home under a temporary directory and the pinned gateway binary.")
    info = lima_home.stat()
    assert info.st_uid == os.getuid() and stat.S_IMODE(info.st_mode) == 0o700
    with gateway_binary.open("rb") as stream:
        assert hashlib.file_digest(stream, "sha256").hexdigest() == gateway_fixture["SHA256"]
    lima = shutil.which("limactl")
    if not lima:
        raise SystemExit("The reviewed check requires Lima 2.2.1.")
    env = {"HOME": str(Path.home()), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LIMA_HOME": str(lima_home)}

    def guest(*args, root=True, data=None):
        prefix = ("sudo", "-n") if root else ()
        return run(lima, "--tty=false", "shell", "--workdir", "/tmp", INSTANCE, *prefix, *args,
                   data=data, env=env)

    os.umask(0o077)
    with TemporaryDirectory(prefix="factory-supervised-gateway-") as temp:
        work = Path(temp)
        build_worker(work)
        journal = work / "journal"
        journal.mkdir(mode=0o700)
        config = {"schema_version": 1, "state_root": str(journal), "lima_path": lima, "synthetic_gateway": True,
                  "lima_home": str(lima_home), "instance": INSTANCE}
        base = save(work / "worker.json", config)
        worker = work / "factory-worker"
        first = json.loads(run(worker, "doctor", "--config", base))
        local = save(work / "local-worker.json", {**config, "synthetic_gateway": False})
        offline = json.loads(run(worker, "doctor", "--config", local))
        assert first["native_available_profile_sha256"] != offline["native_available_profile_sha256"]
        config["native_profile_sha256"] = first["native_available_profile_sha256"]
        save(base, config)
        expect_code("setup_required", worker, "doctor", "--config", base)
        uid = guest("id", "-u", root=False).decode().strip()
        assert uid.isdecimal() and int(uid) > 0
        guest("mkdir", "-m", "0700", BRIDGE)
        relay = BRIDGE + "/gateway.sock"
        try:
            guest("chown", uid, BRIDGE)
            state = {}
            with gateway_fixture["serve"](Authorizer, state=state) as auth, gateway_fixture["serve"](Upstream, state=state) as upstream:
                with gateway_fixture["gateway"](gateway_binary, work, upstream.server_port, auth.server_port,
                                                model=native_fixture["MODEL"], management=False) as port:
                    ssh_config = lima_home / INSTANCE / "ssh.config"
                    argv = ["/usr/bin/ssh", "-F", str(ssh_config), "-o", "ControlMaster=no",
                            "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=yes", "-NT",
                            "-R", f"{relay}:127.0.0.1:{port}", f"lima-{INSTANCE}"]
                    with gateway_fixture["local_process"](argv, work, subprocess.DEVNULL, None) as ssh:
                        for _ in range(30):
                            assert ssh.poll() is None
                            try:
                                guest("test", "-S", relay)
                                break
                            except subprocess.CalledProcessError:
                                time.sleep(0.1)
                        else:
                            raise TimeoutError("guest relay did not become ready")
                        assert guest("stat", "-c", "%a", relay).strip() == b"600"
                        try:
                            guest("runuser", "-u", "factoryworker", "--", "test", "-x", BRIDGE)
                        except subprocess.CalledProcessError as error:
                            assert error.returncode == 1
                        else:
                            raise RuntimeError("worker can traverse the root companion bridge")
                        doctor = json.loads(run(worker, "doctor", "--config", base))
                        assert doctor["api_auth"] == "missing" and doctor["identity"]["synthetic_gateway"]
                        save(work / "doctor.json", doctor)
                        results = [exercise(work, config, guest, port, state, mode)
                                   for mode in ("success", "denied", "outage")]
            print(json.dumps({"synthetic_only": True, "results": results}, sort_keys=True))
        finally:
            guest("rm", "-f", relay)
            guest("rmdir", BRIDGE)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        raise SystemExit("Usage: python3 -I scripts/check-supervised-gateway.py ABS_LIMA_HOME ABS_AGENTGATEWAY")
    check(*map(Path, sys.argv[1:]))
