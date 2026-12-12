# ADR-0024: Stable macOS broker directory identity

Status: Accepted
Date: 2026-12-12
Decision authority: Joel Nelson approved ADR-0024 after reviewing the funded reboot failure for #9.

## Context

[Issue #9](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/9) requires a funded broker to survive a reboot with the original spending records. In a disposable macOS 26.6.2 guest the existing device number changed while file contents and directory numbers stayed fixed. The broker correctly refused the mismatched checkpoint. An unfunded reboot cannot exercise this failure.

## Decision

For dedicated macOS broker installations on APFS, bind the state, independent guard and closed-launches directories to versioned hashes of volume UUID, directory file ID and creation time including nanoseconds. Read attributes from the opened directory. Fail closed on unsupported volumes or incomplete identity. Preserve other platforms and task funding formats.

For upgrades with existing funding, capture an administrator-owned, installation-specific mapping while the service is stopped and the old identities still verify. Bind each original pin to the corresponding new identity, the enrolled controller, vault, installation and spending pool. Publish atomically under the existing upgrade marker. An interrupted upgrade may resume only the identical verified plan. Require the complete mapping for a legacy funded installation after migration. Never fall back to device numbers after migration.

Keep the existing budget, ledger, grants, claims, closures, revocations and independent guard. Verify the original checkpoint before migration and recheck all existing authority on every launch and reservation. Refuse an already mismatched legacy installation until separately reconciled. A matching inode alone cannot authorize migration.

## Alternatives

Device numbers vary between boots. Accepting a path or inode alone loses volume identity. Reinitializing or copying the pool risks duplicating spending authority. Updating multiple independently protected mutable records would require a more complex recovery transaction.

## Consequences

The System installer implements this mapping. Follow the [broker runbook](../credential-broker.md#upgrade-an-older-system-broker) before moving a legacy pool. The [funded trials](../alpha-2.md#funded-system-broker-reboot) cover a fresh installation and an upgrade on APFS.

The mapping joins the protected installation backup. Disk replacement, volume cloning and whole-host rollback require explicit reconciliation. Keep the launch service disabled through incomplete migration. Do not infer authority from a guessed previous device number.

## Evidence and revisit conditions

A separate guest reboot changed the APFS device number while the descriptor-derived tuple stayed identical on state and guard. This establishes feasibility only. Require fresh and legacy funded reboot tests, nonempty reservations, unchanged limits, interrupted migration recovery and rejection of copied directories, stale checkpoints and altered mappings. Revisit for other filesystems and hosts.
