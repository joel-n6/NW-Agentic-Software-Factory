# ADR-0002: Durable orchestration with a Go controller

Status: Accepted
Date: 2026-12-01
Decision authority: Maintainer-delegated architecture finalization on 2026-12-01; see ADR-0010. Implementation and qualification remain pending.

## Context

Development runs outlive terminals and worker processes. They need bounded retries, durable waits, correlated attempts, crash recovery, and history that survives controller restart. An LLM-driven coordinator alone cannot establish those properties.

## Decision

Use a Go controller and Temporal's Go SDK for deterministic workflows, with PostgreSQL as Temporal persistence. Put external operations in Activities and supervise worker processes separately. Use tmux for observation and native CLIs as worker routes. Avoid a second scheduler or generic factory state database initially.

## Alternatives

Tmux and shell dispatch are useful for manual operation but require custom durable coordination. A custom database-backed queue would create retry, timer, history, and recovery machinery we would have to maintain. GitHub Actions fits checks and release jobs but is not the intended owner of long-lived task admission and local worker lifecycles. An agent graph framework may help inside a worker; it does not replace process fencing or target reconciliation. Kubernetes-native workflow systems would introduce a cluster requirement before this project needs one.

## Consequences

Temporal adds a service and persistence operations. Workflow determinism, replay compatibility, task queue routing, and history growth need deliberate tests. Durable Activity retries do not make external side effects exactly once or prove that an old process stopped. The local evaluation profile must clearly differ from persistent operations. Workflow ID reuse protection is bounded by retention; the admission contract must reject expired identities and quarantine missing lineage instead of inferring that a run never happened.

## Evidence and revisit conditions

[ADR-0010](0010-lean-release-and-community-planning.md) records the finalization authority and release boundary. Acceptance selects the design; it does not claim implementation or qualification.

See [Temporal durable execution](https://docs.temporal.io/durable-execution), [SDK guidance](https://docs.temporal.io/develop/go), and [F01/F02/F08/F11](../implementation-plan.md). Revisit if the deterministic fixture cannot recover predictably, maintaining Temporal exceeds measured value, or a simpler foundation meets the same failure tests with less operational cost. This selection is not a benchmark claim against alternatives.
