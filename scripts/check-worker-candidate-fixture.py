"""Exercise concurrent fixed candidate edits on a dedicated credential-free Lima guest."""

import base64
import hashlib
import json
import os
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from pathlib import Path
import subprocess
import sys
import tempfile
import time

BASE = b"# Disposable factory fixture\n"
RESULT = BASE + b"\nScoped worker edit.\n"
if not __debug__ or len(sys.argv) != 4 or sys.argv[2] not in ("shared", "separate") or sys.argv[3] not in ("sha1", "sha256"):
    sys.exit("Run with assertions enabled: check-worker-candidate-fixture.py LAB shared|separate sha1|sha256")
root = Path(sys.argv[1])
mode, fmt = sys.argv[2:4]
case = Path(tempfile.mkdtemp(prefix=f"{mode}-{fmt}.", dir=root))
config = root / "config.json"
factory = root / "bin/factory"
worker = root / "bin/factory-worker"
identity = json.loads((root / "doctor.json").read_text())["identity"]
environment = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
environment.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")


def run(*args):
    return subprocess.check_output(args, timeout=35, env=environment)

def cli(binary, *args):
    return json.loads(run(binary, *args))

def dispatch(command, *args):
    return cli(worker, command, "--config", config, *args)

def file_json(name, value):
    path = case / name
    path.write_text(json.dumps(value))
    path.chmod(0o600)
    return path

def utc(value):
    return value.isoformat().replace("+00:00", "Z")

cli(factory, "fixture", "--dir", case / "pair", "--object-format", fmt, "--project-mode", mode)
attempts = case / "attempts"
attempts.mkdir(mode=0o700)
targets = {}
now = datetime.now(timezone.utc).replace(microsecond=0)
for label, suffix, step, span in (("a", "a", "builder", 35), ("b", "b", "builder", 12),
                                  ("a-repeat", "a", "builder-confirmation", 2)):
    enrolled = case / "pair" / f"enrollment-{suffix}.json"
    enrollment = json.loads(enrolled.read_text())
    ref = {"scope": enrollment["scope"], "run": {"workflow_id": "candidate-worker", "run_id": case.name.lower()},
           "step_id": step, "attempt_id": "attempt-1", "launch_id": "launch-1"}
    ref_file = file_json(f"ref-{label}.json", ref)
    prepared = cli(factory, "candidate", "prepare", "--root", attempts, "--enrollment", enrolled, "--ref", ref_file)
    binding = prepared["binding"]
    request = {"schema_version": 1, "ref": ref, "kind": "candidate-edit-fixture", "runner_id": identity["runner_id"],
               "boot_id": identity["boot_id"], "issued_at": utc(now), "deadline": utc(now + timedelta(seconds=70)),
               "output_limit": 4096, "fixture_seconds": span,
               "candidate": {"enrollment_sha256": binding["enrollment_sha256"], "base_revision": binding["base_revision"],
                             "workspace_sha256": prepared["workspace_sha256"]}}
    request_file = file_json(f"request-{label}.json", request)
    targets[label] = (enrolled, ref_file, prepared, request_file, enrollment)

# Foreign enrollment and absent preparation must be rejected before reservation.
for bad, code in ((targets["a"][0], "conflict"), (None, "invalid")):
    flags = ["--candidate-root", str(attempts), "--candidate-enrollment", str(bad)] if bad else []
    failure = subprocess.run([worker, "start", "--config", config, "--request", targets["b"][3], *flags],
                             capture_output=True, timeout=35, env=environment)
    assert failure.returncode == 1 and json.loads(failure.stderr)["code"] == code, failure.stderr

def start(target):
    enrolled, _, _, request, _ = target
    return dispatch("start", "--request", request, "--candidate-root", attempts, "--candidate-enrollment", enrolled)

with ThreadPoolExecutor(2) as executor:
    a, b = list(executor.map(start, (targets["a"], targets["b"])))
assert a["state"] == b["state"] == "running", (a, b)
assert a["unit_name"] != b["unit_name"] and a["observation"]["invocation_id"] != b["observation"]["invocation_id"], (a, b)

# An independent command process reads the same durable launch and unit.
retried_a = dispatch("start", "--request", targets["a"][3])
assert retried_a["observation"]["invocation_id"] == a["observation"]["invocation_id"]
canceled = dispatch("cancel", "--ref", targets["a"][1])
assert canceled["state"] == "stopped" and not canceled["lease_occupied"], canceled
assert canceled["observation"]["candidate"] == {"workspace_absent": True}, canceled
assert all(canceled["observation"]["stop_proof"].values())
stopped_a = dispatch("start", "--request", targets["a"][3])
assert stopped_a == canceled

# Once A is stopped, a separate step in A can finish while B continues.
# The identical payload digest does not collapse their receipt identities.
repeat = start(targets["a-repeat"])
assert repeat["state"] == "running", repeat

def completed(target, original):
    deadline = time.monotonic() + 24
    while True:
        receipt = dispatch("status", "--ref", target[1])
        if not receipt["lease_occupied"]:
            break
        assert time.monotonic() < deadline, receipt
        time.sleep(.3)
    observation = receipt["observation"]
    assert receipt["state"] == "exited" and observation["exit_code"] == 0, receipt
    assert observation["invocation_id"] == original["observation"]["invocation_id"]
    assert all(observation["stop_proof"].values()) and observation["candidate"]["workspace_absent"]
    result = base64.b64decode(observation["candidate"]["result"], validate=True)
    assert result == RESULT and hashlib.sha256(result).hexdigest() == observation["candidate"]["result_sha256"]
    return receipt, result

finished, emitted = completed(targets["b"], b)
repeat_finished, repeat_emitted = completed(targets["a-repeat"], repeat)
proof = finished["observation"]
assert repeat_emitted == emitted and repeat_finished["unit_name"] != finished["unit_name"]
assert repeat_finished["ref"]["scope"] != finished["ref"]["scope"]
assert repeat_finished["observation"]["candidate"]["result_sha256"] == proof["candidate"]["result_sha256"]
assert dispatch("start", "--request", targets["b"][3]) == finished
for target in targets.values():
    _, _, prepared, _, _ = target
    assert (Path(prepared["worktree"]) / "README.md").read_bytes() == BASE

enrolled, ref_file, prepared, request_file, _ = targets["b"]
worktree = Path(prepared["worktree"])
selected = worktree / "README.md"
assert (worktree / ".git").is_dir() and not selected.is_symlink() and selected.read_bytes() == BASE

def import_args(request, enrollment, storage=attempts):
    return ("import-candidate", "--request", request, "--candidate-root", storage, "--candidate-enrollment", enrollment)

def refuse_import(request, enrollment, storage=attempts, code="conflict"):
    failure = subprocess.run(
        [worker, "import-candidate", "--config", config, *import_args(request, enrollment, storage)[1:]],
        capture_output=True, timeout=35, env=environment,
    )
    assert failure.returncode == 1 and json.loads(failure.stderr)["code"] == code, failure.stderr

refuse_import(request_file, targets["a"][0])
refuse_import(targets["a-repeat"][3], enrolled)
refuse_import(targets["a"][3], targets["a"][0])
other_storage = case / "other-attempts"
other_storage.mkdir(mode=0o700)
other = cli(factory, "candidate", "prepare", "--root", other_storage, "--enrollment", enrolled, "--ref", ref_file)
refuse_import(request_file, enrolled, other_storage)
assert (Path(other["worktree"]) / "README.md").read_bytes() == BASE
changed_request = json.loads(request_file.read_text())
changed_request["fixture_seconds"] += 1
refuse_import(file_json("changed-request.json", changed_request), enrolled)
local_edit = b"Host edit made after worker dispatch.\n"
selected.write_bytes(local_edit)
refuse_import(request_file, enrolled)
assert selected.read_bytes() == local_edit
selected.write_bytes(BASE)

peer = Path(targets["a"][2]["worktree"])
selected.unlink()
selected.symlink_to(peer / "README.md")
refuse_import(request_file, enrolled)
assert selected.is_symlink() and (peer / "README.md").read_bytes() == BASE
selected.unlink()
selected.write_bytes(BASE)
displaced = worktree.with_name("original-checkout")
worktree.rename(displaced)
worktree.symlink_to(peer, target_is_directory=True)
refuse_import(request_file, enrolled, code="unknown")
assert worktree.is_symlink() and (peer / "README.md").read_bytes() == BASE
worktree.unlink()
displaced.rename(worktree)

commit = ["git", "-C", worktree, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture",
          "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit"]
run(*commit, "--allow-empty", "-m", "Advance the host candidate base")
moved = run("git", "-C", worktree, "rev-parse", "HEAD").decode().strip()
refuse_import(request_file, enrolled)
assert selected.read_bytes() == BASE and run("git", "-C", worktree, "rev-parse", "HEAD").decode().strip() == moved
run("git", "-C", worktree, "update-ref", "HEAD", prepared["candidate_revision"], moved)

imported = dispatch(*import_args(request_file, enrolled))
assert imported["result_sha256"] == proof["candidate"]["result_sha256"] and selected.read_bytes() == emitted
assert dispatch(*import_args(request_file, enrolled)) == imported
assert run("git", "-C", worktree, "diff", "--name-only") == b"README.md\n"
run("git", "-C", worktree, "add", "--", "README.md")
run(*commit, "-m", "Record verified fixture edit")
local = cli(factory, "candidate", "inspect", "--root", attempts, "--enrollment", enrolled, "--ref", ref_file)
assert local["candidate_revision"] != prepared["candidate_revision"]
assert local["tree_object_id"] != prepared["tree_object_id"]
assert run("git", "-C", worktree, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD") == b"README.md\n"
assert hashlib.sha256(run("git", "-C", worktree, "show", "HEAD:README.md")).hexdigest() == proof["candidate"]["result_sha256"]
assert (Path(targets["a"][2]["worktree"]) / "README.md").read_bytes() == BASE
assert run("git", "-C", targets["a"][2]["worktree"], "status", "--porcelain") == b""
for _, _, _, _, enrollment in targets.values():
    source = Path(enrollment["repository_path"])
    assert run("git", "-C", source, "symbolic-ref", "--short", "HEAD") == b"main\n"
    assert (source / "README.md").read_bytes() == BASE
    assert run("git", "-C", source, "status", "--porcelain") == b""
    assert run("git", "-C", source, "rev-parse", "HEAD").decode().strip() == enrollment["base_revision"]
file_json("canceled.json", canceled)
file_json("finished.json", finished)
file_json("repeat-finished.json", repeat_finished)
file_json("imported.json", imported)
file_json("candidate.json", local)
print(json.dumps({"project_mode": mode, "object_format": fmt, "canceled": a["unit_name"],
                  "completed": b["unit_name"], "same_result_other_scope": repeat["unit_name"], "result_sha256": proof["candidate"]["result_sha256"],
                  "commit": local["candidate_revision"], "tree": local["tree_object_id"], "retries": "stable"}))
