# ADR-0029: Reconcile an independently documented legacy broker remount

Status: Proposed
Date: 2026-12-13
Decision authority: Pending maintainer review

## Context

[ADR-0024](0024-stable-broker-identity.md) requires reconciliation if a legacy funded Mac rebooted before migration. Its original device number may no longer identify the APFS volume. A service restart cannot decide that the original pool and guard are intact.

## Decision

Require independent operator evidence of the prior device and continuous custody of the original volume. With the service disabled and unloaded, verify one supplied device against all three legacy pins, check the entire existing policy under the proposed APFS mapping and bind the checkpoint to the plan. The installer requires the reviewed digest to apply that plan. Keep normal startup and ordinary migration unchanged.

## Alternatives

An automatic retry with different devices cannot establish continuity. Resetting or duplicating funding could spend the same budget twice.

## Consequences

Legacy records lack a volume UUID. Matching directory numbers cannot distinguish a restored or cloned volume. The administrator must establish continuity separately and decline uncertain cases. A failed publication keeps the stopped-service upgrade protocol. The mapping and existing financial records must remain together.

## Evidence and revisit conditions

The [operator procedure](../credential-broker.md#reconcile-a-confirmed-legacy-remount) is limited to one original Mac and one documented prior device. Synthetic tests cover nonempty reservations, wrong devices, changed pins and stale plans. Require separate evidence before extending to disk replacement or other filesystems.
