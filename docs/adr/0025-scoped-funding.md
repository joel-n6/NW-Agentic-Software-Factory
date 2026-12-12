# ADR-0025: Scoped budgets for metered provider work

Status: Proposed
Date: 2026-12-12
Decision authority: The owner approved the funding settings and limits. The implementation and accounting boundary await protected review.

## Context

The installation lifetime pool limits total spending. An operator also needs to contain a single task, repository or provider within daily and monthly allowances. Per-connection totals would let aliases for a provider divide its usage.

## Decision

Extend [F31](../implementation-plan.md#provider-connections-in-settings) with an optional policy. The authenticated console saves limits under the owner Settings revision. On explicit application, the enrolled controller can change the installation's secondary ceilings through the local control socket. The broker compares its own revision and stores the policy in the independently protected checkpoint. The controller cannot grant itself additional lifetime funds through this operation.

Under the existing installation lock, account for worst-case reservations against the pinned ledger and retained approvals. Count calendar days and months in UTC. A task is a workflow run within an exact repository scope. The strictest applicable ceiling governs dispatch. OpenAI is the only metered route today. A new provider must attribute reservations before sharing the pool. The initial limits are suggestions and require operator action. Refuse new managed paid launches if configured limits cannot be confirmed. [Operator instructions](../operator-console.md#funding--budget)

## Alternatives

Separate ledgers duplicate spending state and require cross-store reconciliation. Browser-only checks cannot serialize concurrent requests. Invoice totals arrive too late to bound a pending call.

## Consequences

The enrolled controller is trusted to edit secondary limits within independently approved grants and the lifetime cap. Policy changes do not retroactively recall dispatched work. Older installations without a policy retain their prior behavior. Strict older readers may refuse saved policies or the new checkpoint. Keep a compatible reader available and preserve Settings, ledger and guard as a unit. Never roll spending records back to remove an applied policy.

## Evidence and revisit conditions

[Broker tests](../../internal/brokerpolicy/budget_test.go) cover calendar boundaries, shared limits, concurrent dispatch and reopening an existing funded pool. [Settings tests](../../internal/providerconfig/budget_test.go) cover scoped persistence, invalid limits and repair holds. Revisit before admitting a second metered provider, funding repair lineages spanning workflow runs or introducing account-level billing reconciliation.
