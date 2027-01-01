# Run the scoped delivery fixture

The factory can take one public Python task through normal Temporal admission,
execute a native Codex proposal against a local synthetic Responses endpoint,
commit the approved file change, run an isolated verifier, and hand off an
independently restored Git bundle. The fixture covers one delivery path for
[F18](implementation-plan.md). It uses a dedicated disposable guest and local
workflow state. Model replies, usage and prices are synthetic. The fixture
has no upstream provider credentials or GitHub write authority.

## Reproduce failure, repair and handoff

Use the pinned [worker lab](worker-fixture.md),
[Temporal CLI](fixture.md) and [Agentgateway release](model-gateway-fixture.md).
Start the disposable guest. The fixture provisions its own loopback upstream,
test certificate, hard two-unit synthetic pool, owner plans, SQLite store,
and temporary Git targets. Run this on the qualified macOS arm64 and
Ubuntu 24.04 arm64 tuple with the checked-out project dependencies installed.

```bash
umask 077
python3 -I scripts/check-supervised-gateway.py "$lima_home" "$agentgateway" --delivery > "$lab/delivery.json"
```

The native proposal replaces only `percent.py` in an enrolled disposable Git
repository. The first reply is off by one. The credential-free verifier
rejects that exact commit and the fixture refuses approval. The test restarts
the poller, confirms the original candidate is still current, and submits
one exact repair decision. A corrected second proposal produces a distinct
commit with fresh observed verification and custody checks. The original
decision can replay without a third launch. A stale approval is refused.
The fixture pauses on the passing candidate, restarts the poller and resumes
the exact review through the [owner clarification command](operator.md#clarify-an-exact-candidate).
Changed replies and foreign run or question identities are refused. It also
checks that only the owners' private records contain the notes.
The fixture restores the bundle in a fresh Git object database and submits
a decision through the owner-authenticated Unix socket. The report includes one
synthetic upstream request and one retained reservation per attempt, one
changed file, the unchanged source and peer repositories, and the final handoff checksum.

## Reproduce repository isolation

Use the same command with `--paired-delivery shared` and
`--paired-delivery separate` to enroll two disposable repositories in one
Temporal installation. Both use the same local task identifiers and approved
`percent.py` edit. The driver refuses a same-name foreign checkout before
binding an enrollment. It also tries one repository's gateway approval,
verification enrollment and review evidence against the other. Both legitimate
owners can still verify and hand off their own bundles. The gateway responses,
approvals and spend reservations are synthetic.

Use `--installed-paired-delivery shared` or
`--installed-paired-delivery separate` to exercise the same handoffs through
one private installation. The driver calls `factory install` once, invokes
both generated commands, and checks that both active receipts carry the
same installation ID. Each enrollment uses its own installed Temporal
queue. [Installation setup](fixture.md#evaluate-installed-repository-ownership)

## Follow an admitted run

The evaluation driver uses these same commands. The delivery configuration
contains the unmodified ordinary enrollment under `source_enrollment` and
enrolls a private Git candidate root, operator plan directory, both measured
runner and boot identities, and the capacity pin for their shared journal.
It binds the queue independently of task content. A different path, epoch
or base requires a new reviewed source binding, even if the repository IDs
match. These names are operator configuration. The immutable public task,
prepared inputs and allowed effects still apply.

```bash
factoryd --bind-delivery --enrollment "$draft" --delivery-config "$config" > "$enrollment"
factory enroll --enrollment "$enrollment" --receipt "$receipt"
factoryd --enrollment "$enrollment" --delivery-config "$config" \
  --operator-socket "$socket" --operator-receipt "$receipt"
```

In another terminal, use `submit` and `evidence` with that enrollment and
receipt. Use the [local operator socket](operator.md) for exact-run
status, cancellation and reconciliation.
The task manifest selects `"deliver_candidate": true` and zero fixture
delay. The separate reviewed-provider route uses the pinned public clamp task. The submission
message cannot change the approved provider prompt, target, file or check. The
synthetic single-file route below takes its task from reviewed delivery configuration.

For each clamp builder launch, the trusted operator prepares its exact native profile
and grant using [managed inspection](managed-launch.md) and the approved
reviewed-route setup from the model gateway fixture. Keep the plan in the
private plans directory under the SHA-256 of its canonical launch reference,
with `.json` appended. It binds the scheduled build call, published clamp
prompt and file preimage, compiled native inputs, worker request and exact
OPA grant. The [reproducer](../scripts/check-delivery-fixture.py) shows the plan
format and writes it atomically. If cancellation or expiry wins before worker admission, the journal fences
that exact step before reporting the result. Existing or incomplete launch
lineage still requires reconciliation. A later observation cannot dispatch a
replacement.

## Inspect the candidate and decide

At `WAITING_DECISION` with stage `review-input`, the status receipt gives the
reviewer the exact base, candidate, tree, sole changed file, blob digest,
passing observed check digest and bundle checksum and size. The [owner review command](operator.md#review-a-delivery-candidate) returns both versions of the changed file from that bundle and binds them to the selected evidence. To inspect the Git objects yourself, resolve
`review_input.bundle.relative_path` under the configured candidate root.
Restore the bundle into a separate Git object database of the same object
format, check its size and SHA-256, and inspect the source diff from the
reported base to the reported candidate. The independent verifier checks
behavior on fixed inputs in its confined guest process. The review-input
stage checks custody, the scoped diff and the same independently verified
revision. Substantive code findings are the reviewer's responsibility.

A trusted owner decision binds the admitted run, manifest digest, exact
candidate and current evidence digest. Save a private JSON file with a
`decision` object containing `decision_id`, `action`, `run`,
`request_sha256`, `candidate_revision` and `evidence_sha256` from the current
review input. Add the independent review notes in the top-level `findings`
field. Use `approve` only for the matching review-input stage. The CLI hashes
the notes if the decision omits `findings_sha256`.

```bash
factory operator approve --socket "$socket" --manifest "$manifest" \
  --run-id "$run_id" --review "$review"
```

For an enrolled public-file task, inspect a local repair **before** choosing
`request-changes`. Use the pending candidate's evidence digest from
`factory operator list` and the exact child run ID.

```bash
factory delivery repair-preview --enrollment "$enrollment" \
  --delivery-config "$config" --socket "$socket" --manifest "$manifest" \
  --run-id "$run_id" --evidence-sha256 "$evidence_sha256"
```

Compare the public instructions, prior revision and builder message. A
failed verifier and an owner revision after a passing check send different
fixed messages. The builder gets the previous file, **without** your review
notes, private test cases or verifier logs. The preview shows the file digest.
Inspect the actual file only through authorized private inspection. For a
passing candidate use [review-source](operator.md). Keep the preview private.

The preview reads stored evidence and rechecks the decision window.
The operator must confirm the same stage, attempt one and exactly one remaining
build. A verifier rejection also requires a confirmed failed check. If the
operator omits these fields, refresh with the matching daemon before retrying. It
does not submit a decision, reserve spending or install a plan. Compare
`prompt_sha256` with `binding.prompt_sha256` in the
[public-task projection](model-gateway-fixture.md#exercise-an-operator-pinned-public-file-task)
of the new preparation's `request.public_task` before granting dispatch.
A repair uses build two of two, leaving no later draft correction. A funded
single-dispatch task has no paid repair. Clarification stays on the same
candidate. Changed scope needs new admission. A published draft has a
[separate correction process](operator.md#repair-a-published-draft).

After the first verifier rejection or passing review input, `request-changes` can
authorize one repair. Use a new decision ID with that action and the exact
current candidate. A repair that repeats the same file bytes ends without a new commit.
A changed candidate requires fresh verification and review.

```bash
factory operator request-changes --socket "$socket" --manifest "$manifest" \
  --run-id "$run_id" --review "$repair"
```

The owner socket derives the caller's effective UID from the kernel. The
host's private evidence stores that UID and the notes with the submitted
decision. Temporal records acceptance and the findings digest. The fixture’s guest
workers receive no review notes.
An unconfirmed effect keeps its original identity for reconciliation.
Time and a cancellation request alone supply no stop proof. Once the exact
approved handoff is accepted, `FINALIZING` means the workflow is saving
its final evidence. A later cancellation cannot undo the accepted handoff.
If saving cannot be confirmed, the run remains `UNKNOWN` at the handoff
stage. Reconciliation checks the same final evidence.

The fixture uses a simulated owner with synthetic findings. Its automated
checks cover scoped custody, exact decision binding and isolated behavior.
A reviewed live milestone requires substantive independent findings,
an authenticated human decision, and its own qualified provider route.

## Prepare your own public Python task

Start with the ordinary source enrollment `$draft` for an exact Git commit
in a disposable checkout of a public repository. Choose one existing
tracked `.py` file whose behavior can be checked with only that file and the
guest's Python runtime. The source file must be UTF-8, at most 8 KiB, and
end in a newline. The public instructions and exact original file reach the
builder. Keep private test cases, expected output, and reviewer notes in
operator-owned files.

For example, for a tracked `tools/units.py` module, your public instructions
could ask it to round nonnegative minute counts down to whole hours while
preserving the `whole_hours(minutes)` signature. Save the public instructions
at `$instructions` and the private check definition at `$check`.

```json
{
  "schema_version": 2,
  "file": "tools/units.py",
  "driver": "import runpy, sys\nmodule = runpy.run_path(sys.argv[1])\nprint(module['whole_hours'](int(sys.stdin.read())))\n",
  "cases": [
    {"args": [], "stdin": "59", "expected_stdout": "0\n", "expected_exit": 0},
    {"args": [], "stdin": "60", "expected_stdout": "1\n", "expected_exit": 0}
  ]
}
```

Omit `driver` for a file with its own CLI and supply each case's arguments,
stdin, expected stdout and exit status. The driver receives the absolute
candidate path as its first argument and runs alongside the candidate. Keep
secrets and expected results out of the driver. The host uses the private
check definitions to compare observations. [Python check and driver format](candidate-worktree.md#exercise-a-module-or-test-with-a-python-driver)

The command reads the original file from the enrolled Git commit and hashes
the reviewed check. It preserves the public instructions byte for byte,
including a trailing newline. The JSON output contains the path, public
instructions and both digests.

```bash
umask 077
factory delivery prepare-task --enrollment "$draft" --instructions "$instructions" \
  --check "$check" > "$public_task"
```

Use separate owner-only directories for the worker journal, candidate
checkouts and plans. Keep them outside the source checkout, Lima state and
evidence directory. Both worker configurations use the same journal and the
same `capacity_sha256` returned by [capacity enrollment](worker-fixture.md#optional-local-capacity-pool).
Start from the trusted worker configuration for the pinned local lab.

- Set `public_task_gateway` to `true` in the builder configuration. Run
  `factory-worker doctor --config "$native_worker"` before adding a native
  profile pin, then copy `native_available_profile_sha256` to
  `native_profile_sha256`. Prepare the owner-managed synthetic relay for
  this task and run doctor again. Use this final builder receipt for the
  target identity. For the Luna fixture, set `public_task_model` before the
  first doctor check and use the same model in the prepared profile.
  [Synthetic public-file route](model-gateway-fixture.md#exercise-an-operator-pinned-public-file-task)
- Keep the verifier's gateway and native profile fields unset. Install
  the same private check under its `python_check` field and run
  `factory-worker doctor --config "$verifier_worker"`. Its receipt measures
  the verifier recipe and check. The builder and verifier have distinct
  `identity.runner_id` values and share the same `journal_id` and
  `capacity_sha256`.

Save the final doctor receipts at `$native_doctor` and `$verifier_doctor`.
Set `$candidate_root` and `$plans_root` to the existing absolute private
directories. Assemble the private config and validate it with the daemon's
normal enrollment-binding command.

```bash
jq -n --slurpfile source "$draft" --slurpfile task "$public_task" \
  --slurpfile builder "$native_worker" --slurpfile verifier "$verifier_worker" \
  --slurpfile builder_doctor "$native_doctor" --slurpfile verifier_doctor "$verifier_doctor" \
  --arg candidates "$candidate_root" --arg plans "$plans_root" '
    def target(d): {
      runner_id: d.identity.runner_id, boot_id: d.identity.boot_id,
      journal_id: d.journal_id, capacity_sha256: d.capacity_sha256
    };
    {
      schema_version: 1, source_enrollment: $source[0], public_task: $task[0],
      candidate_root: $candidates, plans_root: $plans,
      native_worker: $builder[0], verifier_worker: $verifier[0],
      native_target: target($builder_doctor[0]), verifier_target: target($verifier_doctor[0])
    }
  ' > "$config"
factoryd --bind-delivery --enrollment "$draft" --delivery-config "$config" > "$enrollment"
```

Keep the config private because it embeds the verifier's cases. The bound
enrollment pins the config and the task. Continue with normal enrollment,
admission and owner review using that same config. The custom-task route
uses the local synthetic gateway and separate launch approval.
[Admit and follow the task](#follow-an-admitted-run)

## Deliver an enrolled public Python file through the synthetic route

The opt-in single-file mode uses the regular installed delivery queue, owner
socket, scoped Git proposal and bundle handoff. The operator's private
delivery configuration selects a `public_task` with a schema version,
literal tracked file path, exact preimage SHA-256, public instructions and
the digest of the independent check. The trusted verifier configuration
contains the Python CLI cases. The builder receives the approved public
instructions and pinned file bytes. The launch binds the check digest. Keep expected
outputs, credentials and private source material out of builder context.

Run the credential-free calibration on the pinned disposable worker and
stock gateway from this runbook.

```sh
python3 -I scripts/check-supervised-gateway.py "$lima_home" "$agentgateway" --public-task-delivery
```

To exercise the repair preview after a passing verification instead, use
`--public-task-owner-delivery`. The simulated owner asks for a revision,
checks a fresh commit and verification, and tests refusal of a third build.
Use `--public-task-review-source` for the failed-verifier path with a moved
checkout and a missing receipt. Both exercises compare the preview to the
second builder prompt and check that previewing preserves reservations,
scheduled activities and worker receipts. All responses are synthetic.

The target repository defaults to Git SHA-1, matching the GitHub publication
targets. To opt into a SHA-256 compatibility trial, add `--object-format sha256`
after `--public-task-delivery`. The fixture derives the format for independent
bundle restore from the enrolled checkout, verifies the restore uses that
format, and records it as `delivery.git_object_format` in the receipt.
The format option also works with `--verified-distribution`. The independent
restore tests use the v3 Git bundle format emitted by delivery.

A December 7, 2026 local rehearsal used the reproducible, unsigned macOS
arm64 archive from protected revision
`5c0e68adadf728beb3c4ca311dad4a8aef415e94e3f204037a1ed7a4a63b0a4d`
with archive SHA-256
`00925d11b1794f1fd2deefa7b33f49bcee70da81bcbe4e9fe04c5ac9e68bc095`.
The installed programs completed the synthetic repair and owner handoff,
independently restored the SHA-1 bundle, and cold-restored the admitted run.
The enrolled source and its peer remained unchanged. This exercised local
delivery in the object format used by the two GitHub publication fixtures.
GitHub publication and hosted signing remain separate checks.

To exercise a hosted candidate, choose an archive whose signed source includes
`--verified-distribution` and obtain its SHA-256 through the [signature verification procedure](release-candidate-attestations.md).
The [initial signed candidate at `9af7270`](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/9af7270a4a8e572fc69817ef01ff67458be010b6fcc6947bc4b47829c5f468bd)
predates this option. Open a fresh, full checkout detached at the signed
revision. Run from the checkout root and keep the archive and receipts
outside it. The fixture rejects modified, untracked, ignored, and hidden
index inputs. Use another fresh checkout if tools have already left ignored
caches in yours.

While still in the verified download directory, record the absolute archive
path and extract its digest from the verified SPDX attestation before
switching to the source checkout. Proceed once the digest command succeeds.

```sh
archive_name=nw-agentic-software-factory-darwin-arm64.tar.gz
archive="$(pwd -P)/$archive_name"
archive_sha256=$(jq -er --arg name "$archive_name" '
  [.[].verificationResult.statement.subject[] | select(.name == $name) | .digest.sha256]
  | unique
  | if length == 1 and (.[0] | type == "string" and test("^[0-9a-f]{64}$"))
    then .[0]
    else error("expected one verified SHA-256 for the archive")
    end
' verified-sbom.json)
```

The fixture checks the archive, embedded revision, and all five packaged
program digests before launch. The CLI, daemon, worker, and spend authorizer
participate in the delivery. The fixture uses the installed launchers and
checks the selected executables. Its receipt includes the archive and packaged
program digests, `installed_program_sha256` for the CLI and daemon, and
`release_generation` when the installation selects a generation. The Beads
adapter receives a checksum check only because this run uses native intake.

```sh
python3 -I scripts/check-supervised-gateway.py "$lima_home" "$agentgateway" \
  --public-task-delivery --verified-distribution "$archive" "$archive_sha256"
```

The calibration enrolls a small `minutes.py` command. The native worker
receives its candidate text from a synthetic loopback Responses upstream.
The first candidate fails an isolated stdin/stdout check. Use the owner
socket's exact repair and clarification path to advance the second attempt.
The final review binds the checked candidate and independently reopened Git
bundle. The run compares cold readback to the exact admitted handoff after
stopping the poller. To rehearse a slower owner review, replace
`--public-task-delivery` with `--public-task-plan-wait`. The slow check
waits 95 seconds on the first attempt, proves the worker and spend state are
still empty, and then installs the approved plan through the normal owner
command.

To exercise the [version 2 Python check](candidate-worktree.md#verify-a-standalone-python-cli)
through the installed factory, run:

```sh
python3 -I scripts/check-supervised-gateway.py "$lima_home" "$agentgateway" --public-task-output-limit-delivery
```

The first candidate writes 257 bytes. The owner sees the candidate revision,
the 256-byte limit it exceeded, and the actions `request-changes` and `cancel`.
Approval is refused. After restart the fixture requests one repair, checks
the new revision and independently opens the approved Git bundle.

To exercise the reviewer's source inspection, run the same command with
`--public-task-review-source`. The fixture compares both returned file
versions with an independently restored Git bundle before the simulated
owner approves the repair. It prepares private unsigned decision drafts for
the first repair request and final approval, checks their exact fields and
replays the original repair submission. It also checks the readback after a daemon
restart and after restoring a deliberately withheld bundle.

To exercise saved Provider Settings with the installed sandboxed builder, run:

```sh
python3 -I scripts/check-supervised-gateway.py "$lima_home" "$agentgateway" \
  --public-task-delivery --provider-settings
```

This uses two separate repository selections and a synthetic upstream. It
checks that the disabled selection stops preparation before a plan exists.
After enabling it through the revision-checked Settings CLI, the prepared
request must carry the saved connection, route, and revision through the
reviewed launch and repair. The receipt records the settings revision.

A [delegated draft correction](adr/0036-delegated-draft-repair.md)
requires the exact settings revision in the service decision. The plan and
the current settings must still match it when the worker reserves the second
build. Saving the original settings again creates a new revision. It cannot
reactivate an earlier decision. The worker can still reconcile an existing
launch. Supervised builds retain the repository selection check.

For an already admitted public-file task, use the owner's socket to prepare the
current builder attempt. Supply the reviewed delivery configuration, the
existing manifest and exact child run ID. The profile template, context
selection and subject bundle select the independently approved synthetic
runtime checkout. The enrolled task's real file is read from its exact base
commit and projected as public text. The synthetic runtime checkout contains
neither the task's repository nor the private verifier cases.

```bash
attempt=(
  "$factory" delivery prepare-attempt --enrollment "$enrollment"
  --delivery-config "$config" --manifest "$manifest" --socket "$socket"
  --run-id "$run_id" --profile-template "$template"
  --context-request "$context_request" --profile-root "$private_profile_root"
  --subject-bundle "$subject_bundle"
)
"${attempt[@]}" > "$prepared"
```

Keep the output private. It contains the exact worker request and measured
policy facts for operator review. Use its `request.public_task` with
`factory-spend-authz public-task-projection` when preparing the separately
authorized synthetic route. After reviewing the facts, write a private grant
with the exact binding, effect, validity interval and output limit. Have the
reviewed route and callback ready before installing the plan. Prepare the
stable inputs before submission. New public-file builds report
`WAITING_PLAN` until the controller sees the exact approved plan. This
wait holds no builder lease or spend reservation and uses the original
three-minute stage deadline. The read-only check runs about every five
seconds, so allow time for the workflow to see the plan before the
deadline. Cancellation or expiry during this wait ends the stage before
it schedules a builder start. After the start is scheduled, an uncertain
result is reconciled or stopped against the same launch. The workflow
does not schedule a replacement. Existing histories keep their original
execution path.

```bash
"${attempt[@]}" --grant "$reviewed_grant"
```

The command verifies the grant and installs a private plan for the current
builder attempt. The workflow records its digest when it observes the plan
and checks the same digest at start.
Model dispatch remains subject to the separate one-use gateway callback
approval. A repair plan also binds the retained prior candidate and its exact
evidence. The command derives those bytes from the first attempt, keeping review
notes and verifier expectations out of the new model request.

The enrollment pins the task for every attempt. For a repair before
handoff, the controller reopens the previous candidate and verifies its
file bytes against the retained proposal and the accepted owner decision.
The second model request carries those bytes and a fixed reason for the
repair: verification rejected the candidate, or the owner requested a
revision after verification. The request excludes owner notes, verifier
cases and diagnostic text. The second attempt requires its own exact
projection approval, spend reservation and independent verification.
The calibration checks that the two projected requests have different
digests and that the repair's prior file matches the first worker artifact.

After a first-build handoff, the installed fixture can use its remaining build on a reviewed draft correction. Follow the [owner procedure](operator.md#repair-a-published-draft) to select the current feedback, authorize the new child and inspect its source. The request includes the owner's correction and the exact draft file. The draft commit becomes the successor's sole Git parent. The original enrollment still sets the scope and the private verifier cases.

An installed macOS arm64 rehearsal exercised this path with a sandboxed coding CLI, a synthetic model gateway, a local publication reservation and loopback GitHub review responses. A moved head and a conflicting correction were refused. Restarting the poller preserved the pending plan. Two separately authorized builds completed independent verification and produced two restored bundles. The dedicated CI assertion path was exercised with synthetic GitHub responses. Live GitHub feedback and paid model calls for a repair remain unqualified. The [recovery test and replay procedure](adr/0013-post-draft-continuation.md#evidence-and-revisit-conditions) reproduce the durable workflow checks.

A different task needs its own reviewed enrollment. This mode uses the
synthetic-only worker route. Live paid delivery retains the separately
qualified fixed clamp projection.
