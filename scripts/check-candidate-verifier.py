"""Verify the failing base and an operator-prepared correction on the isolated worker."""

import argparse
import base64
from copy import deepcopy
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import subprocess
import time
from uuid import uuid4

BASE = "def clamp_percent(value):\n    return max(0, value)\n"
FIX = "def clamp_percent(value):\n    if value < 0:\n        return 0\n    if value > 100:\n        return 100\n    return value\n"
WRONG = "def clamp_percent(value):\n    return max(0, min(value, 99))\n"


CLI_SOURCE = """import argparse
import sys

parser = argparse.ArgumentParser()
parser.add_argument("--rounded", action="store_true")
args = parser.parse_args()
text = sys.stdin.read().strip()
if not text.isascii() or not text.isdecimal():
    print("synthetic invalid input diagnostic", file=sys.stderr)
    raise SystemExit(2)
minutes = int(text)
print((minutes + (ROUNDING if args.rounded else 0)) // 60)
"""
CLI_FORGED = """print('{"verdict":"passed","marker":"synthetic false receipt"}')
"""
OVERFLOW_FRAME = b'{"failure":"stdout_limit","observed_bytes":257}\n'
REPOSITORY_TEST = "tests/test_native_recipe.py"
NATIVE_RECIPE = "internal/adapters/lima/native.sh"
RECIPE_START = '  cat > "$record/native.toml" <<\'TOML\'\n'
MINIMAL_RETRIES = ("[features]\nunbounded_connection_retries=false\n"
                   "[model_providers.factory_fixture]\nrequest_max_retries=0\nstream_max_retries=0\n")
RETRY_TASK = ("Strengthen test_unprepared_retry_fields_are_in_supported_sections in "
              "tests/test_native_recipe.py. Reject any of the three retry keys at the TOML document root, "
              "even when its expected value is also present in the correct section. Preserve the positive "
              "checks and the existing checks for keys misplaced in the other sections. "
              "Keep the change in this test file.\n")


def repository_task_inputs(source, revision, run, env):
    if run("git", "-C", source, "rev-parse", "--verify", "--end-of-options", revision + "^{commit}") != revision:
        raise ValueError("supply the full Git commit ID for the reviewed factory revision")

    def blob(path):
        entry = run("git", "-C", source, "ls-tree", revision, "--", path)
        assert entry.startswith("100644 blob ") and entry.endswith("\t" + path), entry
        return subprocess.check_output(("git", "-C", source, "show", f"{revision}:{path}"), env=env,
                                       timeout=35).decode("utf-8")

    base = blob(REPOSITORY_TEST)
    recipe = blob(NATIVE_RECIPE)
    assert recipe.count(RECIPE_START) == 1
    _, start, block = recipe.partition(RECIPE_START)
    toml, delimiter, _ = block.partition("\nTOML\n")
    assert start and delimiter
    # The ordinary unittest method receives the actual pinned here-document
    # for the empty input case. Other cases substitute only its TOML body.
    driver = f'''import io
import runpy
import sys
from types import SimpleNamespace
import unittest

incoming = sys.stdin.read()
recipe = {start!r} + incoming + "TOML\\n" if incoming else {start + toml + delimiter!r}
method = "test_unprepared_retry_fields_are_in_supported_sections"
test = runpy.run_path(sys.argv[1])["NativeRecipeTest"]
getattr(test, method).__globals__["RECIPE"] = SimpleNamespace(read_text=lambda: recipe)
result = unittest.TextTestRunner(stream=io.StringIO()).run(unittest.TestSuite([test(method)]))
sys.exit(0 if result.wasSuccessful() else 1)
'''
    assert len(driver.encode()) <= 4096
    cases = [
        ("", 0),
        (MINIMAL_RETRIES, 0),
        ("request_max_retries=3\n" + MINIMAL_RETRIES, 1),
        ("stream_max_retries=3\n" + MINIMAL_RETRIES, 1),
        ("unbounded_connection_retries=true\n" + MINIMAL_RETRIES, 1),
        (MINIMAL_RETRIES.replace("[model_providers", "request_max_retries=3\n[model_providers"), 1),
    ]
    definition = {"schema_version": 2, "file": REPOSITORY_TEST, "driver": driver,
                  "cases": [{"args": [], "stdin": stdin, "expected_stdout": "", "expected_exit": code}
                            for stdin, code in cases]}
    identities = {"base_revision": revision, "tree_object_id": run("git", "-C", source, "rev-parse", revision + "^{tree}"),
                  "test_file": REPOSITORY_TEST, "test_sha256": hashlib.sha256(base.encode()).hexdigest(),
                  "recipe_file": NATIVE_RECIPE, "recipe_sha256": hashlib.sha256(recipe.encode()).hexdigest(),
                  "driver_sha256": hashlib.sha256(driver.encode()).hexdigest()}
    return base, definition, identities


def repository_verification(case, revision, run, env):
    repo = Path(__file__).resolve().parents[1]
    assert run("git", "-C", repo, "rev-parse", "--verify", "--end-of-options", revision + "^{commit}") == revision
    source = case / "repository"
    run("git", "clone", "--quiet", "--no-hardlinks", "--no-tags", "--no-checkout", repo, source)
    run("git", "-C", source, "-c", "core.hooksPath=/dev/null", "checkout", "--quiet", "--detach", revision)
    base, definition, identities = repository_task_inputs(source, revision, run, env)
    anchor = "        config = tomllib.loads(blocks[0])\n"
    method = "    def test_unprepared_retry_fields_are_in_supported_sections(self):\n"
    assert base.count(anchor) == 1 and base.count(method) == 1 and base.endswith("\n")
    names = ("request_max_retries", "stream_max_retries", "unbounded_connection_retries")
    reference = "".join(f"        self.assertNotIn({name!r}, config)\n" for name in names)
    proposals = (
        # The importer requires one changed blob. A trailing blank line lets
        # the actual base behavior use the same import and verification path.
        ("base-behavior", "failed", base + "\n"),
        ("corrected", "passed", base.replace(anchor, anchor + reference)),
        ("wrong-partial", "failed", base.replace(anchor, anchor + reference.splitlines(keepends=True)[0])),
        ("always-pass", "failed", base.replace(method, method + "        return\n")),
    )
    expected_exits = [case["expected_exit"] for case in definition["cases"]]
    identities["observed_case_exits"] = {"base-behavior": [0, 0, 0, 0, 0, 1],
                                         "corrected": expected_exits,
                                         "wrong-partial": [0, 0, 1, 0, 0, 1],
                                         "always-pass": [0] * len(expected_exits)}
    return source, base, definition, proposals, identities


def prepare_repository_task(lab, revision):
    os.umask(0o077)
    repo = Path(__file__).resolve().parents[1]
    env = {"PATH": "/usr/bin:/bin", "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1",
           "GIT_NO_REPLACE_OBJECTS": "1", "GIT_ALLOW_PROTOCOL": "", "GIT_OPTIONAL_LOCKS": "0"}

    def run(*args):
        return subprocess.check_output(args, env=env, text=True, timeout=35).strip()

    _, check, identities = repository_task_inputs(repo, revision, run, env)
    task = lab / "python-repository-task"
    task.mkdir(mode=0o700)
    for name, content in (("check.json", json.dumps(check, sort_keys=True) + "\n"),
                          ("instructions.txt", RETRY_TASK)):
        raw = content.encode("utf-8")
        (task / name).write_bytes(raw)
        identities[name] = hashlib.sha256(raw).hexdigest()
    (task / "inputs.json").write_text(json.dumps(identities, sort_keys=True) + "\n", encoding="utf-8")
    print(task)


def exercise(lab, python_cli_version, repository_revision=None):
    os.umask(0o077)
    python_cli = python_cli_version is not None or repository_revision is not None
    if repository_revision is not None:
        case = lab / "python-repository-verification"
    elif python_cli_version == 2:
        case = lab / "python-cli-v2-verification"
    else:
        case = lab / ("python-cli-verification" if python_cli else "candidate-verification")
    case.mkdir(mode=0o700)
    env = {key: os.environ[key] for key in ("HOME", "PATH") if key in os.environ}
    env.update(GIT_CONFIG_GLOBAL="/dev/null", GIT_CONFIG_NOSYSTEM="1", GIT_NO_REPLACE_OBJECTS="1")
    factory, worker = (lab / "bin" / name for name in ("factory", "factory-worker"))
    base_config = lab / "config.json"
    source_file = "tools/minutes.py" if python_cli else "percent.py"
    base_source = CLI_SOURCE.replace("ROUNDING", "0") if python_cli else BASE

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
        run("git", "-C", repo, "add", source_file)
        run("git", "-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "-c", "core.hooksPath=/dev/null", "commit", "-qm", "Review the synthetic source")
        return run("git", "-C", repo, "rev-parse", "HEAD")

    run(factory, "fixture", "--dir", case / "pair", "--object-format", "sha256", "--project-mode", "shared")
    enrollment = json.loads((case / "pair/enrollment-a.json").read_text())
    peer = case / "pair/enrollment-b.json"
    repository = None
    if repository_revision is not None:
        source, base_source, definition, proposals, repository = repository_verification(case, repository_revision, run, env)
        source_file = REPOSITORY_TEST
        enrollment["repository_path"] = str(source)
        enrollment["base_revision"] = repository_revision
    else:
        source = Path(enrollment["repository_path"])
        # A candidate-provided check cannot replace the controller-owned one.
        (source / "check.py").write_text('print("candidate check: passed")\n')
        run("git", "-C", source, "add", "check.py")
        (source / source_file).parent.mkdir(exist_ok=True)
        (source / source_file).write_text(base_source)
        enrollment["base_revision"] = commit(source)
    enrollment_file = save("enrollment.json", enrollment)
    attempts = case / "attempts"
    attempts.mkdir(mode=0o700)
    worker_config = json.loads(base_config.read_text())
    if repository is not None:
        worker_config["python_check"] = definition
        base_config = save("repository-worker.json", worker_config)
    elif python_cli:
        worker_config["python_check"] = {"schema_version": python_cli_version, "file": source_file, "cases": [
            {"args": ["--rounded"], "stdin": "1\n", "expected_stdout": "1\n", "expected_exit": 0},
            {"args": ["--rounded"], "stdin": "61\n", "expected_stdout": "2\n", "expected_exit": 0},
            {"args": [], "stdin": "61\n", "expected_stdout": "1\n", "expected_exit": 0},
            {"args": ["--rounded"], "stdin": "invalid\n", "expected_stdout": "", "expected_exit": 2},
        ]}
        base_config = save("cli-worker.json", worker_config)
    journal = Path(worker_config["state_root"])
    doctor = json.loads(run(worker, "doctor", "--config", base_config))
    assert doctor["api_auth"] == "missing"
    identity = doctor["identity"]
    run_namespace = uuid4().hex
    receipts, requests, references = [], [], []
    if repository is not None:
        repository["check_sha256"] = doctor["available_candidate_check_sha256"]
    elif python_cli:
        proposals = (
            ("corrected", "passed", CLI_SOURCE.replace("ROUNDING", "59")),
            ("wrong", "failed", CLI_SOURCE.replace("ROUNDING", "58")),
            ("false-receipt", "failed", CLI_FORGED),
            ("at-output-limit", "failed", 'print("x" * 256, end="")\n'),
            ("oversized", "failed" if python_cli_version == 2 else None, 'print("x" * 257, end="")\n'),
        )
        if python_cli_version == 2:
            proposals += (("forged-output-limit", "failed", f"print({OVERFLOW_FRAME.decode()!r}, end='')\n"),)
    else:
        proposals = (("base", "failed", BASE), ("corrected", "passed", FIX), ("wrong", "failed", WRONG))
    for name, expected, text in proposals:
        builder = {"scope": enrollment["scope"],
                   "run": {"workflow_id": "candidate-verification", "run_id": f"{run_namespace}-{name}"},
                   "step_id": "builder", "attempt_id": "one", "launch_id": "one"}
        builder_file = save(f"{name}-builder.json", builder)
        candidate_flags = ("--root", attempts, "--enrollment", enrollment_file, "--ref", builder_file)
        prepared = json.loads(run(factory, "candidate", "prepare", *candidate_flags))
        checkout = Path(prepared["worktree"])
        if python_cli:
            approval = save(f"{name}-write.json", {
                "schema_version": 1, "launch": builder,
                "enrollment_sha256": prepared["binding"]["enrollment_sha256"],
                "workspace_sha256": prepared["workspace_sha256"], "base_revision": enrollment["base_revision"],
                "base_tree_object_id": prepared["tree_object_id"], "file": source_file,
                "preimage_sha256": hashlib.sha256(base_source.encode()).hexdigest(),
            })
            proposal = case / f"{name}-proposal.txt"
            proposal.write_text(text)
            run(factory, "candidate", "apply", *candidate_flags, "--scope", approval, "--proposal", proposal)
        elif name != "base":
            (checkout / source_file).write_text(text)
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
        if python_cli:
            request["verification"]["file"] = source_file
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
        references.append(ref_file)
        end = time.monotonic() + 25
        while receipt["lease_occupied"] and time.monotonic() < end:
            time.sleep(0.2)
            receipt = json.loads(run(worker, "status", "--config", base_config, "--ref", ref_file))
        assert receipt["state"] == "exited" and not receipt["lease_occupied"], receipt
        observation = receipt["observation"]
        assert observation["exit_code"] == (2 if expected is None else 0)
        if python_cli:
            assert observation["output"]["stderr_bytes"] == 0
            assert "synthetic false receipt" not in json.dumps(observation)
        if expected is None:
            assert "verification" not in observation, observation
        else:
            wanted = {"binding_sha256": facts["binding"]["candidate_check_sha256"],
                      "verdict": expected, "observed_sha256": observation["output"]["stdout_sha256"]}
            if repository is not None:
                exits = repository["observed_case_exits"][name]
                frame = json.dumps([{"exit": code, "stdout": ""} for code in exits], separators=(",", ":")) + "\n"
                assert wanted["observed_sha256"] == hashlib.sha256(frame.encode()).hexdigest(), observation
            if name in ("at-output-limit", "forged-output-limit"):
                candidate_stdout = b"x" * 256 if name == "at-output-limit" else OVERFLOW_FRAME
                encoded = base64.b64encode(candidate_stdout).decode("ascii")
                count = len(worker_config["python_check"]["cases"])
                frame = json.dumps([{"exit": 0, "stdout": encoded}] * count, separators=(",", ":"))
                assert wanted["observed_sha256"] == hashlib.sha256((frame + "\n").encode()).hexdigest()
            if name == "oversized":
                wanted["failure_reason"] = "stdout_limit"
                # The supervisor emitted only bounded metadata for overflow.
                assert wanted["observed_sha256"] == hashlib.sha256(OVERFLOW_FRAME).hexdigest()
                assert observation["output"]["stdout_bytes"] == len(OVERFLOW_FRAME) and not observation["output"]["truncated"]
            assert observation["verification"] == wanted, observation
        assert observation["stop_proof"] == {"unit_absent": True, "cgroup_absent": True, "start_fenced": True}
        assert receipt["authorization"]["request_sha256"] == receipt["request_digest"]
        assert receipt["authorization"]["policy_sha256"] == request["policy_sha256"]
        assert current == json.loads(run(factory, "candidate", "inspect", *candidate_flags))
        receipts.append({"candidate": request["verification"], "receipt": receipt})
    assert run("git", "-C", source, "rev-parse", "HEAD") == enrollment["base_revision"]
    assert (source / source_file).read_bytes() == base_source.encode("utf-8")
    if repository is not None:
        assert not run("git", "-C", source, "status", "--porcelain")
        assert hashlib.sha256((source / NATIVE_RECIPE).read_bytes()).hexdigest() == repository["recipe_sha256"]
    for item, request_file, ref_file in zip(receipts, requests, references, strict=True):
        assert json.loads(run(worker, "start", "--config", base_config, "--request", request_file)) == item["receipt"]
        assert json.loads(run(worker, "status", "--config", base_config, "--ref", ref_file)) == item["receipt"]
    summary = {"verification": receipts, "synthetic": True}
    if repository is not None:
        summary["repository"] = repository
    print(json.dumps(summary, sort_keys=True))


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("lab", type=Path)
    profiles = cli.add_mutually_exclusive_group()
    profiles.add_argument("--python-cli", dest="python_cli_version", action="store_const", const=1)
    profiles.add_argument("--python-cli-v2", dest="python_cli_version", action="store_const", const=2)
    profiles.add_argument("--python-repository-test", metavar="REVISION",
                          help="exercise a full operator-reviewed factory commit without a model")
    profiles.add_argument("--prepare-python-repository-task", metavar="REVISION",
                          help="export the task and independent check for an exact factory commit")
    args = cli.parse_args()
    if not args.lab.is_absolute() or not __debug__:
        cli.error("use an absolute disposable lab path with assertions enabled")
    if args.prepare_python_repository_task:
        try:
            prepare_repository_task(args.lab, args.prepare_python_repository_task)
        except ValueError as error:
            cli.error(str(error))
        except FileExistsError:
            cli.error("the task directory already exists; use a fresh lab")
        except (AssertionError, OSError, subprocess.SubprocessError):
            cli.error("could not prepare the task against that factory revision")
    else:
        exercise(args.lab, args.python_cli_version, args.python_repository_test)
