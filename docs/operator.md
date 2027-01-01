# Operate an admitted local task

For a graphical overview across local repository enrollments, open the [factory operator console](operator-console.md).

The local owner socket lists work for one enrollment and supports status, cancellation, and reconciliation of an already-admitted child. Each socket belongs to one enrollment and one existing receipt. Use the exact manifest and child run ID from that submission, even when multiple repositories use the same local task ID.

## Start the socket

Follow the [local fixture](fixture.md) or [isolated worker](worker-fixture.md#run-through-native-admission) runbook through enrollment. Stop the bootstrap daemon for this enrollment. Start the same daemon with both optional socket flags. Use the same `--worker-config` when the enrollment uses the isolated worker.

```sh
operator_dir="$(mktemp -d /tmp/factory-operator.XXXXXXXX)"
chmod 700 "$operator_dir"
operator_socket="$operator_dir/owner.sock"

bin/factoryd --enrollment "$enrollment" \
  --operator-receipt "$receipt" --operator-socket "$operator_socket"
```

The socket parent must be mode 0700 and the socket is mode 0600. On macOS and Linux the daemon also checks the peer's effective UID using the Unix socket API. The CLI checks the server's UID. Choose a short absolute path because Unix socket paths have a 103-byte limit here. Keep the empty sibling lock file in place while using the path. A second daemon cannot take it over while it is active. Restart with the same flags after a clean stop or a verified stale socket.

## List enrolled work

```sh
bin/factory operator list --socket "$operator_socket"
bin/factory operator list --socket "$operator_socket" --after "$next_after"
```

The JSON page shows the enrollment scope and epoch, then up to eight work
items ordered by submission ID. Use the returned `next_after` value for the
next page. An empty `items` array means this page has no matching admissions.
Query the other enrollment's own socket to see its work. Start from the first
page again to pick up submissions that arrived earlier in sort order.

Each item shows its admitted workflow identity, child run when confirmed,
state, reason, task issuance time and any applicable stage or decision deadline.
Candidate, evidence and artifact identities come from the verified run records.
`handed-off` means Temporal recorded the exact handoff. Use `evidence` to
verify the retained evidence and `restore-check` to inspect the bundle during
recovery. Missing child lineage quarantines the known admission and withholds
controls. Missing enrollment lineage makes the list unavailable.

For candidate delivery, the list and console show the recorded stage and build
attempt. `further_builds` counts slots after this attempt under the build cap.
A funded public task has no second slot. A slot does not grant a retry, prove
dispatch, reserve money or establish a remaining balance.

For a broker-backed builder, `operator list` and the console read the exact
launch from the local broker. The `spend` object records the observed time,
the approved one-call ceiling, the reservation held for that attempt and
the remaining budget in millionths of a US dollar. The remaining amount
is the smallest headroom across the lifetime pool and applied installation,
provider, repository and task limits at that time. A zero reservation means
the broker found the grant and no ledger hold. A missing `spend` means
unknown, including when the installed broker predates this read operation.
The provider's final charge remains unknown. A quote alone cannot establish
a balance. Refreshing this snapshot cannot authorize a launch or repair.

A rejected verifier stage offers repair only when the retained worker evidence
confirms a failed test and the decision window and attempt permit it.
When the verifier rejects the last permitted build, the reason explains
that no builds remain. This includes a funded run limited to one build.
An expired owner decision alone cannot establish that the limit was reached.
A pre-dispatch fence shows `not_run`. Missing proof shows `unconfirmed`. Inspect
the original run with `operator status` below before acting. A builder rejection
alone cannot identify a specific provider fault. Only the matching plan expiry
receipt establishes that the plan expired before dispatch.

`permitted_next_actions` is a point-in-time hint for supported owner commands.
For example, an isolated check can leave a candidate awaiting review or repair.
A pending clarification displays its exact question digest and reply deadline.
Use the original manifest and run ID when acting, and fetch fresh status.
The authority and exact evidence checks remain part of each command.

## Inspect, cancel, or reconcile

Run these commands in a separate shell using the same socket path:

```sh
bin/factory operator status --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id"
bin/factory operator cancel --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id"
bin/factory operator reconcile --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id"
```

Status returns a bounded JSON admission record for the exact child. Cancellation and reconciliation apply to tasks using the enrolled deterministic worker. Cancellation sends a stop request to the existing workflow. Check status for a confirmed terminal stop before counting the slot as released. Reconciliation asks the existing workflow to observe its worker and cannot create new work. Use the separate socket for a second enrollment. A foreign manifest, wrong run ID, or missing original history fails closed.

Stopping `factoryd` closes the socket and stops polling. The supervised worker remains responsible for the running process and its deadline. Restart the daemon with the unchanged enrollment and receipt, then inspect or reconcile the original child.

This entry point assumes one trusted host operator and the fixture's trusted loopback Temporal development server. The socket's OS identity check applies to this ingress. Place raw development Temporal access inside the same trusted boundary.

## Export redacted evidence

```sh
bin/factory operator export --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id"
```

Use the original manifest and exact child run ID with the running enrolled
daemon. Export verifies the retained evidence for a successful run and prints
a JSON record to standard output. The record contains the scope IDs, Temporal
workflow and child run IDs, result kind and state, and base revision.
`evidence_sha256` is checked against the retained run evidence bytes. For a
delivery, the export also checks accepted review and clarification records.
It reports the candidate revision and two hashes recorded in that receipt,
`recorded_verification_sha256` and `recorded_bundle_sha256`. Export does not
rerun verification or reopen the Git bundle.

For the [isolated repair trial](adr/0038-service-handoff.md), a verified
service handoff also includes `service_principal` and `settings_revision`
under `delivery`. Owner exports keep their existing format. After verifying
the retained record and bundle, the console names the service in the
**Service decision** check. Expand **Evidence digest** to see the settings
revision. A service decision does not count as an owner action. Reading
this history does not enable live service handoffs or authorize publication.

The export omits task text, source and artifact paths, worker output, and review
and clarification contents. Check that the scope IDs and revisions are
appropriate for the intended audience before sharing. Keep the full record
from `factory evidence` private.

Incomplete runs, mismatched scopes, and missing or damaged run evidence or
accepted review records cause export to fail. The command requires a running
owner socket and poller. Use the separate [cold restore procedure](postgres-recovery.md)
to verify the retained Git bundle itself and inspect a completed handoff
after shutdown.

## Reproduce the two-repository check

Run the CLI list check with the pinned Temporal CLI and Go toolchain. It uses
two disposable projects with colliding task and submission IDs, checks an
enrolled peer with no admitted work and foreign receipt/run refusal, and verifies
exact after-page and restart behavior. It also checks that a scoped export
omits private markers and refuses damaged evidence.

```sh
go test -tags integration -run '^TestOperatorWorkView$' -count=1 -v ./test/integration
```

Use a started disposable guest from the [worker runbook](worker-fixture.md), pinned Temporal CLI, and the factory's Go toolchain:

```sh
FACTORY_TEST_LIMA_HOME=/abs/disposable-lima \
FACTORY_TEST_LIMA_PATH=/abs/limactl \
  go test -tags integration -run '^TestLocalOperator$' -count=1 -v ./test/integration
```

The test builds the three binaries, starts its own loopback Temporal server, and uses two disposable repositories in one project with matching local task and submission IDs. Each has a separate enrolled socket. It checks foreign scope and run refusals, stops one daemon while its isolated worker is active, restarts, recovers a stale socket after a crash, reconciles the same invocation, and confirms exact cancellation while its peer continues.

On a disposable Linux guest, run `go test -run '^TestOtherLocalUID$' -v ./internal/operator` as root to verify the private socket denies a connection from a separate unprivileged UID.

On macOS arm64, the [two-account installation check](distribution.md#exercise-the-installed-archive)
opens both project sockets with the installed CLI and tests access from a
second OS account. It uses two synthetic tasks and exits without requesting
model or tracker credentials.

## Read the reviewer report

Use the enrolled owner socket, task manifest and exact child run ID to get a
ranked report for a candidate delivery. It identifies the repository scope,
attempt, base and candidate, and shows failed or unconfirmed required checks
before passing checks.

```bash
review_dir="$(mktemp -d)"
factory operator review-summary --socket "$operator_socket" --manifest "$manifest" \
  --run-id "$run_id" > "$review_dir/report.json"
jq '{decision, attempt, stage, recorded_state, base_revision, candidate_revision, checks, diff}' "$review_dir/report.json"
```

The default report omits source text and private paths. To inspect the actual
change, add `--include-source` and read `.unified_diff` in the private output.
The report separates the recorded Git review and current Git source access
from the owner decision.
A Git check is pending while its snapshot is being verified and has not run
if an earlier stage has blocked the attempt. When the manifest requires
clarification, the report lists the reply result for that candidate and attempt.
A recorded Git review can still show a pass after the owner window closes.
Source access follows the current review window or verified retained handoff.
If `.unified_diff_escaped` is true, the display spells Unicode format and
default-ignorable marks, non-tab and non-newline controls, and Unicode line
and paragraph separators as `\u{XXXX}`. It doubles literal backslashes.
The display omits the scratch diff's Git blob IDs.
Use the verified Git bundle for patch application. Candidate bytes and their
evidence digests remain exact.
While local handoff is running, the report shows the recorded owner approval
without marking the handoff complete.
An interrupted handoff keeps the exact decision evidence. An unknown or
cancelling handoff reports `owner_approved_handoff_unconfirmed` without
offering a retained diff or handoff evidence digest.
The daemon checks the open review window and retained Git objects. The report
offers owner review when the exact applied candidate and retained passing
verifier receipt are available. A missing receipt keeps the historical pass
and verified diff visible while the next decision remains on hold. When
clarification is required, the report also checks the saved accepted replies.
These checks describe the evidence available when the report was read. For a
completed handoff it checks the recorded decision, evidence and bundle again.
A missing bundle leaves the historical handoff recorded and makes the current
diff unavailable. A pending draft repair can show a verified successor diff
while the original handoff or owner correction is unavailable. The report holds
the owner review invitation until it can verify both. A rejected verification
gets a failed result when the factory can prove the check ran on the exact
recorded commit, even if the checkout moved. A verified pre-dispatch fence
shows that the check did not run. The report confirms a verifier stop when
the retained receipt proves launch and stop. Missing proof is reported as
unconfirmed.
A recorded build rejection appears with its evidence digest even when the
attempt never produced a candidate.
Per-test results are available only from runners that recorded them.

For a factory-generated draft, the PR body links the exact Git comparison and
names the required check in the pull request's **Checks** tab. GitHub Actions
can attach that check to the generated merge commit. The factory repository's
Go workflow also summarizes the integration commands in GitHub Actions.
It lists failures, missing results and explicit skips before passing counts,
identifies the candidate and tested checkout, and links the job log for test
output and skip reasons. The summary flags retained output that reaches its
size limit or cannot be saved. Each invocation uses a fresh private evidence
directory. The test command keeps its own exit status.
The report and links do not grant approval.

## Review a delivery candidate

Start the enrolled delivery poller with its reviewed `--delivery-config`, `--operator-socket` and `--operator-receipt`. Once the independent verifier passes, inspect the changed file while the delivery awaits clarification or an owner decision. Pin the evidence digest from that child's status. Keep the output in a private directory.

```sh
review_dir="$(mktemp -d)"
factory operator status --socket "$operator_socket" --manifest "$manifest" \
  --run-id "$run_id" > "$review_dir/status.json"
evidence="$(jq -er '.delivery.receipt.evidence_sha256' "$review_dir/status.json")"
factory operator review-source --socket "$operator_socket" --manifest "$manifest" \
  --run-id "$run_id" --evidence-sha256 "$evidence" > "$review_dir/source.json"
jq -j '.before' "$review_dir/source.json" > "$review_dir/before"
jq -j '.after'  "$review_dir/source.json" > "$review_dir/after"
```

The extracted files preserve the raw bytes for independent verification. Use
`review-summary --include-source` to display the change for a reviewer.

The daemon restores the retained Git bundle into a fresh object database and reads the file from the base and candidate commits. Before returning either file, it checks that the same evidence is still pending and the review window is open. The result includes both file contents, their hashes, and the original review input identifying the candidate, verification and bundle. Give an independent reviewer the private result and retain control of the owner socket. A stale digest, a closed review window or a damaged bundle returns an error. You can also [inspect the Git objects independently](delivery-fixture.md#inspect-the-candidate-and-decide).

To prepare an unsigned decision from a passing review, run the following in your private review directory. The report stays on standard output.

```sh
review_file="$review_dir/decision.json"
factory operator review-summary --socket "$operator_socket" --manifest "$manifest" \
  --run-id "$child_run_id" --decision-draft "$review_file"
```

Use a new absolute path in a directory you own with mode 0700. The CLI creates a mode 0600 file containing the workflow and child run IDs, request digest, candidate revision and review evidence digest. It leaves the action, decision ID and findings empty. Inspect the exact change and fill those fields before submitting. The draft grants no authority and cannot extend the decision window. A clarification wait, unverified evidence or completed handoff cannot produce a draft.

For a failed behavioral check, the CLI requires a verified failure receipt
and a current owner window permitting `request-changes`. The work list must
confirm the same verification stage and first attempt, a failed check, and
one remaining build. If those details are missing or the list also offers
approval, inspect the original run before trying again. That draft is only
for repair. A stopped or unconfirmed launch cannot produce one.

Alternatively, after inspecting the change, save the following shape as a private review file. Use the run, manifest digest, candidate revision and evidence digest from the review you inspected. Choose a fresh decision ID for each distinct decision.

```json
{
  "decision": {
    "decision_id": "review-one",
    "action": "approve",
    "run": {"workflow_id": "<workflow-id>", "run_id": "<child-run-id>"},
    "request_sha256": "<admitted-request-digest>",
    "candidate_revision": "<reviewed-full-commit>",
    "evidence_sha256": "<review-input-digest>"
  },
  "findings": "<what the reviewer checked and concluded about this exact change>"
}
```

```sh
factory operator approve --socket "$operator_socket" --manifest "$manifest" \
  --run-id "$child_run_id" --review "$review_file"
```

Use `request-changes` in the command and the decision to request the remaining repair attempt. A failed behavioral check also permits a repair request with its own evidence digest. Approval requires review notes. The CLI hashes the exact UTF-8 text. The daemon stores the submitted notes and the kernel-observed owner UID under the enrolled evidence scope before seeking an exact, durable decision from Temporal. Rejected proposals can leave a submission record. Temporal records acceptance and the findings digest. The fixture’s guest workers receive no review notes. The simulated owner demonstrates the local authority binding, while a reviewed live milestone still requires substantive independent findings.

## Clarify an exact candidate

A delivery manifest can set `"require_clarification": true` before admission.
After each passing review-input stage the exact candidate enters
`WAITING_CLARIFICATION`. Status shows the candidate, verified review digest,
enrolled configuration, exact run, question digest and deadline. A failed
verification still allows the existing repair decision. If the repaired
candidate passes, it gets its own question.

Save the owner reply to a private JSON file. Copy
`clarification_question_sha256` from the current status into the reply.
Choose an ID you can reuse when retrying the identical submission.

```json
{
  "reply": {
    "reply_id": "clarify-one",
    "action": "continue-current-candidate",
    "question_sha256": "<current-question-digest>"
  },
  "notes": "The public range includes both endpoints. Continue the reviewed candidate."
}
```

```sh
bin/factory operator clarify --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id" --reply "$reply_file"
```

An accepted reply reopens the decision on the same candidate. Approval still
requires a separate owner review. Submitting a reply after expiry, targeting
another candidate or run, or reusing its ID with different content cannot
advance the run. An exact replay returns the current state and the original
receipt, including after handoff while the run and private evidence remain
available.

The notes are a local record. They do not change the approved prompt, source,
scope or test. A changed task requires its own reviewed admission. The evidence
store retains the notes with the UID obtained from the kernel. Temporal and
the handoff record retain the typed receipt and digests. The worker receives
neither the notes nor their digests.

## Repair a published draft

Use this command when a first-build handoff from the installed public-file fixture has an open draft and the owner has identified a correction within the original task. Its two-build allowance covers the entire task, including any repair done before handoff. The fixed clamp and single-dispatch funded profiles have separate authorizations and cannot use this command.

Inspect the [draft feedback](github-draft-observation.md#inspect-check-feedback-after-a-verified-handoff). For a code check, inspect the failed assertion and affected file from the dedicated CI App. A check on GitHub’s generated test merge must use a commit whose first parent is the enrolled base and whose second parent is the exact draft head. For a review, use `draft-feedback --reviews` and copy the selected change request’s `body_sha256` as `review_body_sha256` in the owner correction. Read that version of the review and write the correction in your own words. The builder receives that instruction and the reviewed file. External review text and job logs stay out of its prompt.

For CI-driven repair, the **original draft publication approval** must include a `repair_code_check` object like the example below. Supply the trusted CI App's numeric ID, the check it produces and the exact assertion title it uses in failure annotations. The controller requires a current failed check and exactly one matching failure annotation on the enrolled file. It rereads both before admitting the repair. The disposable GitHub Actions job only signals that publication triggered a workflow. A draft whose approval omitted the CI pin can still qualify through an exact review requesting changes.

```json
{
  "repair_code_check": {
    "app_id": "123456",
    "name": "Minutes behavior",
    "annotation_title": "Rounds partial hours up"
  }
}
```

Save these fields in a private JSON file. Copy the handoff digest from the original successful child's `artifact.sha256`. Use the numeric database ID of the failed check run or submitted review for `feedback_id`. All three GitHub identifiers are decimal strings. Choose `check_failure` or `changes_requested` for `feedback_kind`. The correction can use up to 4,096 UTF-8 bytes. The complete prompt, including the enrolled instructions and prior file, must fit the pinned guest's 15,000-byte limit. An oversized correction is refused before reservation so the owner can shorten it and retry.

```json
{
  "schema_version": 1,
  "handoff_evidence_sha256": "<original handoff digest>",
  "pull_request_id": "12345",
  "pull_request_number": "7",
  "feedback_kind": "changes_requested",
  "feedback_id": "67890",
  "review_body_sha256": "<selected change request body_sha256>",
  "correction": "Round partial hours up using integer arithmetic so the result stays exact for large inputs."
}
```

```sh
factory operator repair-draft --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$original_run_id" \
  --publication-intent "$original_draft_intent" \
  --publication-approval "$original_draft_approval" \
  --publication-approval-sha256 "$original_draft_approval_sha256" \
  --repair "$correction_file" > "$repair_status"
```

Keep the exact intent, approval and independently recorded checksum from the original draft creation. The repair command accepts the publication command's 64 KiB limit per file and verifies the original bytes. The controller verifies the original handoff and publication reservation. It checks that the combined task, prior file and correction fit the guest and leave room for the pinned harness context in the gateway request. If the input exceeds that budget, the controller reports the available room before recording a decision. It reads the selected feedback twice and checks the open draft and both refs after each read. It reconfirms the repository identity before the final draft and ref checks. Observed changes, dismissed reviews and uncertain readback stop the request. GitHub serves these observations through separate endpoints, so they provide evidence from the read window. If the draft changes later, stop the affected work and review the new state. A reserved correction survives a lost reply. Retry with identical files to recover the same child. A competing correction cannot consume a second slot.

If GitHub limits the anonymous feedback reads, the operator command reports its retry time when available. That result occurs before the factory records the correction. Wait until the reported time and resubmit the same files while the enrollment, draft and feedback are still current. The factory rereads the original evidence and current GitHub state.

The authority to start the repair lasts up to five minutes and ends sooner if the enrollment expires. If the daemon stops after saving the owner record but before Temporal accepts it, an identical retry can finish admission inside that window. A reserved repair that reaches its start gate after expiry reports a failure with no delivery activity dispatched. An unconfirmed outcome still requires reconciliation. After expiry, inspect the original enrollment and its durable evidence before further action. Preserve the record during reconciliation. Retrying the same files cannot extend the recorded deadline.

Use the returned `run.run_id` with the original manifest to [prepare a fresh builder attempt](delivery-fixture.md) and approve its grant. Inspect the new verification evidence and use `operator review-source` to review the change from the enrolled base. The review identifies the prior draft as `parent_revision`. Complete the new owner decision before handing off the corrected bundle. The original run ID still retrieves the first handoff. To publish the successor, choose a fresh candidate branch and put the verified `parent_revision` in `repair_parent_sha` in both new intents. Obtain a separate approval for each GitHub write.

## Startup notice delivery under development

[ADR-0035](adr/0035-exception-control.md) keeps startup notices separate from
the owner-only operator socket. The controller records one pre-admission hold
per scope and settings revision. An interrupted first delivery leaves the
record available. Acknowledgment records receipt of that exact notice. It
cannot change the grant, start a run or release the hold.

The internal transport verifies both Unix peer identities. The service can
return a notice ID, timestamp, reason code and delivery status. It rejects
acknowledgments after a settings change. The listener runs separately from
the one-shot trial. This is an opt-in
development path. The installer does not provision it. A locked desktop,
pre-login access and reboot on macOS remain unqualified.

In a disposable installation the service runs `factoryd --serve-startup-notices`
and the operator uses [the console](operator-console.md#inspect-a-startup-hold).
Neither command creates a login job. Both read the same installer-controlled
binding under `/Library/Application Support/NW Agentic Software Factory`.

| Entry | Required ownership and contents |
| --- | --- |
| Installation directory and ancestors | Root-owned directories without group or other write access. The runtime checks Unix modes. Provisioning must separately exclude writable ACLs. |
| `notice.json` | Root-owned regular file, mode 0640. Use a dedicated group for the service and the operator. |
| `notice-run` | Service-owned directory, mode 0710, same group. The mode 0620 socket must inherit the same group. Set the service process group accordingly. Both peers check the other account with kernel credentials. |
| `Review Service` | Service-only directory, mode 0700. The operator never opens the controller journal. |

The JSON object carries `installation` (SHA-256 of the exact private
`controller.json` bytes), `scope` (the controller's project, repository and
source IDs), `settings_revision`, `service_uid` and `operator_uid`. The two
numeric UIDs must be different and nonzero. No secrets go into this file.
Stop the listener and console before replacing the binding. Both processes
reject a changed pin. A missing service produces an unavailable state, while
an authenticated empty inbox displays no notice. The current service supports
one controller binding at a time.

To exercise the transport with two distinct accounts, use a disposable Linux
guest with a root test runner. Build the test binary in a directory both
accounts can traverse. The test uses UIDs 65533 and 65534 and creates a
temporary socket. It uses no enrolled credentials.

```sh
go test -c -o /tmp/factory-operator.test ./internal/operator
FACTORY_TEST_DISPOSABLE_UIDS=1 /tmp/factory-operator.test -test.v -test.run '^TestNoticeSeparateUIDs$'
```

This test exercises the socket protocol with synthetic notices. Reboot,
locked-desktop operation and service installation require separate evidence.

For the complete notice delivery test, use a disposable Linux container
with no network and an empty, root-owned tmpfs at `/Library`. With Docker,
pass `--network none --tmpfs /Library:mode=0755`. The default tmpfs mode
can be `1777`, which lets other users write to the directory. The console
rejects that directory and reports `startup notice unavailable`. Set the
mount mode only in the disposable container.

Compile the matching
`factory` and `factoryd` commands into `/fixture` alongside the test binary.
The test runner needs to create the synthetic records, change user and group
for its children and stop both processes. No other mounted data is required.
Run the following **only inside that container** after building the binaries
with `go test -c -tags integration -o /fixture/check ./internal/control`
and `go build -o /fixture/ ./cmd/factory ./cmd/factoryd` for its platform.

```sh
FACTORY_DISPOSABLE_NOTICE=1 /fixture/check -test.v -test.run '^TestDisposableNoticeConsole$'
```

Expect a verified empty inbox at first, then a synthetic hold. A missing
service, mismatched scope or changed revision must prevent acknowledgment.
The hold and its eventual receipt must survive separate listener restarts.

### Control an active delegated publication

In a disposable installation, the optional `run_controls` boolean in
`controller.json` requires the same pinned notice binding described above.
Changing the file invalidates its previous installation digest. The default
is off. The trial controller opens `notice-run/run.sock` only after independent
acceptance and a signed service decision. The socket closes with that process.
This scope covers the three review check writes and merge. Earlier branch
creation, PR creation and review requests precede this control window.

Both peers verify kernel user IDs. Any process running as the configured
operator can exercise these controls. A read returns the pull identity,
target digest, sequence, expiry, state and whether a write is outstanding.
Pause prevents the next reservation. Stop and deny end the path. An admitted
write may still complete. Resume requires a pause without an unresolved write
and retains the original deadline. Each write requires fresh evidence and the
merge still requires all seven checks. Repeating an identical operator request
returns its historical receipt. Read again for current status.

The service retains the decision journal in the private trial directory.
A lost write response or an interrupted process requires reconciliation.
Do not replay the issue. The startup inbox acknowledges delivery only.
The live control interface is under development and has no installation or
macOS pre-login qualification yet.


For a controlled trial, the service indexes the admission under the pinned
installation before the first remote write. An exclusive file lock marks a
live controller. After exit, the notice service checks the private admission,
the opened PR if present, and the witnessed decision history if initialized.
An unresolved write takes precedence over a stop. A recorded merge suppresses
the exception only when its revision matches the merge effect receipt. A
missing or inconsistent result requires reconciliation. A damaged journal
fails closed. Keep the index, trial directory and acknowledgment together
when backing up the service.

The disposable Linux console test terminates its synthetic child during a
reserved write, restarts the notice service, acknowledges the recovered
exception through the GUI and verifies delivery across another restart.
These fixtures use no GitHub writes, model calls or installed accounts.
