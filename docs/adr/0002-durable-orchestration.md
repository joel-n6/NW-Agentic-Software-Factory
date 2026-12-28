# ADR-0002: Durable orchestration with a Go controller

Status: Accepted
Date: 2026-12-01
Decision authority: Maintainer-delegated architecture finalization on 2026-12-01; see ADR-0010. F01/F02 implement the development fixture; persistent operation remains a separate qualification.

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

## Fixture implementation

[F01](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/6) and [F02](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/7) exercise this decision with the pinned Temporal development server and one controller process. The CLI invokes the same control package as the daemon under a trusted local operator; the alpha's authenticated Unix socket and PostgreSQL profile remain F11 work.

One bounded admission workflow holds the native submission ledger for an enrolled project/repository/source epoch. Each admitted task gets its own deterministic child ID. This keeps the deduplication record available after a child closes and provides an existing workflow to address with an Update; submission never uses Update-With-Start. The ledger is limited to 128 unique submissions and a 24-hour issuance window with a verified minimum 72-hour namespace retention. It does not roll over automatically or use Continue-As-New.

Before bootstrap, persist a create-exclusive intent at a canonical path under the private evidence root. A lost reply only permits reconciliation against the recorded enrollment input. The resulting receipt pins the namespace and run ID, not just the workflow ID. An output receipt is a copy; changing its filename cannot authorize a second bootstrap. Keep the enrollment configuration and canonical intent immutable. A missing intent, missing required history or changed configuration requires reconciliation, never an inferred fresh start.

The Update handler compares the canonical request digest and reserves identity before yielding to child dispatch. The Update ID includes the full request digest, so exact retries reuse an accepted update while a changed payload still reaches the conflict check. Every retry then reads current status and verifies its digest and pinned child history. Workflow and child reuse policies explicitly reject duplicate IDs. Epoch expiry is enforced before admission calls and in workflow time. Activity retries reconcile the same immutable evidence bytes; they make no exactly-once claim about general external effects.

This fixture establishes recovery within the same, un-restored development store. Restoring an older history prefix can erase later admission events without changing its run ID. That case, namespace reconstruction and data loss remain outside this fixture's guarantee and must stop work pending F11 reconciliation/restore qualification. Local intent files are bootstrap metadata, not another scheduler or task database. [The runbook](../fixture.md) records setup, limits and local measurements.
