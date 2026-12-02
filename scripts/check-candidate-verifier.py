"""Verify the failing base and an operator-prepared correction on the isolated worker."""

from copy import deepcopy
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import time
from uuid import uuid4

BASE = "def clamp_percent(value):\n    return max(0, value)\n"
FIX = "def clamp_percent(value):\n    if value < 0:\n        return 0\n    if value > 100:\n        return 100\n    return value\n"
WRONG = "def clamp_percent(value):\n    return max(0, min(value, 99))\n"


def exercise(lab):
    os.umask(0o077)
    case = lab / "candidate-verification"
    case.mkdir(mode=0o700)
    env = {key: os.environ[key] for key in ("HOME", "PATH") if key in os.environ}
    env.update(GIT_CONFIG_GLOBAL="/dev/null", GIT_CONFIG_NOSYSTEM="1", GIT_NO_REPLACE_OBJECTS="1")
    factory, worker = (lab / "bin" / name for name in ("factory", "factory-worker"))
    base_config = lab / "config.json"

    def run(*args):
        return subprocess.check_output(args, env=env, text=True, timeout=35).strip()

    def reject(code, *args):
        result = subprocess.run(args, env=env, capture_output=True, text=True, timeout=35)
        assert result.returncode == 1 and not result.stdout, result
        assert json.loads(result.stderr)["code"] == code, result

    def save(name, value):
        path = case / name
        path.write_text(json.dumps(value))
        return path

    def commit(repo):
        run("git", "-C", repo, "add", "percent.py")
        run("git", "-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "-c", "core.hooksPath=/dev/null", "commit", "-qm", "Review the synthetic source")
        return run("git", "-C", repo, "rev-parse", "HEAD")

    run(factory, "fixture", "--dir", case / "pair", "--object-format", "sha256", "--project-mode", "shared")
    enrollment = json.loads((case / "pair/enrollment-a.json").read_text())
    peer = case / "pair/enrollment-b.json"
    source = Path(enrollment["repository_path"])
    # A candidate-provided check cannot replace the controller-owned one.
    (source / "check.py").write_text('print("candidate check: passed")\n')
    run("git", "-C", source, "add", "check.py")
    (source / "percent.py").write_text(BASE)
    enrollment["base_revision"] = commit(source)
    enrollment_file = save("enrollment.json", enrollment)
    attempts = case / "attempts"
    attempts.mkdir(mode=0o700)
    worker_config = json.loads(base_config.read_text())
    journal = Path(worker_config["state_root"])
    doctor = json.loads(run(worker, "doctor", "--config", base_config))
    assert doctor["api_auth"] == "missing"
    identity = doctor["identity"]
    run_namespace = uuid4().hex
    receipts, requests = [], []
    for name, expected, text in (("base", "failed", BASE), ("corrected", "passed", FIX), ("wrong", "failed", WRONG)):
        builder = {"scope": enrollment["scope"],
                   "run": {"workflow_id": "candidate-verification", "run_id": f"{run_namespace}-{name}"},
                   "step_id": "builder", "attempt_id": "one", "launch_id": "one"}
        builder_file = save(f"{name}-builder.json", builder)
        candidate_flags = ("--root", attempts, "--enrollment", enrollment_file, "--ref", builder_file)
        prepared = json.loads(run(factory, "candidate", "prepare", *candidate_flags))
        checkout = Path(prepared["worktree"])
        if name != "base":
            (checkout / "percent.py").write_text(text)
            assert commit(checkout) != enrollment["base_revision"]
        current = json.loads(run(factory, "candidate", "inspect", *candidate_flags))
        ref = {**builder, "step_id": "verifier"}
        now = datetime.now(timezone.utc).replace(microsecond=0)
        request = {
            "schema_version": 1, "ref": ref, "kind": "deterministic-fixture",
            "runner_id": identity["runner_id"], "boot_id": identity["boot_id"],
            "issued_at": now.isoformat().replace("+00:00", "Z"),
            "deadline": (now + timedelta(minutes=2)).isoformat().replace("+00:00", "Z"),
            "output_limit": 4096, "fixture_seconds": 0, "policy_sha256": doctor["available_policy_sha256"],
            "verification": {
                "builder": builder, "enrollment_sha256": current["binding"]["enrollment_sha256"],
                "base_revision": current["binding"]["base_revision"], "candidate_revision": current["candidate_revision"],
                "tree_object_id": current["tree_object_id"], "source_sha256": hashlib.sha256(text.encode()).hexdigest(),
                "check_sha256": doctor["available_candidate_check_sha256"],
            },
        }
        request_file = save(f"{name}-request.json", request)
        requests.append(request_file)
        prefix = ("--request", request_file, "--candidate-root", attempts, "--candidate-enrollment")
        flags = (*prefix, enrollment_file)
        before = set(journal.iterdir())
        reject("invalid", worker, "start", "--config", base_config, *flags)
        reject("conflict", worker, "inspect", "--config", base_config, *prefix, peer)
        facts = json.loads(run(worker, "inspect", "--config", base_config, *flags))
        assert facts["binding"]["launch"] == ref and facts["binding"]["role"] == "verifier"
        assert facts["effect"] == {
            "kind": "candidate-check", "worktree_access": "read-only", "network": "loopback-only",
            "model_route": "disabled", "mcp_route": "disabled", "credentials": "none",
            "repository_writes": "denied", "publication": "denied",
        }
        grant = {"schema_version": 1, "grant_id": "approved-candidate-check", "binding": facts["binding"],
                 "effect": facts["effect"], "not_before": request["issued_at"], "expires_at": request["deadline"],
                 "max_output_bytes": request["output_limit"]}
        wrong = deepcopy(grant)
        wrong["binding"]["candidate_check_sha256"] = "f" * 64
        reject("conflict", worker, "start", "--config", save(f"{name}-wrong.json", {**worker_config, "managed_grant": wrong}), *flags)
        stale = deepcopy(request)
        stale["verification"]["tree_object_id"] = request["verification"]["base_revision"]
        stale_file = save(f"{name}-stale.json", stale)
        reject("conflict", worker, "inspect", "--config", base_config, "--request", stale_file, *flags[2:])
        assert before == set(journal.iterdir())
        approval = save(f"{name}-approved.json", {**worker_config, "managed_grant": grant})
        receipt = json.loads(run(worker, "start", "--config", approval, *flags))
        ref_file = save(f"{name}-ref.json", ref)
        end = time.monotonic() + 25
        while receipt["lease_occupied"] and time.monotonic() < end:
            time.sleep(0.2)
            receipt = json.loads(run(worker, "status", "--config", base_config, "--ref", ref_file))
        assert receipt["state"] == "exited" and not receipt["lease_occupied"], receipt
        observation = receipt["observation"]
        assert observation["exit_code"] == 0
        assert observation["verification"] == {"binding_sha256": facts["binding"]["candidate_check_sha256"],
                                               "verdict": expected,
                                               "observed_sha256": observation["output"]["stdout_sha256"]}
        assert observation["stop_proof"] == {"unit_absent": True, "cgroup_absent": True, "start_fenced": True}
        assert receipt["authorization"]["request_sha256"] == receipt["request_digest"]
        assert receipt["authorization"]["policy_sha256"] == request["policy_sha256"]
        assert current == json.loads(run(factory, "candidate", "inspect", *candidate_flags))
        receipts.append({"candidate": request["verification"], "receipt": receipt})
    assert run("git", "-C", source, "rev-parse", "HEAD") == enrollment["base_revision"]
    assert (source / "percent.py").read_text() == BASE
    for item, request_file in zip(receipts, requests, strict=True):
        assert json.loads(run(worker, "start", "--config", base_config, "--request", request_file)) == item["receipt"]
    print(json.dumps({"verification": receipts, "synthetic": True}, sort_keys=True))


if __name__ == "__main__":
    if len(sys.argv) != 2 or not Path(sys.argv[1]).is_absolute() or not __debug__:
        raise SystemExit("Usage: python3 -I scripts/check-candidate-verifier.py /absolute/disposable/lab")
    exercise(Path(sys.argv[1]))
