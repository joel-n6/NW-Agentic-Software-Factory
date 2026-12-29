"""Prepare two scoped reviewer profiles and optionally exercise them in a disposable guest."""
import argparse
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import time
from uuid import uuid4

ROOT = Path(__file__).resolve().parents[1]
BINARY_SHA = "50c305fcb8912851ce774429131d94ed6f84edbe3d8d0ed7a59dade5d893acc0"
SKILL = "change-discipline"
FIRST_REPLY = "Claude review fixture: first response sent; second command held"
RELEASE_SECOND = "Claude review fixture: releasing second command"


def write(path, obj):
    path.write_text(json.dumps(obj, indent=2) + "\n", encoding="utf-8")
    return path


def run(*args, env, cwd=None, timeout=45, rejected=False):
    proc = subprocess.run(args, cwd=cwd, env=env, capture_output=True, text=True, timeout=timeout)
    if rejected:
        assert proc.returncode == 1 and not proc.stdout, proc
        error = json.loads(proc.stderr)
        assert error["code"] in ("invalid", "conflict"), error
        return error
    if proc.returncode:
        raise RuntimeError(f"{Path(args[0]).name} failed ({proc.returncode}): {proc.stderr[:2048]}")
    return proc.stdout.strip()


def prepare(factory, directory, label, shared_run, env, object_format):
    work = directory / label
    work.mkdir()
    project = work / "project"
    run("git", "init", "--quiet", "--template=", f"--object-format={object_format}", project, env=env)
    assert run("git", "rev-parse", "--show-object-format", cwd=project, env=env) == object_format
    skill = project / ".factory" / "skills" / SKILL / "SKILL.md"
    skill.parent.mkdir(parents=True)
    body = f"Compare the recorded checks for the {label} project with its reviewed handoff."
    skill.write_text(f"---\nname: {SKILL}\ndescription: Reviewed project procedure.\n---\n{body}\n")
    (project / "CLAUDE.md").write_text("Unselected fixture project instructions.\n")
    run("git", "add", "--", ".factory", "CLAUDE.md", cwd=project, env=env)
    run("git", "-c", "user.email=fixture@example.invalid", "-c", "user.name=Factory Fixture",
        "commit", "--quiet", "--no-gpg-sign", "-m", "Reviewed project procedure", cwd=project, env=env)

    def pin(checkout, scope):
        return dict(scope=scope, repository_path=str(checkout),
                    revision=run("git", "rev-parse", "--verify", "HEAD^{commit}", cwd=checkout, env=env),
                    skills=[SKILL])

    scope = dict(project_id=label, repository_id="project", source_id="native")
    ref = dict(scope=scope, run=shared_run, step_id="review", attempt_id="one", launch_id="local")
    project_pin = pin(project, scope)
    factory_pin = pin(ROOT, dict(project_id="factory-profile", repository_id="factory", source_id="native"))
    cfg = dict(schema_version=1, context=dict(schema_version=1, subject=scope, role="reviewer",
               factory=factory_pin, repositories=[project_pin]), profile=dict(
                   schema_version=1, profile_revision=1, launch=ref, harness_version="2.1.332",
                   harness_sha256=BINARY_SHA, model="claude-sonnet-4-6", model_route="anthropic-messages-offline",
                   mcp_route="disabled", policy_sha256=hashlib.sha256(b"offline reviewer fixture").hexdigest(),
                   required_capabilities=["role-instructions", "scoped-skills", "mcp-disabled"]))
    config = write(work / "profile.json", cfg)
    context = write(work / "context.json", {"schema_version": 1})
    ref_path = write(work / "ref.json", ref)
    out = work / "profiles"
    out.mkdir()
    args = ("--config", config, "--request", context, "--out", out)
    manifest = json.loads(run(factory, "profile", *args, env=env))
    assert manifest == json.loads(run(factory, "profile", "verify", *args, env=env))
    assert manifest["launch"] == ref and manifest["subject_revision"] == project_pin["revision"]
    assert manifest["harness"] == "claude-code" and manifest["role"] == "reviewer"
    inputs = {item["path"]: item["sha256"] for item in manifest["inputs"]}
    binding = {"role_sha256": inputs["instructions.md"]}
    for pack in manifest["skills"]:
        source = factory_pin if pack["scope"] == "factory" else project_pin
        assert pack["source"]["revision"] == source["revision"] and pack["source"]["scope"] == source["scope"]
        assert pack["native_alias"] == pack["scope"] + "-" + SKILL
        binding[pack["scope"]] = {"alias": pack["native_alias"], "body_sha256": pack["body_sha256"]}
    assert binding["project"]["body_sha256"] == hashlib.sha256(body.encode()).hexdigest()
    assert binding["project"]["body_sha256"] != binding["factory"]["body_sha256"]
    return dict(work=work, manifest=manifest, binding=binding, ref=ref_path,
                prepare=("--profile-config", config, "--context-request", context, "--profile-root", out),
                prepared=dict(manifest_sha256=manifest["digest"], subject_revision=manifest["subject_revision"],
                              config_sha256=inputs["settings.json"]))


def supervise(worker, home, directory, pair, env):
    state = directory / "journal"
    state.mkdir()
    cfg = dict(schema_version=1, instance="factory-f03", state_root=str(state),
               lima_home=str(home.resolve(strict=True)), lima_path=shutil.which("limactl", path=env["PATH"]))
    plain = write(directory / "worker-base.json", cfg)

    def call(op, config, *args, rejected=False):
        result = run(worker, op, "--config", config, *args, env=env, rejected=rejected)
        return result if rejected else json.loads(result)

    available = call("doctor", plain)
    digest = available["claude_reviewer_available_profile_sha256"]
    profile = write(directory / "worker-review.json", dict(cfg, claude_reviewer=True, native_profile_sha256=digest))
    identity = call("doctor", profile)["identity"]
    assert identity["native_profile_sha256"] == digest and identity["claude_version"] == "2.1.332"
    requests = []
    for item, delay in zip(pair, (35, 0), strict=True):
        now = datetime.now(timezone.utc).replace(microsecond=0)
        request = dict(schema_version=1, ref=item["manifest"]["launch"], kind="claude-review-offline",
                       runner_id=identity["runner_id"], boot_id=identity["boot_id"],
                       issued_at=now.isoformat().replace("+00:00", "Z"),
                       deadline=(now + timedelta(seconds=110)).isoformat().replace("+00:00", "Z"),
                       profile_sha256=digest, fixture_seconds=delay, output_limit=8192,
                       prepared_profile=item["prepared"], claude_review=item["binding"])
        requests.append(write(item["work"] / "launch.json", request))

    first, second = pair
    inspection = call("inspect", profile, "--request", requests[1], *second["prepare"])
    assert inspection["manifest"] == second["manifest"] and inspection["identity"] == identity
    assert re.fullmatch(r"[0-9a-f]{64}", inspection["request_sha256"])
    smoke = write(directory / "worker-smoke.json", dict(
        cfg, claude_fixture=True, native_profile_sha256=available["claude_available_profile_sha256"]))
    call("start", smoke, "--request", requests[1], *second["prepare"], rejected=True)
    call("start", profile, "--request", requests[1], *first["prepare"], rejected=True)
    staged = second["prepare"][-1] / second["manifest"]["directory"] / "instructions.md"
    original = staged.read_bytes()
    try:
        staged.chmod(0o600)
        staged.write_bytes(original + b"Unreviewed change")
        staged.chmod(0o400)
        call("start", profile, "--request", requests[1], *second["prepare"], rejected=True)
    finally:
        staged.chmod(0o600)
        staged.write_bytes(original)
        staged.chmod(0o400)

    a = call("start", profile, "--request", requests[0], *first["prepare"])
    assert a["state"] == "running" and a["lease_occupied"], a
    unit = a["unit_name"]
    assert re.fullmatch(r"factory-[a-f0-9]{64}\.service", unit), unit
    guest_env = dict(env, LIMA_HOME=str(home))
    hold = """
for i in $(seq 1 60); do
  if grep -Fxq "$2" \
      "/var/lib/factory-worker/${1%.service}/stderr"; then exit 0; fi
  sleep .25
done
exit 1
"""
    try:
        run(cfg["lima_path"], "--tty=false", "shell", "--workdir", "/tmp", cfg["instance"],
            "sudo", "-n", "/bin/sh", "-ceu", hold, "between-turns", unit, FIRST_REPLY, env=guest_env, timeout=25)
        b = call("start", profile, "--request", requests[1], *second["prepare"])
        assert b["unit_name"] != unit, b
    finally:
        canceled = call("cancel", profile, "--ref", first["ref"])
    assert canceled["state"] == "stopped" and not canceled["lease_occupied"], canceled
    assert all(canceled["observation"]["stop_proof"].values())
    assert canceled["observation"]["claude"].get("review") is None
    stopped_output = canceled["observation"]["output"]
    assert stopped_output["stdout_bytes"] == 0 and stopped_output["status"] == "captured", canceled
    first_marker = (FIRST_REPLY + "\n").encode()
    assert not stopped_output["truncated"] and stopped_output["stderr_bytes"] == len(first_marker)
    assert stopped_output["stderr_sha256"] == hashlib.sha256(first_marker).hexdigest()
    until = time.monotonic() + 45
    while b["state"] == "running" and time.monotonic() < until:
        time.sleep(.3)
        b = call("status", profile, "--ref", second["ref"])
    assert b["state"] == "exited" and not b["lease_occupied"] and b["observation"]["exit_code"] == 0, b
    assert all(b["observation"]["stop_proof"].values())
    both_markers = first_marker + (RELEASE_SECOND + "\n").encode()
    finished_output = b["observation"]["output"]
    assert not finished_output["truncated"] and finished_output["stderr_bytes"] == len(both_markers)
    assert finished_output["stderr_sha256"] == hashlib.sha256(both_markers).hexdigest()
    assert b["request_digest"] == inspection["request_sha256"]
    observed = b["observation"]["claude"]["review"]
    assert observed["manifest_sha256"] == second["manifest"]["digest"]
    assert observed["role_sha256"] == second["binding"]["role_sha256"]
    assert observed["turns"] == [second["binding"]["factory"], second["binding"]["project"]]
    assert (observed["request_count"], observed["tool_count"], observed["mcp_server_count"]) == (2, 0, 0)
    assert observed["builtin_plugin_count"] == 3 and observed["skill_count"] == 2
    assert observed["usage"] == {"input_tokens": 22, "output_tokens": 8}
    for final, request, item in zip((canceled, b), requests, pair, strict=True):
        assert call("start", profile, "--request", request) == final
        assert call("status", profile, "--ref", item["ref"]) == final
        write(item["work"] / "receipt.json", final)
    return {"profile_sha256": digest, "cancel_state": canceled["state"], "review": observed}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--factory", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True, help="New private fixture directory")
    parser.add_argument("--worker", type=Path)
    parser.add_argument("--lima-home", type=Path)
    parser.add_argument("--object-format", choices=("sha1", "sha256"), default="sha1",
                        help="Git object format for both disposable projects (default: sha1)")
    args = parser.parse_args()
    if not __debug__ or bool(args.worker) != bool(args.lima_home):
        parser.error("Use checked Python and supply --worker and --lima-home together for guest execution.")
    os.umask(0o077)
    directory = args.out.resolve()
    directory.mkdir(mode=0o700)
    env = {key: os.environ[key] for key in ("HOME", "USER", "LOGNAME", "PATH") if key in os.environ}
    env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL="/dev/null", GIT_NO_REPLACE_OBJECTS="1",
               GIT_TERMINAL_PROMPT="0", LC_ALL="C")
    shared_run = dict(workflow_id="reviewer-fixture", run_id=uuid4().hex)
    pair = [prepare(args.factory.resolve(strict=True), directory, label, shared_run, env, args.object_format)
            for label in ("review-a", "review-b")]
    assert pair[0]["binding"]["project"] != pair[1]["binding"]["project"]
    summary = {"object_format": args.object_format, "prepared": [item["manifest"]["digest"] for item in pair]}
    if args.worker:
        summary.update(supervise(args.worker.resolve(strict=True), args.lima_home, directory, pair, env))
    print(json.dumps(summary, sort_keys=True))


if __name__ == "__main__":
    main()
