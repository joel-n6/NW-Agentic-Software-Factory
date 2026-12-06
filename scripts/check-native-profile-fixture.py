"""Build two synthetic Git pins and compile a profile for one test launch."""

from copy import deepcopy
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from time import monotonic, sleep
from uuid import uuid4

CODEX_SHA256 = "873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a"
HOOK = {"hooks": {"SessionStart": [{"hooks": [{
    "type": "command", "command": "/usr/bin/touch /run/factory-work/state/unexpected-hook",
}]}]}}


def write(base, name, text):
    path = base / name
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)


def make_fixture(directory, binary, *, worker=None, lima_home=None, policy_sha256="a" * 64, model="gpt-6.2-sol"):
    os.umask(0o077)
    directory.mkdir(mode=0o700)
    environment = {
        "PATH": "/usr/bin:/bin", "HOME": str(directory), "GIT_CONFIG_GLOBAL": "/dev/null",
        "GIT_CONFIG_NOSYSTEM": "1", "GIT_NO_REPLACE_OBJECTS": "1",
        "GIT_AUTHOR_DATE": "2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE": "2026-01-01T00:00:00Z",
    }

    def run(*command):
        return subprocess.check_output(command, text=True, env=environment, timeout=30).strip()

    def commit(repo, message):
        run("git", "-C", str(repo), "add", ".")
        run("git", "-C", str(repo), "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "commit", "-qm", message)
        return run("git", "-C", str(repo), "rev-parse", "HEAD")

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
        revision = commit(repo, "Synthetic profile fixture")
        if name == "project":
            run("git", "-C", str(repo), "bundle", "create", str(directory / "project.bundle"), "HEAD")
        return {
            "scope": {"project_id": name + "-test", "repository_id": name, "source_id": "fixture"},
            "repository_path": str(repo), "revision": revision,
            "skills": ["review"],
        }

    if worker is not None:
        journal = directory / "journal"
        journal.mkdir()
        worker_config = directory / "worker.json"
        doctor_path = directory / "doctor.json"
        worker_values = {
            "schema_version": 1, "state_root": str(journal), "lima_path": str(directory / "no-runner"),
            "lima_home": str(directory / "no-lima-state"), "instance": "factory-f03",
        }
        identity = {"identity": {
            "runner_id": "offline-test", "boot_id": "offline-test", "native_profile_sha256": "b" * 64,
        }}
        if lima_home is not None:
            worker_values.update(lima_home=str(lima_home), lima_path=shutil.which("limactl"))
            # The dedicated Lima instance uses the caller's home for its host identity.
            # No provider, proxy or harness settings enter the child's environment.
            environment["HOME"] = str(Path.home())
            write(directory, worker_config.name, json.dumps(worker_values))
            identity = json.loads(run(worker, "doctor", "--config", str(worker_config)))
            assert identity["api_auth"] == "missing"
            worker_values["native_profile_sha256"] = identity["native_available_profile_sha256"]
            write(directory, worker_config.name, json.dumps(worker_values))
            identity = json.loads(run(worker, "doctor", "--config", str(worker_config)))
            assert identity["api_auth"] == "missing"
            policy_sha256 = identity["available_policy_sha256"]
        write(directory, worker_config.name, json.dumps(worker_values))
        write(directory, doctor_path.name, json.dumps(identity))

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
            "harness_sha256": CODEX_SHA256, "policy_sha256": policy_sha256, "model": model,
            "model_route": "openai-responses-http", "mcp_route": "disabled",
            "required_capabilities": ["model-http", "scoped-skills", "role-instructions", "ambient-masks", "mcp-disabled"],
        },
    }
    write(directory, "request.json", '{"schema_version":1}')
    out = directory / "out"
    out.mkdir()

    def options(name, request="request.json"):
        return ("--config", str(directory / name), "--request", str(directory / request), "--out", str(out))

    def prepare(name, reviewed):
        write(directory, name, json.dumps(reviewed))
        receipt = json.loads(run(binary, "profile", *options(name)))
        assert receipt == json.loads(run(binary, "profile", "verify", *options(name)))
        bundle = out / receipt["directory"]
        assert receipt == json.loads((bundle / "manifest.json").read_text())
        assert receipt["launch"] == reviewed["profile"]["launch"]
        assert receipt["subject_revision"] == reviewed["context"]["repositories"][0]["revision"]
        return receipt

    original = prepare("config.json", config)
    bundle = out / original["directory"]
    if worker is None:
        print(bundle)
        return

    def reject(code, *command):
        result = subprocess.run(command, env=environment, capture_output=True, text=True, timeout=30)
        assert result.returncode == 1 and not result.stdout, result
        assert json.loads(result.stderr)["code"] == code, result
        return json.loads(result.stderr)["message"]

    def inputs(receipt):
        return {entry["path"]: entry["sha256"] for entry in receipt["inputs"]}

    def snapshot(receipt):
        root = out / receipt["directory"]
        return {path: (root / path).read_bytes() for path in ("manifest.json", *inputs(receipt))}

    original_bytes = snapshot(original)
    project_repo = Path(project["repository_path"])
    skill = ".factory/skills/review/SKILL.md"
    v2_skill = (project_repo / skill).read_text().replace(
        "project approved test skill.", "project approved test skill F21_PROFILE_V2.",
    )
    write(project_repo, skill, v2_skill + "Synthetic rollout revision 2.\n")
    candidate_revision = commit(project_repo, "Synthetic rollout candidate")
    new_bundle = directory / "project-v2.bundle"
    run("git", "-C", str(project_repo), "bundle", "create", str(new_bundle), "HEAD")

    # A new checkout HEAD and an explicit candidate request cannot override the reviewed pin.
    assert original == json.loads(run(binary, "profile", "verify", *options("config.json")))
    write(directory, "unreviewed.json", json.dumps({"schema_version": 1, "subject_revision": candidate_revision}))
    reject("invalid", binary, "profile", *options("config.json", request="unreviewed.json"))

    # This later candidate is outside both of the reviewed subject pins.
    write(project_repo, skill, v2_skill + "Unreviewed fixture edit.\n")
    commit(project_repo, "Unreviewed synthetic candidate")
    unreviewed_bundle = directory / "unreviewed.bundle"
    run("git", "-C", str(project_repo), "bundle", "create", str(unreviewed_bundle), "HEAD")

    def worker_args(receipt, config_name, subject_bundle, request_dir):
        write_worker_request(out / receipt["directory"], doctor_path, request_dir, 0)
        return (worker, "start", "--config", str(worker_config), "--request", str(request_dir / "launch.json"),
                "--profile-config", str(directory / config_name), "--context-request", str(directory / "request.json"),
                "--profile-root", str(out), "--subject-bundle", str(subject_bundle))

    for bundle_path in (unreviewed_bundle, new_bundle):
        rejected = worker_args(original, "config.json", bundle_path, directory / "rejected")
        assert reject("conflict", rejected[0], "inspect", *rejected[2:]) == "prepared payload does not match the pinned synthetic launch"
        assert not any(journal.iterdir())

    unsupported = deepcopy(config)
    unsupported["profile"]["required_capabilities"].append("ambient-auto-import")
    write(directory, "unsupported.json", json.dumps(unsupported))
    rejected = worker_args(original, "unsupported.json", directory / "project.bundle", directory / "rejected")
    reject("invalid", rejected[0], "inspect", *rejected[2:])
    assert not any(journal.iterdir())

    # Model two distinct operator decisions with fresh launch identity, then restore the v1 pins.
    def future(name, revision, subject):
        approved = deepcopy(config)
        approved["profile"]["profile_revision"] = revision
        approved["profile"]["launch"]["run"]["run_id"] = uuid4().hex
        approved["context"]["repositories"][0]["revision"] = subject
        return prepare(name, approved)

    rolled = future("rollout.json", 2, candidate_revision)
    restored = future("rollback.json", 1, project["revision"])
    receipts = (original, rolled, restored)
    assert len({r["digest"] for r in receipts}) == len({r["directory"] for r in receipts}) == 3
    assert [r["profile_revision"] for r in receipts] == [1, 2, 1]
    assert original["subject_revision"] == restored["subject_revision"] != rolled["subject_revision"]
    project_skill = "skills/project-review/SKILL.md"
    assert {path for path, digest in inputs(original).items() if inputs(rolled)[path] != digest} == {project_skill}
    assert inputs(original) == inputs(restored)
    assert snapshot(original) == original_bytes
    assert original == json.loads(run(binary, "profile", "verify", *options("config.json")))
    results = {"launches": [
        {key: receipt[key] for key in ("digest", "launch", "profile_revision", "subject_revision")}
        for receipt in receipts
    ], "unreviewed_request": "invalid", "unreviewed_worker_bundle": "conflict"}
    if lima_home is not None:
        results["native_receipts"] = supervise(
            directory, worker_args, run, reject, receipts, worker, worker_config,
        )
        assert snapshot(original) == original_bytes
    else:
        # Inspect validates each approved Git bundle and compiled profile before
        # consulting the runner. This host-only check supplies no runner.
        expected = "setup_required" if sys.platform == "darwin" and os.uname().machine == "arm64" else "incompatible_runner"
        for receipt, config_name, bundle_path in (
            (original, "config.json", directory / "project.bundle"), (rolled, "rollout.json", new_bundle),
        ):
            args = worker_args(receipt, config_name, bundle_path, directory / "inspected")
            reject(expected, args[0], "inspect", *args[2:])
        assert not any(journal.iterdir())
    print(json.dumps(results, sort_keys=True))


def supervise(directory, worker_args, run, reject, receipts, worker, worker_config):
    results, first_retry, first_journal = [], None, None
    cases = (("config.json", "project.bundle"), ("rollout.json", "project-v2.bundle"),
             ("rollback.json", "project.bundle"))
    for index, (manifest, (config, bundle)) in enumerate(zip(receipts, cases, strict=True)):
        request_dir = directory / f"launch-{index + 1}"
        args = worker_args(manifest, config, directory / bundle, request_dir)
        launch = json.loads((request_dir / "launch.json").read_text())
        if index == 0:
            reject("invalid", *args)
            assert not any((directory / "journal").iterdir())
        facts = json.loads(run(worker, "inspect", *args[2:]))
        grant = {"schema_version": 1, "grant_id": "native-profile-rollout", "binding": facts["binding"],
                 "effect": facts["effect"], "not_before": launch["issued_at"], "expires_at": launch["deadline"],
                 "max_output_bytes": facts["output_limit"]}
        approved = json.loads(worker_config.read_text())
        approved["managed_grant"] = grant
        write(request_dir, "approved.json", json.dumps(approved))
        receipt = json.loads(run(worker, "start", "--config", str(request_dir / "approved.json"), *args[4:]))
        end = monotonic() + 50
        while receipt["lease_occupied"] and monotonic() < end:
            sleep(0.25)
            receipt = json.loads(run(worker, "status", "--config", str(worker_config), "--ref", str(request_dir / "ref.json")))
        native = receipt["observation"]["native"]
        assert receipt["state"] == "exited" and not receipt["lease_occupied"] and receipt["observation"]["exit_code"] == 0
        assert native["files_verified"] and native["companion_absent"] and native["result"]["usage_source"] == "synthetic"
        assert native["prepared_profile"] == launch["prepared_profile"]
        assert receipt["authorization"]["policy_sha256"] == manifest["policy_sha256"]
        assert receipt["authorization"]["request_sha256"] == receipt["request_digest"]
        assert facts["binding"]["launch"] == manifest["launch"] == receipt["ref"]
        assert facts["binding"]["manifest_sha256"] == manifest["digest"]
        effective = native["effective_profile"]
        assert effective["manifest_sha256"] == manifest["digest"] and effective["harness_sha256"] == CODEX_SHA256
        assert effective["declared_upstream"] == manifest["model_route"]["upstream"]
        assert effective["route"]["authority"] == "loopback" and effective["route"]["upstream"].startswith("http://127.0.0.1:")
        assert effective["mcp"] == {"mode": "disabled", "servers": [], "tools": [], "schemas": [], "resources": []}
        assert effective["hooks_disabled"] and effective["skill_aliases"] == ["factory-review", "project-review"]
        assert receipt["observation"]["stop_proof"] == {
            "unit_absent": True, "cgroup_absent": True, "start_fenced": True,
        }
        write(request_dir, "receipt.json", json.dumps(receipt))
        results.append(receipt)
        if first_retry is None:
            first_retry = args[:6]
            first_journal = {path: path.read_bytes() for path in (directory / "journal").rglob("*.json")}
            assert first_journal
    assert len({receipt["request_digest"] for receipt in results}) == 3
    assert json.loads(run(*first_retry)) == results[0]
    assert all(path.read_bytes() == data for path, data in first_journal.items())
    return results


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
    observed = receipt["observed_fixture_route"]
    if control:
        assert observed is None
    else:
        assert observed["upstream"].startswith("http://127.0.0.1:") and observed["authority"] == "loopback"
        assert observed["model"] == manifest["model_route"]["model"]
    assert receipt["effective_configuration"]["mcp"] == {
        "mode": "disabled", "servers": [], "tools": [], "schemas": [], "resources": [],
    }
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
        "schema_version": 1, "ref": manifest["launch"],
        "kind": "codex-reviewed-responses" if identity.get("reviewed_gateway") else "codex-smoke-offline",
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
    if identity.get("credential_broker") is True:
        request["credential_broker"] = True
    write(output_path, "launch.json", json.dumps(request))
    write(output_path, "ref.json", json.dumps(manifest["launch"]))


if __name__ == "__main__":
    if sys.argv[1:2] == ["--check-receipt"]:
        check_receipt(Path(sys.argv[2]), Path(sys.argv[3]), sys.argv[4] == "1")
    elif sys.argv[1:2] == ["--rollout"]:
        assert len(sys.argv) in (5, 6)
        make_fixture(Path(sys.argv[2]).resolve(), sys.argv[3], worker=sys.argv[4],
                     lima_home=Path(sys.argv[5]).resolve() if len(sys.argv) == 6 else None)
    elif sys.argv[1:2] == ["--worker-request"]:
        write_worker_request(Path(sys.argv[2]), Path(sys.argv[3]), Path(sys.argv[4]), int(sys.argv[5]))
    elif sys.argv[1:2] == ["--managed"]:
        digest = json.loads(Path(sys.argv[4]).read_text())["available_policy_sha256"]
        model = sys.argv[5] if len(sys.argv) == 6 else "gpt-6.2-sol"
        if len(sys.argv) not in (5, 6) or model not in ("gpt-6.2-sol", "gpt-6-luna"):
            raise SystemExit("unsupported managed fixture model")
        make_fixture(Path(sys.argv[2]).resolve(), sys.argv[3], policy_sha256=digest, model=model)
    else:
        make_fixture(Path(sys.argv[1]).resolve(), sys.argv[2])
