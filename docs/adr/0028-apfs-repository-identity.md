# ADR-0028: Preserve Git directory identity across APFS remounts

Status: Proposed
Date: 2026-12-13
Decision authority: Pending maintainer review

## Context

[ADR-0012](0012-installation-writable-repository-ownership.md) assigns one writable owner per Git common directory. A macOS remount can change the device number of an unchanged directory. An expired test enrollment then failed the ownership check even for a status lookup.

## Decision

For new APFS claims, hash the volume UUID, inode and birth time from one opened directory, using a Git-specific domain. Retain the observed device number for diagnostics. Require the stable identity, canonical path, inode, scope, epoch, enrollment digest and namespace on replay. Reject an incomplete APFS measurement. Keep device and inode matching on other filesystems.

Existing claims lack a volume pin. Require their original device and inode. Never automatically infer ownership from a path and inode after a mismatch. Keep ambiguous legacy aliases reserved. This does not renew enrollment, migrate a pool or change the [broker identity](0024-stable-broker-identity.md).

## Alternatives

Refreshing every device number would silently accept an unverified volume replacement. The broker's existing cgo reader cannot be linked into the cgo-disabled distribution. The Darwin implementation uses the descriptor attribute syscall with the x/sys attribute layout.

## Consequences

Older readers reject the new field. Before a downgrade preserve the current state and reconcile outstanding effects. Restore only a consistent older installation and state together, or continue using a compatible reader. Never strip the field or replace the registry witness. For a mismatched historical enrollment, use offline evidence from a verified snapshot and retain the original database. Starting a server may process expired retention timers.

## Evidence and revisit conditions

A disposable APFS image was remounted at the same path after a second image occupied the original device number. A cgo-disabled probe accepted the same directory across two processes and rejected a replacement. This covers remounts on one Mac. After the host reboot the same probe matched the pre-boot claim on a disposable image copy with a changed device number and refused a replacement. This did not exercise an installed release across reboot. Cloned-volume continuity, intentional relocation and legacy migration need separate evidence. See [F26](../repository-isolation.md#installation-wide-ownership).
