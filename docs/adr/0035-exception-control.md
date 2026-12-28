# ADR-0035: Resolve unattended exceptions from the local console

Status: Accepted
Date: 2026-12-27
Decision authority: Maintainer approval on 2026-12-27 for the separate local socket with OS identity checks in [#68](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/68). Installation and qualification remain separate.

## Context

An unattended run can start before login under a service account. When a check
fails, the owner needs one decision in the console after login, even if the
process has exited. The [operator socket](../operator.md) checks the caller
against its own user. The trial journal prevents running a consumed issue again.
Neither mechanism lets the desktop owner safely resume a different account's
work. A browser session cannot provide independent review evidence.

## Decision

For [F44](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/68),
use a separate local Unix socket in the controller's trust boundary.
Keep the current operator socket owner-only. Serve the queue on demand under
the controller account, including between runs. Keep the journal private.
Bind the endpoint to an installation and protect its directory from replacement.
Each end must verify its peer's kernel UID against the configured service or
sole operator identity. Fail closed on unsupported platforms or an identity
change. Processes running as that operator share its local authority.

Only the authenticated console backend may present browser requests through
its owner session, exact origin and anti-forgery checks. Never forward a browser
token to the service. Limit the protocol to redacted reads, acknowledgments
and the actions below. Exclude file paths supplied by callers, arbitrary
commands, credentials, grant editing, signatures and direct GitHub writes.

Persist one decision and one inbox item together. Key them by installation,
repository, run, decision and version. Redisplay the same unacknowledged item
after disconnect. Deduplicate by identity across tabs and restarts. Acknowledging
delivery has no execution effect. Record actor, action, request ID, expected
version, base, head, policy, grant and evidence digest. Under the same lock
used to admit effects, verify authority and current bindings, then durably
record the transition before reporting success. Return the original result
for the same authenticated retry. Reject altered retries and stale responses.

| Action | Controller behavior |
| --- | --- |
| Pause | Block new effects. Show any in-flight operation until reconciled. |
| Stop | End further execution for this run. Retain all evidence of prior effects. |
| Deny | Refuse the pending request and end that path. |
| Resume | Only from a recoverable hold, recheck scope, policy, remaining budget, time, revisions, evidence, review requirements and live protections before continuing at the next safe checkpoint. |

Never retry an uncertain write. Reconcile its remote result first, including
a merge already accepted by GitHub. Silence leaves a hold in place. Expiry
requires separate fresh enrollment and revalidation. Never extend a grant,
reopen a terminal run or replay a consumed trial. A changed binding invalidates
the old decision. Preserve all seven checks and any required human review.

Show reason, responsible role, revision, allowed actions and spend first.
Rank failed and skipped checks before successes. Link the bounded, redacted
diff, tests, reviews, seven checks, policy version, cost, retries, interventions
and merge or hold through scoped evidence IDs. Keep routine progress in history.

## Alternatives

A shared writable journal lets desktop processes alter service evidence.
Relaxing the operator socket exposes unrelated commands. Read-only reporting
keeps the boundary simple but leaves the owner unable to act from the console.

## Consequences

This adds an endpoint, installation configuration and recovery logic. An
unavailable endpoint leaves decisions pending. Pre-login execution must never
wait for a browser unless policy already requires a decision. This decision
installs nothing and confers no execution or release authority.

## Evidence and revisit conditions

See [delegated authority](0032-unattended-operation.md), [pre-login identities](0033-prelogin-app-enrollment.md)
and the [implementation plan](../implementation-plan.md). Test wrong peers,
wrong repositories, stale versions, forged requests, concurrent replies, expiry,
notification recovery, and crashes on both sides of each effect. Separately
demonstrate pre-login operation, restart and post-login resolution in an isolated
Mac installation before qualification. Revisit if the controller can share the
operator identity safely or if multiple operators or remote access are required.
