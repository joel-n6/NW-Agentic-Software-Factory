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

After the first verifier result or review input, `request-changes` can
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
owner approves the repair. It also checks the readback after a daemon
restart and after restoring a deliberately withheld bundle.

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

The enrollment pins the task for every attempt. For the one supported
repair, the controller reopens the previous candidate and verifies its
file bytes against the retained proposal and the accepted owner decision.
The second model request carries those bytes and a fixed reason for the
repair: verification rejected the candidate, or the owner requested a
revision after verification. The request excludes owner notes, verifier
cases and diagnostic text. The second attempt requires its own exact
projection approval, spend reservation and independent verification.
The calibration checks that the two projected requests have different
digests and that the repair's prior file matches the first worker artifact.

A different task needs its own reviewed enrollment. This mode uses the
synthetic-only worker route. Live paid delivery retains the separately
qualified fixed clamp projection.
