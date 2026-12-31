# ADR-0037: Verify observable behavior and curate scoped engineering lessons

Status: Accepted
Date: 2026-12-30
Decision authority: Maintainer approval of the verification and learning recommendations on 2026-12-30 Pacific, recorded in [M8](https://github.com/joel-n6/NW-Agentic-Software-Factory/milestone/4).

## Context

A Settings save can succeed while the broker cannot read the credential after restart. A review comment can describe a successful review while a required check is absent. These failures cross component boundaries. We need to exercise the behavior users rely on and let the next worker discover known failure modes without repeating the investigation.

## Decision

After [F45](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69), extend the trusted repository profile with a versioned map of user journeys. Bind a deterministic verification plan to the task and the candidate. Use Playwright for rendered console journeys, keep independent verification, and attach behavior-specific evidence to the ranked report. Keep [the existing delegation boundaries](0032-unattended-operation.md) and all seven required checks.

Use the existing factory and project skill scopes. Keep repository lessons separate by default. Require a reviewed, redacted change to promote a reusable principle to the shared pack. Never turn learned text into executable authority. The [plan](../behavioral-verification.md) defines the experiments and limits.

## Alternatives

Universal video requirements miss nonvisual failures and can expose sensitive state. A shared writable vault could leak repository information or propagate an unsafe instruction. A second scheduler would add competing state and recovery paths. Retain the current controller and use a scoped map with evidence suited to each effect.

## Consequences

Maintainers must update journeys with behavior changes and keep browser fixtures reproducible. A stale map can hide regressions. Fall back to the authorized full sweep or hold when coverage is uncertain. Keep optional pilots outside required CI. Disable selective execution and revert to the existing suite if selection misses a fault. Preserve existing records and review requirements.

## Evidence and revisit conditions

Acceptance of the design adds no runtime capability or live grant. Compare with the existing suite on matched inputs. Revisit on missed regressions, cross-project retrieval, excessive false alarms or more routine interventions. Require a separate adoption decision for either pilot after measuring its incremental value. See [sources](../../CREDITS.md) and [implementation order](../implementation-plan.md).
