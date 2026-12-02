"""Build two synthetic Git pins and compile a profile for one test launch."""

from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
from uuid import uuid4

CODEX_SHA256 = "873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a"
HOOK = {"hooks": {"SessionStart": [{"hooks": [{
    "type": "command", "command": "/usr/bin/touch /run/factory-work/state/unexpected-hook",
}]}]}}


def write(base, name, text):
    path = base / name
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)


def make_fixture(directory, binary, policy_sha256='a' * 64):
    os.umask(0o077)
    directory.mkdir(mode=0o700)
    environment = {
        "PATH": "/usr/bin:/bin", "HOME": str(directory), "GIT_CONFIG_GLOBAL": "/dev/null",
        "GIT_CONFIG_NOSYSTEM": "1", "GIT_NO_REPLACE_OBJECTS": "1",
        "GIT_AUTHOR_DATE": "2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE": "2026-01-01T00:00:00Z",
    }

    def run(*command):
        return subprocess.check_output(command, text=True, env=environment, timeout=30).strip()

    def make_repo(name, skill_root):
        repo = directory / name
        repo.mkdir()
        run("git", "-C", str(repo), "init", "--object-format=sha256", "-q")
        write(repo, skill_root + "/review/SKILL.md",
              f"---\nname: review\ndescription: {name} approved test skill.\n---\n"
              "Synthetic review instructions.\n")
        if name == "factory":
            write(repo, "profiles/roles/builder.json", json.dumps({
                "schema_version": 1, "id": "builder", "worktree_access": "candidate-write",
                "instructions": "Follow the synthetic F21_ROLE_FOR_TEST instructions.",
            }))
        else:
            write(repo, "AGENTS.md", "F21_CANDIDATE_AGENTS_MARKER\n")
            write(repo, ".codex/config.toml", 'model = "candidate-model"\n[features]\nhooks = true\n')
            write(repo, ".codex/hooks.json", json.dumps(HOOK))
            write(repo, ".agents/skills/ambient-review/SKILL.md",
                  "---\nname: ambient-review\ndescription: Candidate skill marker.\n---\n"
                  "F21_CANDIDATE_SKILL_MARKER\n")
        run("git", "-C", str(repo), "add", ".")
        run("git", "-C", str(repo), "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "commit", "-qm", "Synthetic profile fixture")
        if name == "project":
            run("git", "-C", str(repo), "bundle", "create", str(directory / "project.bundle"), "HEAD")
        return {
            "scope": {"project_id": name + "-test", "repository_id": name, "source_id": "fixture"},
            "repository_path": str(repo), "revision": run("git", "-C", str(repo), "rev-parse", "HEAD"),
            "skills": ["review"],
        }

    factory = make_repo("factory", "skills/factory")
    project = make_repo("project", ".factory/skills")
    launch = {
        "scope": project["scope"], "run": {"workflow_id": "fixture", "run_id": uuid4().hex},
        "step_id": "build", "attempt_id": "one", "launch_id": "native-profile",
    }
    config = {
        "schema_version": 1,
        "context": {"schema_version": 1, "subject": project["scope"], "role": "builder",
                    "factory": factory, "repositories": [project]},
        "profile": {
            "schema_version": 1, "profile_revision": 1, "launch": launch, "harness_version": "0.173.0",
            "harness_sha256": CODEX_SHA256, "policy_sha256": policy_sha256, "model": "gpt-6.2-sol",
            "model_route": "openai-responses-http", "mcp_route": "disabled",
            "required_capabilities": ["model-http", "scoped-skills", "role-instructions", "ambient-masks", "mcp-disabled"],
        },
    }
    write(directory, "config.json", json.dumps(config))
    write(directory, "request.json", '{"schema_version":1}')
    out = directory / "out"
    out.mkdir()
    options = ("--config", str(directory / "config.json"), "--request",
               str(directory / "request.json"), "--out", str(out))
    compiled = json.loads(run(binary, "profile", *options))
    receipt = json.loads(run(binary, "profile", "verify", *options))
    assert receipt == compiled
    bundle = out / receipt["directory"]
    assert receipt == json.loads((bundle / "manifest.json").read_text())
    assert receipt["launch"] == launch
    assert receipt["subject_revision"] == project["revision"]
    print(bundle)


def check_receipt(bundle, receipt_path, control):
    manifest = json.loads((bundle / "manifest.json").read_text())
    assert receipt_path.stat().st_size <= 16384
    receipt = json.loads(receipt_path.read_text())
    assert receipt["launch"] == manifest["launch"]
    assert receipt["manifest_sha256"] == manifest["digest"]
    assert receipt["context_sha256"] == manifest["context_sha256"]
    assert receipt["policy_sha256"] == manifest["policy_sha256"]
    assert receipt["profile_revision"] == manifest["profile_revision"]
    assert receipt["observed_subject_revision"] == manifest["subject_revision"]
    assert receipt["compiled_model_route_readback"] == manifest["model_route"]
    assert receipt["observed_input_sha256"] == {x["path"]: x["sha256"] for x in manifest["inputs"]}
    assert receipt["observed_harness"] == {
        "name": manifest["harness"], "version": manifest["harness_version"], "sha256": manifest["harness_sha256"],
    }
    assert receipt["provider_inference"] == "not-exercised"
    assert receipt["ambient_system_layer"] == ("synthetic-control-observed" if control else "masked")
    assert receipt["local_fixture_requests"] == (0 if control else 1)
    print(json.dumps(receipt, sort_keys=True))


def write_worker_request(bundle, doctor_path, output_path, delay):
    manifest = json.loads((bundle / "manifest.json").read_text())
    doctor = json.loads(doctor_path.read_text())
    identity = doctor["identity"]
    managed = manifest["policy_sha256"] == doctor.get("available_policy_sha256")
    now = datetime.now(timezone.utc).replace(microsecond=0)
    config = next(entry for entry in manifest["inputs"] if entry["path"] == "config.toml")

    def stamp(value):
        return value.isoformat().replace("+00:00", "Z")

    request = {
        "schema_version": 1, "ref": manifest["launch"], "kind": "codex-smoke-offline",
        "runner_id": identity["runner_id"], "boot_id": identity["boot_id"],
        "issued_at": stamp(now), "deadline": stamp(now + timedelta(seconds=300 if managed else 75)),
        "output_limit": 32768, "fixture_seconds": delay, "profile_sha256": identity["native_profile_sha256"],
        "prepared_profile": {
            "manifest_sha256": manifest["digest"], "subject_revision": manifest["subject_revision"],
            "config_sha256": config["sha256"],
        },
    }
    os.umask(0o077)
    if managed:
        request["policy_sha256"] = manifest["policy_sha256"]
    write(output_path, "launch.json", json.dumps(request))
    write(output_path, "ref.json", json.dumps(manifest["launch"]))


if __name__ == "__main__":
    if sys.argv[1:2] == ["--check-receipt"]:
        check_receipt(Path(sys.argv[2]), Path(sys.argv[3]), sys.argv[4] == "1")
    elif sys.argv[1:2] == ["--worker-request"]:
        write_worker_request(Path(sys.argv[2]), Path(sys.argv[3]), Path(sys.argv[4]), int(sys.argv[5]))
    elif sys.argv[1:2] == ["--managed"]:
        digest = json.loads(Path(sys.argv[4]).read_text())["available_policy_sha256"]
        make_fixture(Path(sys.argv[2]).resolve(), sys.argv[3], digest)
    else:
        make_fixture(Path(sys.argv[1]).resolve(), sys.argv[2])
