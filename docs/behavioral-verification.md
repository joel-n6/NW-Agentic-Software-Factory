# Behavioral verification and continuous learning

[Milestone M8](https://github.com/joel-n6/NW-Agentic-Software-Factory/milestone/4) follows [unattended operation](unattended-factory-operation.md). [ADR-0037](adr/0037-behavioral-verification.md) records the direction. The interrupted-publication pilot runs during F41 and F43. Full qualification still follows F45.

## Regression sweep

Run `make check-review-journey` for [review-publication-01](review-journey.json). The Go checks run it as well. It reports the named fixture cases that passed. A stale test name, skip or missing result fails the sweep. It exercises unavailable signers, missing receipts, lost responses and process exits around each of the three review checks. A clean synthetic run cannot establish that macOS displayed zero dialogs.

For live evidence count every human action through protected merge. Record the exact revision, independent acceptance, both Codex results, all seven check producers and outcomes, and cleanup. An owner signature, a password dialog or a manual restart disqualifies the run even if it merges. Keep the service grant separate from Solo. Never treat a successful GitHub comment as a published check.

## What would convince a reviewer?

A green Settings banner tells us the interface received an answer. To demonstrate persistence, restart the service and observe an independent read. Use the same question for each journey. Which observation would distinguish a working feature from a convincing failure?

| First journey | Misleading signal | Required observation | Negative control |
| --- | --- | --- | --- |
| Provider reconnect | A save banner or cached status | After restart, a fresh browser session sees the status reported by the synthetic broker. A separate native test verifies credential access. | Make the broker unavailable. The UI must stop claiming a verified connection. |
| Switch repositories | The title changes | With similar tasks in A and B, confirm B shows only B’s runs, limits and actions. | Delay A’s result until B renders. Reject A’s stale action and keep B unchanged. |
| Interrupted publication | A review comment says the change passed | Compare the current PR head, trusted App check IDs, cleanup receipts and journal after restart. Verify all seven before merge. | Lose the response after one simulated write. Reconcile independently or hold once without repeating the write. |

## From intent to proof

1. **Investigate.** The agent writes a short internal brief with the goal, exclusions, existing code paths, likely failure, smallest sufficient change and acceptance observations. Reuse existing components. Resolve reversible uncertainty on fixtures. Ask the operator only when a decision affects scope, authority or an irreversible outcome.
2. **Map.** Keep a small index and a file per journey in the enrolled repository. Include a stable ID, owner, affected paths, entry point, fixture, user actions, expected observations, negative control, cleanup and evidence type. Link to existing test IDs. Update the map and remove stale examples with the behavior change. Preserve documented compatibility.
3. **Select.** Load the approved map and skills from the pinned base. Combine task criteria with changed paths, including both sides of a rename. Shared or unknown paths trigger the authorized full sweep or one explicit hold if it exceeds scope. Record reasons for included and skipped tests. Treat proposed map changes as review input until accepted.
4. **Run.** Give the builder an isolated workspace. Have it exercise its own change, then have an independent verifier inspect the exact artifact against trusted criteria. A new head invalidates prior candidate proof. Recheck the base and policy before publication. Neither a model’s report nor its memory can clear a gate.
5. **Report.** Extend the existing [review report](operator.md#read-the-reviewer-report). Lead with unresolved failures, missing proof and skips. Link to the diff, executed tests, omitted tests and reasons, elapsed time, spend, recovery actions and next permitted decision. Generate totals from recorded events. An eligible run must proceed without a morning approval queue.
6. **Learn.** Reproduce recurring failures on disposable inputs. Choose the smallest effective control, including a type constraint, lint rule, boundary check, regression test or runtime invariant. Demonstrate failure before, success after and one valid behavior still allowed. Link the reviewed lesson to the test and journey.

## Evidence by effect

Bind each record to project, repository, base, head, task, attempt, profile, journey version, verifier identity, observed outcome and artifact digest. Restrict raw evidence to authorized readers. Publish only redacted summaries.

| Effect | Useful proof |
| --- | --- |
| Console rendering and interaction | Browser assertions, keyboard path, viewport and relevant visual comparison. Capture sanitized failure traces on synthetic data only. |
| CLI or installed binary | Exit status, expected output and independent readback of the resulting state |
| Credential availability | Classified status from the intended identity across restart plus denial for an unrelated identity. Never capture passwords, session headers, native prompts or key material. |
| Spending and retries | Reservation and settlement history under each limit, including retained uncertain charges |
| Recovery and merge | Recorded intents, reconciled external IDs, evidence for the final revision and effective protected checks |
| Release | Exact source, archive, provenance, activation smoke and rollback evidence under separate authority |

Playwright exercises the browser boundary. WebKit coverage cannot establish native Safari, Keychain, FileVault or pre-login behavior. Use separate disposable guest trials for those claims. Do not make screenshots mandatory for unrelated changes.

## Knowledge and isolation

Keep reusable engineering principles in the reviewed factory pack. Keep project lessons in versioned Markdown beside the project's own skills. Record source evidence, scope, owner, last validation, review trigger and any superseding lesson. Retrieve only the relevant entries. Prune obsolete guidance and test that a second repository cannot retrieve the first repository’s lessons. Use synthetic examples for shared promotion. Obsidian is optional.

GitHub issues retain current acceptance criteria. Beads and Dolt retain planning relationships. Execution evidence, leases, credentials, approvals and budgets never come from Markdown. A memory entry may recommend a test. Only the approved profile can permit it.

## Experiments and exit criteria

Run the current suite and the proposed selection on the same disposable revisions, including known-good controls and seeded faults. Report sample counts, skipped cases, unexplained misses, false alarms and replay instructions. Keep full coverage until the selection comparison supports narrowing. Never drop any of the seven protected checks.

- **Bombadil** explores bounded action sequences against disposable console fixtures with no live integrations. Preserve the seed and minimized steps. Convert reproducible failures to deterministic tests. Compare unique failures and investigation effort with Playwright alone.
- **TLA+** models [one delegated repair](adr/0036-delegated-draft-repair.md). Include competing controllers, lost responses, restart, revocation and expiry. Record model bounds and map counterexamples to implementation tests. A bounded TLC result covers the model only.

For each pilot, record adopt or defer with evidence, maintenance cost and a removal path. Keep the pilot optional. Defer Lean until a specific theorem warrants the effort.

Compare eligible runs by repository and task class. Count every prompt, personal signature, approval, command and manual restart after admission. Any rescue fails the zero-intervention trial. Track elapsed and waiting time, first-attempt acceptance, verified changes per eligible submission, cost per accepted change including failed attempts, escaped and repeated defects, manual recovery and unnecessary changes removed in review. Report unknown cost separately from zero. Keep these measures alongside [DORA delivery metrics](engineering.md). A protected merge alone cannot establish deployment performance.
