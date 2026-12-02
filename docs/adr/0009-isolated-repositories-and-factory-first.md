# ADR-0009: Isolated repositories and factory-first qualification

Status: Accepted
Date: 2026-12-01
Decision authority: Joel Nelson's explicit requirement for separate codebases and factory-first, Cruuvo-second adoption

## Context

The factory must develop more than one codebase without mixing work. Its first real application is its own repository. The owner's second application is Cruuvo, after the factory proves itself. Disposable fixtures are needed before either real workload and do not change that adoption order.

## Decision

Require explicit project and repository boundaries throughout the factory, including work identity, context, workspaces, credentials, evidence, publication and task completion. Include multi-repository isolation in core qualification. Support repositories within one project as well as separate projects; enrollment in a common installation does not grant cross-repository access.

Use the factory as the first real development target. Require recorded factory self-development and release-transition evidence before the second application runs. The candidate factory cannot change the active controller, policies or acceptance rules governing its own work. Keep the second application's enrollment and private configuration outside this public repository.

Acceptance here records the owner's product requirements and adoption order. The mechanisms and tests in [repository isolation and qualification](../repository-isolation.md) define the implementation contract; runtime support remains unimplemented and unqualified. This record accepts only the product requirements and adoption order. [ADR-0010](0010-lean-release-and-community-planning.md) separately records the later acceptance of technology directions.

## Alternatives

Single-repository-only architecture would postpone required identity and authority boundaries. Separate branches or a shared agent conversation alone would not establish the required separation. Using the second application as the first real experiment would reverse the owner's order. Letting a candidate factory activate itself would invalidate the separation between generating a change and authorizing its use.

## Consequences

Use a disposable repository pair to test collisions, concurrent work and rejected cross-scope requests. Bootstrap a reviewed factory artifact with ordinary development tools, then use that pinned version to develop candidates. Qualify upgrade and rollback separately. Retain a single installation where sufficient; this decision does not require Kubernetes, a database per repository, enterprise tenancy or atomic multi-repository changes.

## Evidence and revisit conditions

The owner's direction on 2026-12-01 explicitly required multiple separate codebases, the factory as first candidate, and Cruuvo second after proof. [F26/F27 and the existing issue refinements](../implementation-plan.md) describe the planned tests. Scope or adoption-order changes require another owner decision; implementation mechanisms may evolve through normal ADR review while preserving these requirements.
