"""Exercise the ordinary worker CLI with the pinned Claude fixture in a disposable Lima guest."""

from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from uuid import uuid4


def write(path, obj):
    path.write_text(json.dumps(obj, indent=2) + "\n", encoding="utf-8")
    return path


def main(worker, lima_home, directory):
    os.umask(0o077)
    directory.mkdir(mode=0o700)
    state = directory / "journal"
    state.mkdir()
    env = {key: os.environ[key] for key in ("HOME", "USER", "LOGNAME", "PATH") if key in os.environ}
    cfg = dict(schema_version=1, instance="factory-f03", state_root=str(state),
               lima_home=str(lima_home), lima_path=shutil.which("limactl"))
    plain = write(directory / "base.json", cfg)

    def cli(command, config, *args):
        result = subprocess.run([worker, command, "--config", config, *args], env=env, timeout=40,
                                capture_output=True, text=True)
        if result.returncode:
            raise RuntimeError(f"factory-worker {command}: {result.stderr.strip()}")
        return json.loads(result.stdout)

    pin = cli("doctor", plain)["claude_available_profile_sha256"]
    profile = write(directory / "claude.json", dict(cfg, claude_fixture=True, native_profile_sha256=pin))
    doctor = cli("doctor", profile)
    identity = doctor["identity"]
    assert identity["claude_version"] == "2.1.332" and identity["native_profile_sha256"] == pin
    write(directory / "doctor.json", doctor)
    run = {"workflow_id": "claude-supervisor", "run_id": uuid4().hex}

    def target(project, wait):
        ref = dict(scope=dict(project_id=project, repository_id="repo", source_id="native"),
                   run=run, step_id="smoke", attempt_id="first", launch_id="local")
        now = datetime.now(timezone.utc).replace(microsecond=0)
        request = dict(schema_version=1, ref=ref, kind="claude-smoke-offline", runner_id=identity["runner_id"],
                       boot_id=identity["boot_id"], issued_at=now.isoformat().replace("+00:00", "Z"),
                       deadline=(now + timedelta(seconds=100)).isoformat().replace("+00:00", "Z"),
                       profile_sha256=pin, output_limit=8192, fixture_seconds=wait)
        return write(directory / f"{project}-ref.json", ref), write(directory / f"{project}-request.json", request)

    # The two projects deliberately share every local run, step, attempt and launch identifier.
    a_ref, a_request = target("cancel-project", 35)
    b_ref, b_request = target("finish-project", 3)
    a = cli("start", profile, "--request", a_request)
    assert a["state"] == "running" and a["lease_occupied"], a
    unit = a["unit_name"]
    guest = [cfg["lima_path"], "--tty=false", "shell", "--workdir", "/tmp", cfg["instance"]]
    guest_env = dict(env, LIMA_HOME=str(lima_home))
    def inspect_guest(unit, script, timeout):
        assert re.fullmatch(r"factory-[a-f0-9]{64}\.service", unit), unit
        subprocess.run([*guest, "sudo", "-n", "/bin/sh", "-ceu", script, "inspect-launch", unit],
                       env=guest_env, timeout=timeout, check=True)

    # Wait for the native CLI and its accepted Messages request before canceling.
    check_child = """
group=/sys/fs/cgroup/system.slice/$1
for attempt in $(seq 1 24); do
  if test -r "$group/cgroup.procs" && grep -Fxq "Claude fixture: request accepted" "/var/lib/factory-worker/${1%.service}/stderr"; then
    for pid in $(cat "$group/cgroup.procs"); do
      if test "$(readlink /proc/$pid/exe)" = /opt/factory/bin/claude; then exit 0; fi
    done
  fi
  sleep .25
done
exit 1
"""
    inspect_guest(unit, check_child, 12)
    b = cli("start", profile, "--request", b_request)
    assert b["state"] == "running" and a["unit_name"] != b["unit_name"], b
    finish_invocation = b["observation"]["invocation_id"]
    # A fresh CLI with the original journal but the wrong runner cannot establish
    # what happened. Restore the selected runner and reconcile the same invocation.
    uncertain = cli("status", plain, "--ref", a_ref)
    assert uncertain["state"] == "unknown" and uncertain["lease_occupied"], uncertain
    recovered = cli("start", profile, "--request", a_request)
    assert recovered["state"] == "running" and recovered["observation"]["invocation_id"] == a["observation"]["invocation_id"]
    write(directory / "wrong-runner-receipt.json", uncertain)
    write(directory / "recovered-receipt.json", recovered)
    stopped = cli("cancel", profile, "--ref", a_ref)
    assert stopped["state"] == "stopped" and not stopped["lease_occupied"], stopped
    assert stopped["observation"]["invocation_id"] == a["observation"]["invocation_id"]
    assert stopped["observation"]["claude"].get("result") is None
    assert cli("start", profile, "--request", a_request) == stopped
    # Hide this run's result after an observed successful exit, before the
    # supervisor can read it. Restore the same file to exercise reconciliation.
    hide_output = """
record=/var/lib/factory-worker/${1%.service}
for attempt in $(seq 1 48); do
  if test "$(systemctl show -p SubState --value "$1")" = exited; then
    test "$(systemctl show -p ExecMainStatus --value "$1")" = 0
    test -s "$record/stdout" && test ! -e "$record/stdout.held"
    mv -T -- "$record/stdout" "$record/stdout.held"
    exit 0
  fi
  sleep .25
done
exit 1
"""
    inspect_guest(b["unit_name"], hide_output, 16)
    try:
        missing = cli("status", profile, "--ref", b_ref)
        assert missing["state"] == "unknown" and missing["lease_occupied"], missing
        write(directory / "missing-output-receipt.json", missing)
    finally:
        inspect_guest(b["unit_name"], """
record=/var/lib/factory-worker/${1%.service}
test ! -e "$record/stdout"
mv -T -- "$record/stdout.held" "$record/stdout"
""", 10)
    b = cli("status", profile, "--ref", b_ref)
    assert b["state"] == "exited" and not b["lease_occupied"] and b["observation"]["exit_code"] == 0, b
    assert b["observation"]["invocation_id"] == finish_invocation, b
    result = b["observation"]["claude"]["result"]
    assert result["model"] == "claude-sonnet-4-6" and result["protocol"] == "anthropic-messages", result
    assert result["request_count"] == 1 and result["usage"] == {"input_tokens": 11, "output_tokens": 4}, result
    assert cli("start", profile, "--request", b_request) == b
    for final, name in [(stopped, "cancel"), (b, "success")]:
        assert all(final["observation"]["stop_proof"].values()), final
        subprocess.run([*guest, "test", "!", "-d", "/sys/fs/cgroup/system.slice/" + final["unit_name"]],
                       check=True, env=guest_env, timeout=10)
        write(directory / f"{name}-receipt.json", final)
    print(json.dumps(dict(claude_version=identity["claude_version"], model=result["model"],
                          wrong_runner=uncertain["state"], recovery=recovered["state"], canceled=stopped["state"],
                          missing_evidence=missing["state"], completed=b["state"],
                          profile_sha256=pin), sort_keys=True))


if __name__ == "__main__":
    if not __debug__ or len(sys.argv) != 4 or not all(Path(p).is_absolute() for p in sys.argv[1:]):
        sys.exit("Use python3 -I check-claude-worker.py /absolute/factory-worker /absolute/lima-home /absolute/new-evidence-dir")
    main(*(Path(p) for p in sys.argv[1:]))
