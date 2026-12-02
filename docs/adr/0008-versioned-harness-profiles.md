# ADR-0008: Versioned harness profiles and two skill scopes

Status: Accepted
Date: 2026-12-01
Decision authority: Maintainer-delegated architecture finalization on 2026-12-01; see ADR-0010. The first compiler and its trusted fixture are described in the [native profile runbook](../native-profiles.md).

## Context

Engineers should be able to switch qualified harnesses without recreating project context and tool settings. Native skill discovery, hooks, plugins, permissions and configuration precedence differ. Silently synchronizing every installed extension would obscure trust and behavior.

## Decision

Resolve a reviewed profile from factory-owned and enrolled target-repository skill packs, pinned by source revision and content digest. Namespace names and reject accidental collisions. Factory policy is the capability ceiling; project procedures cannot self-grant privileges. Generate native configuration in an isolated worker environment through a thin adapter, and record the effective profile and capability receipt in run evidence. Reject unsupported required features. Suppress unreviewed repository/system configuration, auto-discovered skills and startup hooks before process start or credential exposure; an isolated home alone is insufficient.

Apply normal profile changes and rollbacks to future launches, with a canary. Handle emergency credential/policy revocation explicitly for active work. Do not change historical run inputs or overwrite personal harness installations. Package distribution may reuse Agent Skills and optionally APM; qualification includes this repository's Git object format. F04/F21 establish the first managed profile, F12 proves a second harness, and F24 proves shared rollout behavior.

## Alternatives

Copying one harness's native settings everywhere would create false portability and precedence conflicts. A universally writable skill directory would let unreviewed project edits govern their own execution. A custom coding harness would expand scope unnecessarily. Manually managed direct profiles remain usable but cannot claim the managed profile's guarantees.

## Consequences

The factory maintains small native configuration adapters and a capability matrix. Skills may be portable while plugins or permission controls are not. Model/MCP route compatibility is tested separately from installation success. Context queries begin over cited Git metadata and optionally Backstage relations; this decision does not add a graph database or a new source of authority.

## Evidence and revisit conditions

[ADR-0010](0010-lean-release-and-community-planning.md) records the finalization authority and release boundary. Acceptance selects the design; it does not claim implementation or qualification.

See [Agent Skills](https://agentskills.io/specification), [APM targets](https://microsoft.github.io/apm/reference/targets-matrix/), [the evaluation](../gateway-evaluation.md), and [the package plan](../repository-structure.md). Revisit when a supported harness changes precedence or required capabilities, a pack cannot be pinned reproducibly, or shared-profile tests expose drift. An adapter should fail visibly until its supported tuple is requalified.
