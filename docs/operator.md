# Operate an admitted local task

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
jq '{decision, attempt, base_revision, candidate_revision, checks, diff}' "$review_dir/report.json"
```

The default report omits source text and private paths. To inspect the actual
change, add `--include-source` and read `.unified_diff` in the private output.
The daemon checks the open review window and retained Git objects. For a
completed handoff it checks the recorded decision, evidence and bundle again.
A missing bundle leaves the historical handoff recorded and makes the current
diff unavailable. A rejected verification gets a failed result when the
factory can prove the check ran. Missing proof is reported as unconfirmed.
Per-test results are available only from runners that recorded them.

For a factory-generated draft, the PR body links the exact Git comparison and
names the required check in the pull request's **Checks** tab. GitHub Actions
can attach that check to the generated merge commit. The factory repository's
Go workflow also summarizes the two integration commands in GitHub Actions.
It lists failures, missing results and explicit skips before passing counts,
identifies the candidate and tested checkout, and links the job log for test
output and skip reasons.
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
diff -u "$review_dir/before" "$review_dir/after"
```

The daemon restores the retained Git bundle into a fresh object database and reads the file from the base and candidate commits. Before returning either file, it checks that the same evidence is still pending and the review window is open. The result includes both file contents, their hashes, and the original review input identifying the candidate, verification and bundle. Give an independent reviewer the private result and retain control of the owner socket. A stale digest, a closed review window or a damaged bundle returns an error. You can also [inspect the Git objects independently](delivery-fixture.md#inspect-the-candidate-and-decide).

After inspecting the change, save the following shape as a private review file. Use the run, manifest digest, candidate revision and evidence digest from the review you inspected. Choose a fresh decision ID for each distinct decision.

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
