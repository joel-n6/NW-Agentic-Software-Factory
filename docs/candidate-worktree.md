# Prepare a local candidate checkout

Use the credential-free candidate command to exercise writable Git storage for one authorized launch. It reads an operator-reviewed enrollment and a matching launch reference, checks the full enrolled commit ID, then prepares a detached checkout in a fresh private attempt directory. Both commands work offline and use the existing enrollment contract.

The checkout gets an independent Git repository containing the objects reachable from the exact enrolled base. The command initializes its own metadata and copies Git objects through a bounded local pack. It leaves the source and peer checkouts alone. The fixture accepts SHA-1 and SHA-256 trees containing regular files. It refuses symlink and gitlink entries. The pack and expanded tree each have a 64 MiB ceiling and the Git work is time-bounded.

## Try a disposable repository pair

Build the factory binary and generate the existing two-repository fixture. Use a new owner-only directory outside Git worktrees.

```bash
mkdir -p .factory-local/bin
go build -o .factory-local/bin/factory ./cmd/factory
factory="$PWD/.factory-local/bin/factory"
lab=$(mktemp -d)
mkdir -m 700 "$lab/attempts"
"$factory" fixture --dir "$lab/pair" --object-format sha256 --project-mode shared
python3 - "$lab" <<'PY'
import json
from pathlib import Path
import sys

root = Path(sys.argv[1])
for suffix in ("a", "b"):
    enrollment = json.loads((root / "pair" / f"enrollment-{suffix}.json").read_text())
    ref = {
        "scope": enrollment["scope"],
        "run": {"workflow_id": "local-candidate", "run_id": "synthetic-run"},
        "step_id": "builder", "attempt_id": "attempt-1", "launch_id": "launch-1",
    }
    (root / f"ref-{suffix}.json").write_text(json.dumps(ref))
PY
for suffix in a b; do
  "$factory" candidate prepare --root "$lab/attempts" \
    --enrollment "$lab/pair/enrollment-$suffix.json" --ref "$lab/ref-$suffix.json" \
    > "$lab/prepared-$suffix.json"
done
```

The two attempts reuse the same local run, step, attempt, and launch IDs. Their repository scopes select independent worktrees. Make and commit a benign change in the first candidate as the trusted operator.

```bash
worktree=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["worktree"])' "$lab/prepared-a.json")
printf 'Local candidate change\n' > "$worktree/candidate.txt"
git -C "$worktree" add candidate.txt
git -C "$worktree" -c user.name=Fixture -c user.email=fixture@example.invalid \
  -c core.hooksPath=/dev/null commit -m 'Exercise local candidate storage'
"$factory" candidate inspect --root "$lab/attempts" \
  --enrollment "$lab/pair/enrollment-a.json" --ref "$lab/ref-a.json"
```

Inspect reports the enrollment and launch binding, committed candidate ID, and Git tree ID. It requires matching metadata layout and a commit descended from the original base. It refuses staged or unstaged changes and nonignored untracked files. Ignored files are outside this readback, which identifies only the committed tree.

Repeating preparation with the exact enrollment and launch returns the original path, base commit, and base tree. It preserves local edits and works after enrollment expiry. To read the current committed candidate, use inspect. A different enrollment for the same launch conflicts. An interrupted preparation stays reserved as unconfirmed for operator reconciliation.

This exercise covers local preparation and trusted manual edits. The worker experiment below exercises one reviewed edit, cleanup, and import of the actual fixture result.

## Preserve a candidate for independent review

After committing the candidate, capture its full commit ID and request a local snapshot through the same enrollment and builder launch.

```bash
revision=$(git -C "$worktree" rev-parse --verify 'HEAD^{commit}')
"$factory" candidate snapshot --root "$lab/attempts" \
  --enrollment "$lab/pair/enrollment-a.json" --ref "$lab/ref-a.json" \
  --revision "$revision" > "$lab/snapshot.json"
```

The returned directory contains `candidate.bundle` and `manifest.json`. The manifest identifies the enrollment, launch, base, commit, tree, Git object format, byte count and SHA-256 checksum. The command bounds the bundle at 64 MiB and restores it into an empty Git object database before publishing the two files together. It checks the single advertised HEAD, object integrity, and base ancestry. Repeating the command for a sealed revision reads and verifies that artifact even after the candidate worktree has advanced or been removed.

The bundle includes the history reachable from the selected commit. Keep it in the enrolled access scope. A reviewer can inspect the same code locally without the original checkout or network access. The snapshot command records no test verdict, review decision, draft PR or approval to share the bundle. The delivery workflow tracks those decisions separately. [Delivery milestone](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/40)

## Apply one approved builder proposal

Approve the write scope before collecting a proposal. Use a fresh prepared candidate at the enrolled base, with the permitted file already tracked as nonexecutable text. This example selects `percent.py` in a disposable repository that has that file at its enrolled base. `prepared.json` is the output of `candidate prepare`, and `launch.json` contains the builder launch reference.

```bash
python3 - "$lab/prepared.json" "$lab/proposal-scope.json" <<'PY'
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys

prepared = json.loads(Path(sys.argv[1]).read_text())
binding = prepared['binding']
file = 'percent.py'
base = prepared['candidate_revision']
before = subprocess.check_output(['git', '-C', prepared['worktree'], 'show', f'{base}:{file}'])
scope = dict(schema_version=1, launch=binding['launch'], enrollment_sha256=binding['enrollment_sha256'],
             workspace_sha256=prepared['workspace_sha256'], base_revision=base,
             base_tree_object_id=prepared['tree_object_id'], file=file,
             preimage_sha256=hashlib.sha256(before).hexdigest())
os.umask(0o077)
with Path(sys.argv[2]).open('x') as approval:
    json.dump(scope, approval)
PY
"$factory" candidate apply --root "$lab/attempts" --enrollment "$lab/enrollment.json" \
  --ref "$lab/launch.json" --scope "$lab/proposal-scope.json" --proposal "$lab/result.txt"
```

`result.txt` contains the full replacement as nonempty UTF-8 text, at most 8 KiB. The proposal has no path, mode, or command fields. The local CLI labels those bytes `operator-supplied`. A supervised caller must verify the native worker receipt before giving its bytes to the importer as `supervised-worker`. The write approval is separate from the output digest.

Apply checks the launch, prepared workspace, exact base commit and tree, and the permitted file's preimage in Git and the checkout. It accepts only a regular tracked `100644` file and uses an isolated Git index to create the commit. It verifies the exact parent, changed path, mode, and committed bytes before updating the local checkout. Keep other editors and Git operations out of the candidate during apply. A conflict or uncertain partial checkout needs operator reconciliation.

The receipt records the approved scope and its digest, output digest and source, and exact committed candidate/tree. Repeating the same input returns the same receipt, including after an interrupted reply that left the exact candidate at HEAD. Altered inputs for that launch conflict. Pass the returned `candidate_revision` to `factory candidate snapshot` before independent verification and review. Apply confers neither verification evidence nor publication authority.

## Exercise the fixed edit in a disposable worker

Use the pinned macOS arm64/Lima setup from the [worker runbook](worker-fixture.md). Give the experiment a fresh, private guest and host journal. Updates to the embedded guest recipe change the runner identity. Finish or reconcile occupied launches with their original binary and guest before switching binaries.

```bash
lab=$(mktemp -d)
scripts/worker-lab.sh "$lab/lima"
mkdir -m 700 "$lab/state" "$lab/bin"
go build -o "$lab/bin/" ./cmd/factory ./cmd/factory-worker
python3 - "$lab" <<'PY'
import json
import os
from pathlib import Path
import shutil
import sys

os.umask(0o077)
lab = Path(sys.argv[1]).resolve()
config = dict(schema_version=1, state_root=str(lab / 'state'),
              lima_path=shutil.which('limactl'), lima_home=str(lab / 'lima'), instance='factory-f03')
(lab / 'config.json').write_text(json.dumps(config) + '\n')
PY
env -i HOME="$HOME" PATH="$PATH" "$lab/bin/factory-worker" doctor \
  --config "$lab/config.json" > "$lab/doctor.json"
env -i HOME="$HOME" PATH="$PATH" python3 -I scripts/check-worker-candidate-fixture.py "$lab" shared sha256
env -i HOME="$HOME" PATH="$PATH" python3 -I scripts/check-worker-candidate-fixture.py "$lab" separate sha1
LIMA_HOME="$lab/lima" limactl stop factory-f03
```

The optional `candidate-edit-fixture` launch kind requires the exact prepared enrollment, base, and `workspace_sha256` from `candidate prepare`. The workspace digest binds the canonical local checkout path. A fresh `factory-worker start` takes `--candidate-root` and `--candidate-enrollment` in addition to the reviewed request. The operator starts this closed fixture directly on a dedicated runner. Exact retries use the durable launch record and can omit the preparation flags. A foreign enrollment, dirty candidate, or changed base fails before dispatch.

Only the fixed `README.md` bytes are sent to the guest. The unit runs as the unprivileged worker account with a private network, a read-only system, and no host mounts or Git metadata. The fixed command checks the workspace and journal paths before modifying the one staged file. Guest root verifies the expected result independently after the process exits and records the bounded file bytes and SHA-256 digest. The host validates both before storing them in its private launch journal. Completion or cancellation releases the host lease only after the unit, cgroup, and guest workspace are gone and the launch is fenced. A zero process exit without stored result bytes and digest is unverified.

The operator runs `factory-worker import-candidate` with the same `--config`, `--request`, `--candidate-root`, and `--candidate-enrollment` values. The command reads the original receipt from the private host journal. It only accepts the exact completed result for that enrollment, launch, and base. It checks the prepared HEAD and tree, working-tree state, and `README.md` bytes before atomically replacing the file with the actual guest result. Repeating import before staging returns the same result when the fixture file is the sole unstaged change. Keep other editors and Git operations out of the candidate checkout during the import. Review and commit the resulting change separately.

The drill starts both repositories with colliding local run, step, attempt, and launch IDs. It cancels one, verifies that the other completes, and checks both source repositories and the canceled candidate. A new step in the first repository produces the same bytes as the peer under a distinct scope and receipt. Cross-scope import is refused even when the result digests match. It tests rejection for a foreign enrollment, different workspace, canceled launch, changed request, modified local file, symlink substituted for the file or checkout, and moved HEAD. After restoring the disposable candidate baseline, it imports the guest result and verifies the resulting Git commit and tree. This exercises a narrow part of F05, F08, and F26. General writable execution, cross-scope tools and credentials, arbitrary patch import, and end-to-end admission and publication need separate qualification.

## Verify a committed candidate independently

With the same disposable lab and a fresh journal, run the credential-free verifier check. Build both binaries from the same revision and use the configuration without a native harness profile.

```bash
python3 -I scripts/check-candidate-verifier.py "$lab"
```

The check prepares a failing percentage clamp from an enrolled Git base, commits a one-file correction in a separate prepared checkout, and verifies each under a fresh managed `verifier` step. `factory-worker inspect` measures the launch, reviewed commit and tree, source and check digests, and effective read-only policy. The operator grants those exact facts before `start`. Preflight rejects a foreign enrollment, a changed tree, or a missing or mismatched grant before reserving a launch.

The worker stages the reviewed `percent.py` blob in a separate read-only root. The verifier accepts up to 8 KiB of UTF-8 source at that one Git path. On the pinned Ubuntu 24.04 arm64 guest, systemd gives each execution a distinct dynamic user, private network, no IP sockets, and read-only mounts for Python 3.12 and its runtime libraries. The candidate gets the check inputs and returns observed values through bounded stdout. The trusted host compares those values with the expected answers in the approved check definition. The candidate process has no access to that definition, Git metadata, peer workspaces, the worker journal, a model route, MCP, or provider credentials.

The base and an off-by-one implementation fail. A different implementation passes. All three processes exit normally, and the synthetic repository's own passing check has no authority. Each receipt binds the observed output digest and verdict to the approved check, exact commit, managed decision and stop proof. A setup or uncertain outcome supplies no verification verdict. An exact retry returns the stored result. This check covers one Python function and one reviewed policy effect. The delivery loop and support for other runtimes, check definitions and writable workloads require their own qualification.

The [scoped delivery fixture](delivery-fixture.md) connects this verifier to normal Temporal admission, a supervised proposal, bounded repair and local bundle handoff.

## Verify a standalone Python CLI

Set `python_check` in the separate credential-free verifier's private worker
configuration. Pin the chosen file and cases before collecting a proposal.
For example, a CLI that rounds up minutes can have these two cases.

```json
{
  "python_check": {
    "schema_version": 1,
    "file": "tools/minutes.py",
    "cases": [
      {"args": ["--rounded"], "stdin": "61\n", "expected_stdout": "2\n", "expected_exit": 0},
      {"args": ["--rounded"], "stdin": "invalid\n", "expected_stdout": "", "expected_exit": 2}
    ]
  }
}
```

`factory-worker doctor` reports the check digest and measured runner identity.
Use that digest and the same file in the exact verification request. The
verifier reads the applied proposal and verifies the parent, candidate tree,
one-file change and source hash. Changing the approved file or definition
requires a fresh configuration and launch. Keep the original configuration to
read or reconcile an existing launch.

Each case starts a fresh Python 3.12 process in the existing isolated worker.
The default check runs the candidate file with the reviewed arguments and input.
The wrapper captures up to 256 stdout bytes per case and the process exit
status. Stderr is discarded. The host compares the captured observations with
up to eight cases and supplies the verdict. The receipt contains a digest
of the observed frames and verified stop evidence. A completed mismatch
reports `failed`. With schema version 1, exceeding the stdout limit leaves
the verdict unknown.

For a new enrollment, set `python_check.schema_version` to `2` to treat
excess stdout as a failed check. Exactly 256 bytes still go through the
ordinary output and exit comparison. Reading a 257th byte stops that case
and skips the remaining cases. The trusted wrapper emits the byte count and
`stdout_limit` and discards the candidate output. The host records the
failure only after it verifies the complete frame and confirms the guest
unit and cgroup have stopped. A timeout, missing frame or uncertain stop
still leaves the verdict unknown. Version 2 has its own check digest and
runner identity. Retain version 1 for existing launches.

Reproduce the credential-free check with the same disposable guest and local
binaries as above:

```sh
python3 -I scripts/check-candidate-verifier.py "$lab" --python-cli
python3 -I scripts/check-candidate-verifier.py "$lab" --python-cli-v2
```

### Exercise a module or test with a Python driver

For a tracked module or test that has no CLI, add a `driver` string to the
verifier's `python_check` configuration. The driver is a Python program of
up to 4 KiB supplied by the operator. The worker runs it in the same
isolated child process used for a direct CLI check. Its first argument is
the absolute path of the verified candidate file. The remaining arguments
and stdin come from the selected case. For example, this definition
exercises a function in a module without adding a command to the module.

```json
{
  "python_check": {
    "schema_version": 2,
    "file": "tools/units.py",
    "driver": "import runpy, sys\nmodule = runpy.run_path(sys.argv[1])\nprint(module['whole_hours'](int(sys.stdin.read())))\n",
    "cases": [
      {"args": [], "stdin": "59", "expected_stdout": "0\n", "expected_exit": 0},
      {"args": [], "stdin": "60", "expected_stdout": "1\n", "expected_exit": 0}
    ]
  }
}
```

The check digest binds the driver source, cases and target path. Select
the driver independently of the candidate. Keep expected outcomes in the
case definitions so the host can compare them with the child's observations.
The driver and candidate can see each other while they run. Keep private
data out of both. The child receives one repository file. A command that
reads the rest of the checkout, such as `scripts/check_docs.py`, still
needs a verifier that can stage those files.

To exercise the factory's tracked retry-configuration test, supply the full
commit you reviewed. This example selects the public factory revision used
for the first exercise.

```sh
python3 -I scripts/check-candidate-verifier.py "$lab" --python-repository-test \
  9af7270a4a8e572fc69817ef01ff67458be010b6fcc6947bc4b47829c5f468bd
```

The exercise clones the selected revision and reads the test and its native
configuration from Git. It runs the same unittest method on the original
configuration block and five additional inputs. Four operator-prepared
changes exercise the proposal path. One adds a blank line to preserve the
base behavior, one corrects all three settings, one corrects a single
setting, and one returns success immediately. Compare the per-case
observations and stop receipts. The detached source checkout stays clean.
Factory-authored delivery and protected release are separate [F27
milestones](repository-isolation.md#1-the-factory-develops-the-factory).

To prepare that bounded task for a reviewed live attempt, export the inputs
from the exact factory revision selected for enrollment:

```sh
umask 077
task_dir=$(python3 -I scripts/check-candidate-verifier.py "$lab" \
  --prepare-python-repository-task "$reviewed_revision")
"$factory" delivery prepare-task --enrollment "$factory_enrollment" \
  --instructions "$task_dir/instructions.txt" --check "$task_dir/check.json" \
  > "$task_dir/task.json"
```

Compare the enrolled base and test identity with `inputs.json` before
approving a launch. The enrollment must point to a disposable checkout of the
selected revision. The public task binds the file preimage and the exact
independent check digest. Keep the driver and test cases with the verifier.
The preparation exports the instructions and checks without applying a patch
or sending a provider request. Follow the [self-development qualification
gates](repository-isolation.md#1-the-factory-develops-the-factory) before
starting a live run.

On factory revision `1a805fb92ef6ef10cab832eec8da4a99bdca598a8299d8a374d6b0917ccc87f8`,
the isolated verifier rejected the base behavior, the partial correction and
the always-pass variant. It accepted the complete operator-prepared
correction. The separately prepared task matched the rehearsal's check digest
`94826c485f98db8bf5b99e6ec605d0be8f5bcd5e40bf94dd6149ed0d3d3427f2`.
The live builder, protected review and release checks remain open.
