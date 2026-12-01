# ADR-0003: Task ownership and optional integrations

Status: Proposed
Date: 2026-12-01
Decision authority: Pending maintainer acceptance and adapter qualification

## Context

The owner's setup uses Beads, Dolt, and GitHub, with optional Linear. A public project must allow adoption without those planning services and must not create competing task authorities through bidirectional status synchronization.

## Decision

Admit native manifests through Temporal for the standalone fixture. For Beads-backed projects, Beads owns task identity, dependencies, readiness, claim, and completion, with Dolt as its backing store. Temporal owns execution history. GitHub owns source and PR/check state. Linear is an optional planning projection. Git-backed role/context manifests work without Backstage. Use supported, pinned adapter operations; do not write directly into Beads' Dolt internals.

## Alternatives

Making Linear or a portal mandatory would exclude offline and minimal installations. Mirroring every status both ways would make concurrent edits and claim authority ambiguous. Replacing Dolt with the workflow store would discard an existing useful component and conflate task and run history.

## Consequences

The controller must reconcile cross-system intents and outcomes. Beads and GitHub do not provide a shared transaction. A publication hold only serializes factory-mediated mutations; unsafe foreign-write configurations must disable unattended promotion. Each integration has independent version and topology qualifications.

## Evidence and revisit conditions

See the [ownership and recovery contracts](../architecture.md), [upstream component references](../component-decisions.md), and F06/F07/F09/F10/F15 in the [plan](../implementation-plan.md). Revisit a source adapter if its actual supported conditional operations cannot protect ownership. An alternative task adapter may be added without weakening the common contract.
