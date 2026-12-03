# ADR-0015: Fund one public task from the operator's aggregate budget

Status: Proposed
Date: 2026-12-03
Decision authority: Pending maintainer review

## Context

The first live gateway trial used one fixed public prompt. An operator-selected
task changes the file, instructions, check and request bytes. A new child pool
for every such request would let each run start with a fresh balance.

## Decision

For the single-host funded profile, reserve the full one-call ceiling in an
owner-controlled parent pool. Reuse the existing locked spending ledger.
Identify the allocation by the exact release, spend enrollment, launch and
physical parent and child directories. The operator reviews one initial task.
The isolated gateway custodian records activation before opening its credential.
The authorizer records the approved callback on the parent debit before the
child can issue a permit. Both records survive a child worker restart.

## Alternatives

A single per-launch pool can bound one call but cannot account for other
launches against the same budget. Charging the aggregate only after the
provider responds leaves uncertain calls unaccounted for. A remote billing
service could serve several hosts and would add an operating dependency to
the single-host installation.

## Consequences

The operator retains one aggregate authority across tasks and keeps the child
state with its run. Restoring a copied child cannot restore spending authority.
Loss of a response can leave a reservation consumed without a billable provider
call. Recover the recorded charge and dispatch evidence before deciding whether
to allocate new funds. A backup of a parent ledger is historical evidence.
Rewinding the authoritative balance requires independent reconciliation of any
later debits or dispatches. This profile has no automatic refund or paid repair.

## Evidence and revisit conditions

The installed exercise runs the builder and gateway in separate guests against
a local TLS upstream. Aggregate and child ledger tests cover races, changed
requests, replacement directories and a rolled-back child file. A real task
on this profile needs its own current tariff, authority and provider result.
Revisit this single-host design for shared budgets across machines, paid repairs
or automated release of reservations. [Gateway qualification](0011-gateway-first-live-qualification.md)
and [funding runbook](../model-gateway-fixture.md#fund-one-operator-selected-luna-task).
