# ADR-0030: Solo maintainer review

Status: Accepted
Date: 2026-12-13
Decision authority: Maintainer approval for Alpha 3 in the [#37](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/37) implementation discussion

## Context

A PR author cannot submit their own approving GitHub review. One maintainer can review a factory candidate but would be locked out of their own changes under a universal one-approval rule. The isolated [trial](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/44) demonstrated exact-head approval dismissal and independent review publication. That trial exercised the two review checks only.

## Decision

Offer an opt-in Solo profile per repository. Preserve strict CI and require the two Codex checks and Factory Review Policy from the separate review App. The owner signs the disposition over the PR, revisions, settings and review evidence. The publisher cannot grant review checks. Neither App has bypass authority.

Resolve the author from GitHub. Only the pinned human's own PR can use a second, independent, read-only acceptance session with explicit criteria. Other authors require that human's current GitHub approval. The human must remain independent of factory work and leave the final push to the publisher. F27 still requires a real independent human approval before merge. Existing settings retain their previous behavior.

## Alternatives

A second maintainer would support universal approval but is unavailable. Republishing personal work under a bot identity obscures authorship. Administrative bypass would undermine the review requirement.

## Consequences

A separate session can use the same model. The operator judges its report and signs the decision. Transcript hashes establish capture integrity, not vendor attestation. A check records a point in time. GitHub keys checks to commits and cannot retract a published success automatically when a review is dismissed without a push. Run the live merge gate immediately before merging. Never reuse a reviewed head for another PR. Require a new commit after revocation. The operator must hold merges if the review App or owner signer is unavailable.

### Maintainer clarification for #8

The maintainer confirmed that risk alone does not change the Solo route. For their own changes the independent acceptance session remains mandatory. A factory-authored change still requires the pinned human's independent approval. A repository may choose a stricter hold for maintainer-authored changes on selected paths. The [operator guide](../operator-console.md#solo-maintainer) describes the scope and evidence limits. The hold adds no new authority.

## Evidence and revisit conditions

See the [operator procedure](../operator-console.md#solo-maintainer) and [F27 plan](../implementation-plan.md). Test both routes, wrong producers, missing approvals, replaced captures and stale heads before activation. Revisit when multiple eligible humans join or automatic merge is considered.
