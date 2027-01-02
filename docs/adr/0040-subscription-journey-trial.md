# ADR-0040: Delegate one subscription-generated journey regression

Status: Proposed
Date: 2027-01-02
Decision authority: Pending maintainer review

## Context

[PR 182](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/182) verified unattended delivery of a fixed paragraph. [ADR-0034](0034-local-test-proposals.md) stops at a local proposal. Neither establishes that a subscription worker can solve a backlog task and reach protected merge without help.

The [interrupted-publication journey](../review-journey.json) lists each expected result once. Removing the duplicate-case guard from the [checker](../../scripts/check-review-journey.py) allows a repeated mapping to pass with one event per distinct case. The existing test checks duplicate events but misses that change.

## Decision

Propose a separate opt-in under [ADR-0032](0032-unattended-operation.md) for one test method in [the journey suite](../../tests/test_review_journey.py). Start from current protected main on a fresh isolated branch with the seven required checks pinned to their approved producers, strict updates and no bypass. The earlier trial branch lacks this suite. Confirm the target before changing any settings.

Bind the trusted submitter, open [issue 156](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/156), criteria digest, repository, branch, base, inputs, worker and verifier to one revocable grant of at most 24 hours. Recheck the grant before each effect. Record a durable claim before one ChatGPT generation. Hold on any uncertain outcome. Keep the pre-login controller separate from the signed-in worker. No API fallback.

The worker proposes the assertions. Replay the restored candidate in a disposable networkless container against the pinned checker and a copy with duplicate detection removed. The original must pass. Only a missing expected exception may establish regression detection. Independently verify the GitHub tree, exact proposed bytes and replay evidence at the PR head before service approval. The publisher cannot attest acceptance or either Codex review.

## Alternatives

A supervised import would add an operator action after submission. Direct integration into main requires separate authority and a different review App. Reusing the documentation grant would exceed its scope.

## Consequences

Keep the existing documentation and repair grants unchanged. A changed head, stale base, altered task, missing receipt, failed sandbox, expired grant or human rescue stops qualification. Preserve the journal and reconcile uncertain writes before considering another attempt. Preserve the independent human gate for factory adoption.

## Evidence and revisit conditions

The [local prototype](../../scripts/journey_proposal.py) and [offline tests](../../tests/test_journey_proposal.py) cover proposal scope and replay only. Before live use, exercise a disposable run including interrupted dispatch, changed inputs and rollback. For [issue 69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69), report intervention counts, timing, subscription usage where observable, all seven exact-head results, merged tree and remaining fault drills. This regression alone cannot complete the full journey map.
