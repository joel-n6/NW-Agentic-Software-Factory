# Isolated worker fixture

The worker runs deterministic processes and two optional offline harness fixtures inside a dedicated Lima guest. The operator CLI records launch intent before dispatch, reports bounded evidence, and preserves uncertainty across retries. Temporal can [supervise a deterministic launch](#run-through-native-admission) across controller restarts. F22 tracks gateway-mediated live access and F30 tracks direct access. [Live route decision](adr/0011-gateway-first-live-qualification.md)

The supported experiment uses one macOS arm64 host, Lima 2.2.1 with VZ, and the pinned Ubuntu 24.04 arm64 image in [the guest profile](../deploy/local/worker-lima.yaml). The observed host was macOS 27.2.1; the guest reported Linux 6.8.0-142-generic, systemd 255, and Git 2.43.0. Other host and guest combinations have not been qualified. The setup script does not modify personal Lima state or install tools globally.

## Prepare and inspect

Install the pinned Lima release through its official distribution first. Choose a new absolute directory outside every Git worktree for its state. The script refuses an existing state directory; it does not reset one.

```bash
scripts/worker-lab.sh /private/tmp/factory-worker-lima
mkdir -m 700 /private/tmp/factory-worker-state
mkdir -p .factory-local/bin .factory-local/worker
go build -o .factory-local/bin/factory-worker ./cmd/factory-worker
python3 - <<'PY'
import json
import os
from pathlib import Path
import shutil

os.umask(0o077)
config = {
    'schema_version': 1,
    'state_root': '/private/tmp/factory-worker-state',
    'lima_path': shutil.which('limactl'),
    'lima_home': '/private/tmp/factory-worker-lima',
    'instance': 'factory-f03'
}
Path('.factory-local/worker/config.json').write_text(json.dumps(config, indent=2) + '\n')
PY
.factory-local/bin/factory-worker doctor \
  --config .factory-local/worker/config.json \
  > .factory-local/worker/doctor.json
```

Doctor checks the host, exact Lima version, effective guest profile, boot identity, prepared account, mounts, and required guest tools. It records the installed Lima executable's digest and the embedded control recipe's digest in the runner identity. First contact trusts the operator's installation; that observed digest is not a vendor signature check. Subsequent launch operations must match the sealed identity before executing Lima. Doctor distinguishes invalid configuration, incompatible tuples, and missing setup. A successful result reports `fixture_ready: true`. Its `api_auth` field only reports whether the operator process has an OpenAI key; `present_unverified` does not verify the credential. `live_route: unqualified` remains explicit. The offline fixture never passes provider credentials into the guest.

The profile disables host mounts, SSH agent and personal-key forwarding, automatic port forwarding, and containerd. Each launch uses a separate source/Git directory, home, and private temporary directory. PID 1 runs the fixed process as the unprivileged `factoryworker` account in a private network namespace. The process has loopback only. The guest's administrative network still uses Lima's default NAT; this fixture does not establish the network or credential boundary for a live or untrusted coding agent.

## Launch, observe, and cancel

Generate a synthetic launch request from the observed runner identity. Keep the same file for retries; changing an identity is not recovery.

```bash
python3 - <<'PY'
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import uuid

os.umask(0o077)
directory = Path('.factory-local/worker')
identity = json.loads((directory / 'doctor.json').read_text())['identity']
now = datetime.now(timezone.utc).replace(microsecond=0)
ref = {
    'scope': {'project_id': 'fixture', 'repository_id': 'repo-a', 'source_id': 'native'},
    'run': {'workflow_id': 'worker-fixture', 'run_id': uuid.uuid4().hex},
    'step_id': 'smoke', 'attempt_id': 'attempt-1', 'launch_id': 'launch-1'
}
request = {
    'schema_version': 1, 'ref': ref, 'kind': 'deterministic-fixture',
    'runner_id': identity['runner_id'], 'boot_id': identity['boot_id'],
    'issued_at': now.isoformat().replace('+00:00', 'Z'),
    'deadline': (now + timedelta(seconds=45)).isoformat().replace('+00:00', 'Z'),
    'output_limit': 4096, 'fixture_seconds': 10
}
for name, value in [('request.json', request), ('ref.json', ref)]:
    (directory / name).write_text(json.dumps(value, indent=2) + '\n')
PY
.factory-local/bin/factory-worker start \
  --config .factory-local/worker/config.json --request .factory-local/worker/request.json
.factory-local/bin/factory-worker status \
  --config .factory-local/worker/config.json --ref .factory-local/worker/ref.json
.factory-local/bin/factory-worker cancel \
  --config .factory-local/worker/config.json --ref .factory-local/worker/ref.json
```

The receipt binds the project/repository/source, workflow run, step, attempt, launch, request digest, runner, boot, systemd unit and observed invocation. The run IDs in this standalone diagnostic are synthetic; this CLI is not yet a Temporal dispatch adapter. A heartbeat reports observed process liveness, not task progress. Output summaries contain byte counts, truncation state and hashes; they do not include console content or credentials. A zero exit code describes the fixed process, not a completed software task.

The request's output limit bounds combined retained stdout/stderr metadata. Guest disk capture uses a kernel limit on each stream and therefore occupies at most twice that limit; the receipt marks truncated output. That kernel limit also constrains files written by this fixed fixture. It is not a general coding-workspace quota. After unit setup, the fixed payload checks the guest's absolute wall clock and starts a timeout for the remaining time. Systemd also bounds setup and runtime. An expired payload exits before fixture work; termination has a bounded grace period and remains separate from the host's observation deadline. Neither a timeout nor a successful cancellation request proves that a process stopped.

## Optional keyless Codex smoke

After creating the dedicated guest, run `scripts/install-lab-codex.sh /private/tmp/factory-worker-lima` to stage the pinned Linux arm64 Codex 0.173.0 release. The guest also needs its Ubuntu Python 3. Doctor checks the executable digest and refuses a system Codex directory containing configuration. This fixed smoke uses an isolated synthetic workspace and no shell or MCP tools.

Use the following command after the base doctor example. It derives a separate operator configuration from the supported profile digest. Then run the launch-generation example against `native-doctor.json`, use `kind: codex-smoke-offline`, add `profile_sha256` from its identity, and give the run a new reference. The same start, status, and cancel commands take `native-config.json`. To exercise cancellation, set `fixture_seconds` to 20 and cancel before the synthetic responder replies.

```bash
python3 - <<'PY'
import json
import os
from pathlib import Path

os.umask(0o077)
directory = Path('.factory-local/worker')
config = json.loads((directory / 'config.json').read_text())
doctor = json.loads((directory / 'doctor.json').read_text())
config['native_profile_sha256'] = doctor['native_available_profile_sha256']
(directory / 'native-config.json').write_text(json.dumps(config, indent=2) + '\n')
PY
.factory-local/bin/factory-worker doctor \
  --config .factory-local/worker/native-config.json \
  > .factory-local/worker/native-doctor.json
```

Codex and the fixed local Responses responder share an isolated loopback-only network. The runner starts them as separate systemd units, records both invocation IDs, and checks both units and cgroups before releasing the lease. The responder accepts a fixed synthetic prompt and uses a synthetic token. A verified result includes the SHA-256 of `FACTORY_SMOKE_OK` and synthetic input/output counts of 12 and 4. An exit without `native.result` provides process evidence only. The responder has no provider client, so its counts are unrelated to provider usage or spend.

The native fixture uses a separate 1 MiB per-file guest limit for Codex state, including SQLite files and raw temporary console staging. The request still caps combined retained console summaries at up to 64 KiB. Only hashes and sizes from retained prefixes reach the host receipt. This fixture supplies no aggregate disk quota.

## Optional offline Claude Code smoke

Use the prepared Lima guest and a separate worker configuration. Obtain the stock Claude Code 2.1.332 Linux arm64 executable. The install script verifies the copied file before making it executable inside the guest. The factory relies on the operator to supply the binary. [Claude Code release manifest](https://downloads.claude.ai/claude-code-releases/2.1.332/manifest.json)

```bash
scripts/install-lab-claude.sh /private/tmp/factory-worker-lima "$claude_linux_arm64"
```

Set `claude_fixture` to `true` in a copy of the base worker config. Set `native_profile_sha256` to `claude_available_profile_sha256` from the base doctor output. Run `doctor` with that copy and use its runner, boot and profile identity for the launch. The [launch example](#launch-observe-and-cancel) works with a new synthetic scope and run reference, `kind: claude-smoke-offline`, the selected `profile_sha256`, and an `output_limit` of at least 1024 bytes. Use `fixture_seconds: 0` for completion, or delay the synthetic response to exercise cancellation. Use the same Claude configuration for `start`, `status`, `cancel` and retries. Keep the original request and reference files.

The supervisor runs Claude Code and the synthetic responder inside one systemd unit and one private loopback network. The pinned executable issues one streaming Messages request for `claude-sonnet-4-6` with a 256-token cap. The responder checks the fixed prompt and role marker, and the receipt records zero tools, MCP servers and skills and three built-in plugin entries. A verified success records the SHA-256 of the fixed reply and binds the typed result to captured stdout. The usual unit-absence, cgroup-absence and start-fence proofs govern lease release. A reported count of 11 input and 4 output tokens comes from the synthetic stream. A null usage object records unknown counts.

Run the ordinary CLI conformance drill against a running disposable guest with the binary already staged. Give it a new absolute evidence directory. It starts two projects with colliding local identifiers, waits until the first project's native CLI has sent its request, and cancels it. In the second project it temporarily withholds the output of a successfully exited process, then restores the same file for reconciliation.

```bash
evidence_root=$(mktemp -d)
python3 -I scripts/check-claude-worker.py \
  "$PWD/.factory-local/bin/factory-worker" \
  /private/tmp/factory-worker-lima "$evidence_root/claude"
```

The smoke summary separates the wrong runner’s initial `unknown` state (`wrong_runner`) from the original runner’s confirmed `running` state (`recovery`). Compare `wrong-runner-receipt.json`, `recovered-receipt.json` and `cancel-receipt.json` in the private evidence directory. The second project reports `missing_evidence` before its final `completed` state.

The local Lima 2.2.1 run confirmed distinct units and exact retry without redispatch. The wrong runner left the first lease occupied and the matching runner recovered the original invocation. Cancellation fenced that unit. The peer remained unknown while its output was missing. Restoring the captured bytes recovered its original invocation and verified synthetic result. Both cgroups were absent and a fresh worker process reread both terminal receipts. A separate Codex check handed an in-flight run between the preceding signed worker and the updated worker in each direction. Each retained both systemd invocation IDs, the final result and stop proof. The [prepared Claude reviewer](native-profiles.md#prepare-an-offline-claude-reviewer) exercises two reviewed skills through a separate recipe. Beta still requires the live Claude provider route and full delivery and recovery suite. [F12 qualification](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/7)

## Supervise a prepared profile

The same worker can run a staged F21 profile from one of two pinned synthetic subject revisions. Use the native worker configuration above, then prepare the fixture and generate a fresh launch request.

```bash
go build -o .factory-local/bin/factory ./cmd/factory
test_root=$(mktemp -d)
fixture="$test_root/fixture"
bundle=$(python3 -I scripts/check-native-profile-fixture.py "$fixture" "$PWD/.factory-local/bin/factory")
python3 -I scripts/check-native-profile-fixture.py --worker-request \
  "$bundle" .factory-local/worker/native-doctor.json "$test_root" 0
.factory-local/bin/factory-worker start \
  --config .factory-local/worker/native-config.json --request "$test_root/launch.json" \
  --profile-config "$fixture/config.json" --context-request "$fixture/request.json" \
  --profile-root "$fixture/out" --subject-bundle "$fixture/project.bundle"
```

The worker recompiles the reviewed pins and verifies the staged profile before taking a step lease. The original revision's exact Git bundle has SHA-256 `dd27d6ecab3d145dd84c4bc4e27d6f6a851efd19a07ae9ee94d27437f7148e8a`. The same single-ref bundle was independently generated with Apple Git 2.54.0 and Git 2.56.0. A different pack is refused for that revision even if it names the same commit. The [profile rollout check](native-profiles.md#check-rollout-and-rollback-locally) demonstrates the second approved subject and a return to revision 1.

The guest verifies the mounted profile files and the checkout revision before starting Codex. It reads a known checkout file and the `HEAD` of the separate Git metadata directory. A benign empty-file creation check must be refused for both of those directories under the worker mount and their original guest paths. The only transport override is the Responses base URL for the paired loopback responder in the private network. The receipt records the bound manifest, config digest, revision, and `files_verified` from those checks. Initial status can be uncertain while the unit verifies inputs.

Repeat status until the main unit and the responder have both stopped, or use `cancel` while a delayed fixture is running. Exact duplicate starts use the existing journal and can omit the preparation flags. The fixture accepts only the fixed synthetic role, skills, checkout, and read-only layout. Live inference and isolation for ordinary candidate code remain separate.

### Check the prepared unit's storage mask

The prepared unit receives its pinned checkout, separate Git metadata, and approved context through its own mounts. It masks the administrative journal directory. Before starting Codex, the unit matches the exact mask in its own kernel mount table, checks the masked directory's permissions, confirms the subject and context reads and tests write denial on the checkout and Git mounts. The launch's original backing files must reject ordinary read and write opens. A passing prepared receipt carries `files_verified: true` and the expected synthetic artifact.

An independent control used a readable synthetic file outside the journal. The baseline unit read it as the unprivileged worker. The second unit kept the same base isolation settings, added a mask, and received permission denied. The journal's permissions were unchanged. A separate context query returned the subject's cited source and denied the enrolled sibling's source without a citation or content. This evidence covers ordinary access through the prepared fixture's mounts and the context read-grant boundary. The [paired isolation fixture](repository-isolation.md#prepared-workers-and-delivery-effects) exercises concurrent homes, caches, tool settings and scoped review evidence.

## Retry and stop guarantees

### Run through native admission

The Temporal fixture can supervise an enrolled deterministic runner. Prepare the same worker configuration used for `factory-worker doctor`, with no native profile selected. Use a fresh fixture enrollment and bind it to the measured worker before calling `factory enroll`.

```bash
.factory-local/bin/factory-worker doctor --config "$worker_config" --enrollment "$fixture_enrollment" |
  python3 -c 'import json, sys; print(json.dumps(json.load(sys.stdin)["worker_enrollment"]))' > "$enrollment"
```

Each managed enrollment gets a queue bound to its evidence root, full repository scope, and worker target. Two repositories can share an evidence root without sharing worker Activities. Legacy enrollments keep their existing queue. For a capacity-managed journal, set the enrolled `capacity_sha256` in the worker configuration before binding. The daemon refuses to drop the pool pin.

Run `factoryd --enrollment "$enrollment" --worker-config "$worker_config"`. The daemon verifies the configured guest and private journal against the enrollment before polling. Set `"execute_worker": true` in the reviewed fixture manifest. Submit and inspect it with the same `factory enroll`, `submit`, `status` and `evidence` commands from [the fixture runbook](fixture.md). The manifest can select this enrolled route and the bounded fixture duration. Worker identity and paths come from the operator enrollment and daemon configuration.

Use `factory cancel --enrollment "$enrollment" --receipt "$receipt" --manifest "$manifest"` to record a stop request. `factory status` reads the same pinned run without dispatching work. If ordinary observation ends without proof, the workflow parks in `UNKNOWN`. After restoring the original poller, runner and journal, `factory reconcile` with the same three flags asks it to check that launch again. It schedules no replacement. A stale boot or replaced journal leaves the original work unresolved. Retain the journal and Temporal histories for reconciliation.

Success requires a zero exit, proof of unit and cgroup absence, a start fence, and persisted evidence. Cancellation can precede stop proof. A late successful exit after accepted cancellation does not produce a success artifact. An unresolved fixture keeps its recorded launch rather than substituting a new one. The separate [guest cleanup check](#validation-and-remaining-qualification) verifies the session-detached child. The standalone installation recovery profile has its own [release issue](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/43).

A local check used Temporal 1.32.2 and the pinned Lima fixture. Two managed repositories reused the same task and submission IDs on one evidence root while a legacy poller served that root's original queue. Swapped queues and a missing capacity pin were rejected. Both managed runs retained their original process invocation across poller restarts. One recorded success evidence and the other recorded a canceled stop. A run recorded by the preceding public version also completed with its original history and receipt after the poller upgrade.

### Journal guarantees

The host creates and syncs a private reservation and immutable intent before calling the runner. It serializes competing operations with a file lock. A repeated request observes the same launch; a changed digest or attempt conflicts. A contender that reaches a reservation before its intent is written receives a missing-lineage error and cannot dispatch. Separate workflow steps have separate reservations. This increment admits one immutable launch per scoped workflow step; a future reviewed continuation policy must authorize later attempts.

The guest also persists its launch intent before asking PID 1 to start the unit. Lost replies, missing journal files, changed boot or executable identity, and conflicting observations retain an occupied lease. The guest records a durable start fence and observes both unit and cgroup absence before the host releases it. A late completion cannot undo a cancellation request. Stop and status can be retried with the same exact reference.

These guarantees apply within one configured, intact host journal and its matching guest journal. The host journal and Lima state must be disjoint directories. Do not change the state-root configuration, delete, recreate, or edit state to clear an unknown launch. Keep affected work quarantined until its process and effects have been reconciled. Installation restore gaps and operator recovery procedures belong to F11. Stop the dedicated guest through its own Lima state only after inspecting its outstanding launches; stopping a VM is not permission to erase its journal.

Drain outstanding launches with the tool and configuration that started them before changing the runner recipe or enabling the native profile. The recipe digest is part of the runner identity. A new identity refuses old launches, and old deterministic request digests remain valid with their original sealed identity.

## Optional local capacity pool

Enroll the private worker journal before using host and project capacity limits. All worker processes in the same host pool use that same `state_root` and a version of `factory-worker` that supports enrollment. Drain older worker binaries before sharing their journal with an enrolled pool. Separate journal roots each have their own limits.

```json
{
  "schema_version": 1,
  "host": 2,
  "projects": [
    {"project_id": "project-a", "limit": 1},
    {"project_id": "project-b", "limit": 2}
  ]
}
```

Save the operator-reviewed limits as `.factory-local/worker/capacity.json`, then enroll them:

```bash
.factory-local/bin/factory-worker enroll-capacity \
  --config .factory-local/worker/config.json \
  --limits .factory-local/worker/capacity.json
```

Enrollment stores the limits in the private journal and returns `capacity_sha256`. Copy that digest into `capacity_sha256` in every trusted worker configuration for a managed pool. A fresh launch then requires the matching enrollment. A missing enrollment returns `unknown`, and a different enrollment returns `conflict`. Older configurations without the pin still use persisted limits when present. Use the pin on every managed process to detect a restored root whose enrollment is missing.

Repeating the same enrollment succeeds and changing the limits returns `conflict`. A fresh launch requires an enrolled project and an available host and project slot. A refusal leaves the launch identity unreserved, so the same unexpired request can be attempted after capacity frees up. Existing exact requests can recover their original evidence even when enrollment is missing, the pool is full, or the request deadline has elapsed. After full-root loss, reconcile every outstanding launch and restore its complete journal before resuming capacity-managed work. Recreating the enrollment digest alone supplies no evidence about those launches.

A confirmed full pool returns `capacity`. If unconfirmed launches account for the denial, the runner returns `unknown`. Pending, running, unknown, and cancellation-pending launches all occupy capacity. A verified terminal receipt frees its slot after durable publication. Incomplete enrollment blocks fresh admission while status and cancellation remain available. A journal entry with damaged evidence keeps its slot. When scope cannot be verified, count it conservatively against the host and the requested project. Reconcile the original launch before changing journal state.

This pool enforces local launch concurrency. The [managed launch](managed-launch.md) enforces the selected capability grant. The [gateway profile](model-gateway-fixture.md) applies a separate per-request spending limit.

## Validation and remaining qualification

Run the optional child-cleanup check against the running disposable Lima guest. Use the same absolute state and executable paths used for `factory-worker doctor`.

```bash
FACTORY_TEST_LIMA_HOME="$lima_state" FACTORY_TEST_LIMA_PATH="$lima_path" \
  go test -tags integration -count=1 -v ./test/integration -run '^TestLimaFixtureChildCleanup$'
```

The test runs repositories within one project and across projects with colliding local run and launch identifiers. A second request in a saturated project is refused before creating a journal entry, while the other project can use the free host slot. Both layouts exercise the full host limit. The fixed workload uses the guest's `setsid` to start a bounded sleep child in its own process group and session. The test verifies the child and its parent remain in the selected systemd cgroup. It records the child identity and checks that its session differs from the service's main process. A test shim intercepts observation and stop calls for one exact launch and returns transport errors. Fresh CLI processes confirm that the unconfirmed launch keeps its capacity slot and that an exact retry reattaches to the original invocation. After control returns, the test verifies the selected unit, cgroup, and original child are gone. The peer retains its invocation and child while the waiting request starts. The check covers a session-detached descendant within the managed cgroup. General workspace recovery and persistent restore require separate evidence.

The host race tests cover intent-before-dispatch, same-request races, changed identity, lost replies, a restarted service, missing receipt, deadline handling, stale observations, cancellation, and proof requirements. Adapter tests cover bounded output and control responses. `make check-go` runs these deterministic tests on ordinary hosted CI without a VM or credentials.

With the same disposable Lima settings and the pinned Temporal CLI available, run the real Activity timeout drill:

```bash
FACTORY_TEST_LIMA_HOME="$lima_state" FACTORY_TEST_LIMA_PATH="$lima_path" \
  go test -tags integration -count=1 -v ./test/integration -run '^TestTemporalLostWorkerCompletion$'
```

The check admits a native fixture task through the operator CLI, runs the actual Lima worker, and withholds its first Activity completion after storing the terminal worker receipt. Temporal's real start-to-close timeout retries the same launch. The test records a CLI cancellation before that retry answers and submits the old successful completion to the private server. Temporal refuses the expired Activity task token, accepts the retry's exact original worker receipt, and records cancellation without a success artifact. A separate repository cannot use the sole slot before stop proof and can start afterward. The check uses one SQLite development server. The [F11 PostgreSQL restore drill](implementation-plan.md#phase-4--standalone-alpha-and-factory-adoption) qualifies persistent restore separately.

The guest restart check runs on an idle disposable guest and restarts that entire instance. It starts a task under a one-slot limit, observes a different boot with the same runner identity, then retries the original launch. Its journal retains the original request and unit as unknown. A fresh task for the peer project is refused before it obtains a reservation.

```bash
FACTORY_TEST_LIMA_REBOOT=1 FACTORY_TEST_LIMA_HOME="$lima_state" FACTORY_TEST_LIMA_PATH="$lima_path" \
  go test -tags integration -count=1 -timeout 170s -v ./test/integration -run '^TestLimaGuestReboot$'
```

On December 7, 2026, the local development build passed the owner-socket,
late Activity response, session-detached child cleanup, and guest reboot
checks on disposable Lima 2.2.1 VZ guests. The two-project exercises denied
foreign run control, preserved the peer's invocation during cancellation,
and kept an unconfirmed lease occupied across the reboot. The separate
[synthetic Keychain relay test](credential-broker.md#verify-without-provider-spend)
also passed on a fresh pinned guest.

The disposable guest additionally passed natural completion, a duplicate with the same invocation, cancellation with unit/cgroup/fence proof, deadline termination with exit 124, and output truncation. The exact embedded payload, invoked after its deadline, exited 124 with no output or fixture work. Substituted Lima executables were refused before preflight and during later observations; their side-effect markers were absent and the host retained the lease. An initial namespace setup failure was detected and corrected before the passing runs. Exact local evidence remains outside source control.

The supervised native smoke exercised completion and duplicate retry with the same two invocation IDs, 48-byte retained truncation, a lost observation that held its lease, exact recovery, cancellation, and deadline cleanup without a synthetic result. The published scope is the credential-free trusted fixture. This satisfies the credential-free F03 lifecycle criteria on the pinned tuple. Live provider supervision is tracked separately for the [gateway](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/28) and [direct](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/3) routes.

The [fixed candidate edit](candidate-worktree.md#exercise-the-fixed-edit-in-a-disposable-worker) uses the same lifecycle journal to exercise a single writable file, independent result verification, and workspace cleanup with two concurrent synthetic launches.

For a prepared synthetic launch that requires a release-pinned OPA decision, follow [the managed launch runbook](managed-launch.md).
