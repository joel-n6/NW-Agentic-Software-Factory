# ADR-0032: Delegate narrowly scoped unattended decisions

Status: Accepted
Date: 2026-12-15
Decision authority: Maintainer approval on 2026-12-16 for implementation of [#63](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/63). Live enrollment and qualification remain separate.

## Context

[PR #62](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/62) passed the required checks with human involvement. [Solo](0030-solo-maintainer.md) requires an owner signature and independent human approval for factory work. Moving these prompts to the console would still require someone to be present.

## Decision

Use a separate, opt-in mode for eligible low-risk changes. Keep current profiles and their authority unchanged. An owner defines a revocable, versioned grant before a run. Evaluate the intersection of installation, repository, host and run restrictions before each consequential action. Deny unknown authority and require human resolution when mandatory.

Use a service identity distinct from the owner to attest the policy decision over the repository, PR, base, head, grant revision and evidence. The independent review service verifies both Codex results and a separate read-only acceptance evaluation against the issue criteria. The code publisher cannot sign or publish review outcomes. Keep all seven checks and the live merge gate. Never represent a service decision as a human approval.

## Alternatives

Keeping Solo alone preserves the human dependency. Reusing an owner's signature for future commits would misrepresent consent. Giving the builder review authority would eliminate independent verification.

## Consequences

This requires a separately qualified verifier, noninteractive service credentials, revocation and an audit trail. A repository that requires an actual human remains supervised at that step. F27 retains its independent human requirement. No change to host protections, current installations or release authority follows from this proposal.

## Evidence and revisit conditions

Follow [M7](../implementation-plan.md#phase-7--unattended-factory-operation) and [#63](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/63). Require disposable restart, stale-evidence, revocation and rollback drills before live use. Suspend delegation if the actor cannot be distinguished, evidence cannot be verified or the effective policy cannot be reconstructed.
