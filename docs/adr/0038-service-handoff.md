# ADR-0038: Attribute delegated local handoffs to the review service

Status: Accepted
Date: 2026-12-31
Decision authority: Maintainer approval on 2026-12-31 for [#66](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/66). Live enrollment and qualification remain separate.

## Context

[ADR-0036](0036-delegated-draft-repair.md) lets the service request one
specified correction after a draft fails CI. The first bundle must already
exist, and the corrected candidate still needs its own local handoff. Today
[the workflow](../../internal/workflows/delivery.go) waits for a decision
at both points. Even the delegated case in the [cold restore
test](../../test/integration/post_draft_repair_test.go) submits
`approve-original` and `approve-successor` through the owner socket.
[Restore](../../internal/control/restore.go) requires the corresponding
[owner record](../../internal/evidence/review.go).

## Decision

Use one explicit, revocable opt-in for local handoff in the existing
editor-approved trial grant. Limit the pilot to the isolated synthetic
[percentage task](../../internal/contracts/repair_trial.go). The owner can
allow the original handoff alone or include one corrected handoff. An absent
field preserves existing behavior. The effective **Handoff** setting must
also be **Automatic** at the time of each decision. **Ask** keeps the owner
path and **Block** stops the operation.

1. Have the existing review service independently verify the enrolled
   repository, trusted issue and criteria, allowed file, exact candidate
   diff, parent, bundle digest and passing isolated verification. Bind the
   correction to the original handoff, recorded failure and reserved child.
   Only an accepted review awaiting a decision can proceed. Hold on a human
   requirement, unresolved question, changed policy, expiry or missing proof.
2. Sign a distinct, versioned local handoff decision with the service
   identity from [ADR-0032](0032-unattended-operation.md). Bind the
   installation, scope, enrollment, manifest, settings revision, run,
   attempt, base, parent, candidate, evidence, bundle and deadline.
   The builder and publisher cannot issue it. The service derives the
   decision from independently read evidence. It accepts no
   caller-supplied signing payload.
3. Retain the service record before submitting the Temporal update.
   Validate the role, signature and exact inputs in the workflow using
   pinned public data. Recheck current authorization before the effect.
   Serialize competing owner and service decisions against the same pending
   candidate. Recover the accepted decision by readback after a lost reply.
   An identical retry returns the recorded result. A conflicting decision
   cannot replace it.
4. Verify the original decision type during offline restore. Keep legacy
   owner histories readable. Show the service principal and policy revision
   in the console and export. Never substitute an owner UID or count a
   service decision as a human action. A missing record stops restore.

The decision covers one local bundle. Spending, push, draft creation,
correction, ready, acceptance, check publication, merge and release retain
their own gates. All seven checks, Solo and the F27 human review remain
unchanged. Each live run still needs explicit enrollment.

## Alternatives

Retaining both owner prompts preserves the supervised path but prevents
a zero-intervention run. Reusing a repair signature for handoff would let
a decision made before generation approve an unknown candidate. Recording
an automated action as an owner decision would make attribution unreliable.

## Consequences

The service needs narrowly scoped read access to the retained proof.
The controller, workflow, evidence reader and operator report must agree
on the decision type. Deploy compatible readers before enabling new grants.
To roll back, disable new service decisions, reconcile outstanding updates
and retain readers for both historical formats.

## Evidence and revisit conditions

Exercise original-only and paired grants, disabled and expired grants,
human holds, changed evidence, wrong role, competing updates and lost
responses. Restore both bundles with the service offline. Run historical
owner replays and verify that no service record satisfies an owner check.
For [#69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69),
measure a real eligible issue separately after the disposable drill.
Revisit scope only after that evidence is available.
