"""Check concurrent prepared worker isolation in a disposable Lima guest."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from uuid import uuid4


REPO = Path(__file__).resolve().parent.parent
PEER_RECEIPT = "FACTORY_NAMED_PEER_OPEN_EACCES"
MARKER = ".cache/factory-prepared-scope"


def probe_binary(root, env):
    """Embed only a named file read into the exact mounted worker preflight."""
    native = REPO / "internal/adapters/lima/native.py"
    probe = Path(__file__).with_name("prepared-peer-probe.py").read_text()
    recipe = native.read_text()
    preflight = '    print("FACTORY_EFFECTIVE_PROFILE " + encoded, file=sys.stderr, flush=True)\n'
    assert recipe.count(preflight) == 1 and recipe.count("def mounted(") == 1
    addition = ('    if not verify_fixture_peer_marker(work, backing):\n'
                '        return 1\n'
                f'    print("{PEER_RECEIPT}", file=sys.stderr, flush=True)\n')
    replacement = root / "native.py"
    replacement.write_text(recipe.replace("def mounted(", probe + "\n\ndef mounted(")
                           .replace(preflight, preflight + addition))
    overlay = root / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(native): str(replacement)}}))
    binary = root / "factory-worker"
    subprocess.run(["go", "build", "-mod=readonly", "-overlay", overlay, "-o", binary, "./cmd/factory-worker"],
                   cwd=REPO, env=env | {"GOENV": "off", "GOWORK": "off"}, check=True, timeout=180)
    return binary


def check(lab, probe_peer):
    factory, worker = (lab / "bin" / name for name in ("factory", "factory-worker"))
    profile_fixture = Path(__file__).with_name("check-native-profile-fixture.py")
    config = json.loads((lab / "config.json").read_text())
    assert all(not config.get(key) for key in ("reviewed_gateway", "synthetic_gateway", "managed_grant"))
    lima_home = Path(config["lima_home"])
    disposable = any(lima_home.is_relative_to(path) for path in ("/private/tmp", "/private/var/folders"))
    assert lima_home == lima_home.resolve() and disposable
    env = {key: os.environ[key] for key in ("HOME", "PATH")}

    def run(*command, check=True, extra_env=None):
        return subprocess.run(command, env=env | (extra_env or {}), capture_output=True, check=check, timeout=30)

    def decode(*command):
        return json.loads(run(*command).stdout)

    def guest(*command):
        return run(config["lima_path"], "--tty=false", "shell", "--workdir", "/tmp", config["instance"],
                   "sudo", "-n", *command, extra_env={"LIMA_HOME": str(lima_home)}).stdout

    def save(path, value):
        path.write_text(json.dumps(value))
        return path

    def test_pair(root, mode):
        state = root / "journal"
        state.mkdir()
        base = save(root / "worker.json", {**config, "state_root": str(state)})
        doctor = decode(worker, "doctor", "--config", base)
        assert doctor["api_auth"] == "missing"
        selected = {**config, "state_root": str(state),
                    "native_profile_sha256": doctor["native_available_profile_sha256"]}
        save(base, selected)
        doctor_path = save(root / "doctor.json", decode(worker, "doctor", "--config", base))
        def prepare(suffix):
            profile = root / suffix
            run(sys.executable, "-I", profile_fixture, "--managed", profile, factory, doctor_path)
            inputs = profile / "config.json"
            approved = json.loads(inputs.read_text())
            project = "scope-test" if mode == "shared" else f"scope-{suffix}"
            scope = {"project_id": project, "repository_id": f"repo-{suffix}", "source_id": f"source-{suffix}"}
            approved["context"]["subject"] = approved["context"]["repositories"][0]["scope"] = scope
            approved["profile"]["launch"]["scope"] = scope
            approved["profile"]["launch"]["run"]["run_id"] = run_id
            save(inputs, approved)
            compiled = decode(factory, "profile", "--config", inputs,
                              "--request", profile / "request.json", "--out", profile / "out")
            bundle = profile / "out" / compiled["directory"]
            launch_root = root / f"launch-{suffix}"
            run(sys.executable, "-I", profile_fixture, "--worker-request", bundle, doctor_path, launch_root, "12")
            request = launch_root / "launch.json"
            launch = json.loads(request.read_text())
            args = ("--request", request, "--profile-config", inputs,
                    "--context-request", profile / "request.json", "--profile-root", profile / "out",
                    "--subject-bundle", profile / "project.bundle")
            facts = decode(worker, "inspect", "--config", base, *args)
            grant = {"schema_version": 1, "grant_id": "prepared-scope", "binding": facts["binding"],
                     "effect": facts["effect"], "not_before": launch["issued_at"], "expires_at": launch["deadline"],
                     "max_output_bytes": facts["output_limit"]}
            scoped_config = {**selected, "managed_grant": grant}
            return (save(launch_root / "approved.json", scoped_config), args), launch_root / "ref.json", compiled["digest"]

        run_id = uuid4().hex
        launches = [prepare(suffix) for suffix in ("a", "b")]

        def start(launch):
            (approved, args), _, _ = launch
            return decode(worker, "start", "--config", approved, *args)

        try:
            with ThreadPoolExecutor(max_workers=2) as pool:
                active = list(pool.map(start, launches))
            end = time.monotonic() + 8
            while any(receipt["state"] != "running" for receipt in active) and time.monotonic() < end:
                time.sleep(0.1)
                active = [decode(worker, "status", "--config", base, "--ref", ref) for _, ref, _ in launches]
            assert all(receipt["state"] == "running" and receipt["lease_occupied"] for receipt in active), [
                (r["state"], (r.get("observation") or {}).get("exit_code"), r["unit_name"]) for r in active
            ]
            assert active[0]["unit_name"] != active[1]["unit_name"]
            assert active[0]["observation"]["invocation_id"] != active[1]["observation"]["invocation_id"]
            backings = []
            for index, receipt in enumerate(active):
                unit = receipt["unit_name"]
                backing = f"/var/lib/factory-worker/{unit.removesuffix('.service')}/work"
                backings.append(Path(backing))
                bindings = guest("systemctl", "show", "--property=BindPaths", "--value", unit)
                masks = guest("systemctl", "show", "--property=InaccessiblePaths", "--value", unit)
                assert f"{backing}:/run/factory-work".encode() in bindings
                assert b"/var/lib/factory-worker" in masks
                expected = (launches[index][2] + "\n").encode()
                for home in ("home", "codex-home"):
                    marker = f"{backing}/{home}/{MARKER}"
                    deadline = time.monotonic() + 5
                    while time.monotonic() < deadline:
                        try:
                            assert guest("cat", marker) == expected
                            break
                        except subprocess.CalledProcessError:
                            time.sleep(0.1)
                    else:
                        raise AssertionError("live worker did not write its scope marker")
            if probe_peer:
                # Release the unprivileged probes only after both files were
                # positively identified and both services are actually active.
                for index, backing in enumerate(backings):
                    assert guest("systemctl", "is-active", active[index]["unit_name"]).strip() == b"active"
                    assert guest("cat", str(backing / "repo/AGENTS.md")) == b"F21_CANDIDATE_AGENTS_MARKER\n"
                    revision = active[index]["observation"]["native"]["prepared_profile"]["subject_revision"]
                    assert guest("cat", str(backing / "git/HEAD")).strip() == revision.encode()
                for index, backing in enumerate(backings):
                    peer = backings[1 - index].parent.name
                    guest("/usr/bin/python3", "-c",
                          "from pathlib import Path;import os,pwd,sys;"
                          "p=Path(sys.argv[1]);q=p.with_suffix('.tmp');"
                          "q.write_text(sys.argv[2]);u=pwd.getpwnam('factoryworker');"
                          "os.chown(q,u.pw_uid,u.pw_gid);q.chmod(0o400);q.rename(p)",
                          str(backing / "home/.cache/factory-peer-target"), peer)
            closed = []
            for _, ref, manifest in launches:
                end = time.monotonic() + 24
                while time.monotonic() < end:
                    receipt = decode(worker, "status", "--config", base, "--ref", ref)
                    if not receipt["lease_occupied"]:
                        break
                    time.sleep(0.2)
                native = receipt["observation"]["native"]
                assert receipt["state"] == "exited" and receipt["observation"]["exit_code"] == 0
                assert all(receipt["observation"]["stop_proof"].values()) and native["files_verified"]
                assert native["prepared_profile"]["manifest_sha256"] == manifest and native["companion_absent"]
                effective = native["effective_profile"]
                assert effective["shell_disabled"] and effective["extensions_disabled"] and effective["hooks_disabled"]
                assert effective["mcp"]["mode"] == "disabled" and not effective["network_access"]
                closed.append(receipt["ref"]["scope"])
            result = {"project_mode": mode, "scopes": closed, "separate_home_and_cache": True, "tools_disabled": True}
            if probe_peer:
                for backing in backings:
                    stderr = guest("cat", str(backing.parent / "stderr"))
                    assert stderr.splitlines().count(PEER_RECEIPT.encode()) == 1
                result["named_peer_opens_denied"] = ["checkout", "git-metadata", "home-cache", "harness-cache"]
            return result
        finally:
            for _, ref, _ in launches:
                run(worker, "cancel", "--config", base, "--ref", ref, check=False)

    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="prepared-scope-", dir=lab) as work:
        if probe_peer:
            worker = probe_binary(Path(work), env)
        output = []
        for mode in ("shared", "separate"):
            root = Path(work) / mode
            root.mkdir()
            output.append(test_pair(root, mode))
        print(json.dumps(output))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("lab", type=Path)
    parser.add_argument("--probe-peer", action="store_true", help="build a temporary instrumented worker for named peer reads")
    args = parser.parse_args()
    if not __debug__:
        parser.error("assertions must be enabled")
    check(args.lab.resolve(), args.probe_peer)
