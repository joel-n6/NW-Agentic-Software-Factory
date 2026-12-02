# ADR-0005: One module with enforceable package boundaries

Status: Accepted
Date: 2026-12-01
Decision authority: Maintainer-delegated architecture finalization on 2026-12-01; see ADR-0010. Implementation and qualification remain pending.

## Context

The factory needs several responsibilities, but starting with independent services, shared databases, or a plugin marketplace would add contracts and operational work before a useful fixture exists.

## Decision

Start with one repository and one Go module. Use small process entry points, internal contracts, deterministic workflows, typed Activities, supervised workers, and concrete integration adapters. Follow the [placement and dependency rules](../repository-structure.md). Add packages as behavior arrives and enforce boundaries in CI. Keep experiments and optional integrations outside core runtime dependencies.

## Alternatives

A single large orchestration package would mix permissions, process state, and side effects. A multi-service monorepo or many repositories would create distributed versioning and deployment work prematurely. A public SDK package without consumers would promise compatibility before the contracts are understood.

## Consequences

Some interfaces will evolve during the first fixture. Tests must preserve the important invariants while allowing package refactoring. One module does not mean one privilege boundary: controller and worker processes still use separate capabilities and credentials. Runtime package directories are planned, not empty scaffolds added to this documentation change.

## Evidence and revisit conditions

[ADR-0010](0010-lean-release-and-community-planning.md) records the finalization authority and release boundary. Acceptance selects the design; it does not claim implementation or qualification.

[F01 and the engineering practices](../engineering.md) establish the initial executable gates. Revisit module or service boundaries when a concrete external consumer, deployment need, or ownership bottleneck demonstrates value. Do not split merely to mirror agent role names.
