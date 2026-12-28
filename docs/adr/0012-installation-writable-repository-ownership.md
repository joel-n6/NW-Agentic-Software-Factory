# ADR-0012: Installation-wide writable repository ownership

Status: Accepted
Date: 2026-12-02
Decision authority: Joel Nelson approved one installation-wide ownership registry for the single-host alpha on December 2, 2026.

## Context

[ADR-0009](0009-isolated-repositories-and-factory-first.md) calls for one writable owner for each target in an installation. The native fixture pins a checkout and commit per enrollment. Its bootstrap evidence and Temporal workflow IDs are scoped to that enrollment. The original fixture allowed two reviewed configurations with distinct scopes and evidence roots to enroll the same local Git common directory. Workers keep candidate writes in private attempt workspaces. The optional Beads/Dolt profile reads only, and the fixture has no external publication or tracker-write entry point.

## Decision

Have the trusted installer select one private ownership registry for the installation before enabling writable target access. Every writable enrollment and effect must use that same installation binding. The task manifest, enrollment and candidate must have no way to select a different registry. An installation may use several project and evidence roots.

For a supported local writable Git target, measure the resolved common directory and filesystem identity. Linked worktrees and path aliases to the same common directory share a claim. Reserve that identity to its reviewed scope durably before dispatch. Replay an exact registration by looking up the original claim. Reject a competing scope before creating any new workflow or candidate. Require operator reconciliation for replacement, relocation or reassignment. Missing or mismatched registry state blocks new writable work and must be reconciled from installation recovery evidence.

External writes require their own verified resource identity and authority at the effect boundary. F07 must verify the writable Beads store/project binding. F09 must verify the authenticated GitHub repository identity and approved refs. A Git URL alone cannot establish ownership. Local evidence-only fixtures and read-only Beads inspection can continue without a writable registry.

## Alternatives

A registry under each evidence root misses conflicts across project roots. A namespace-wide claim can serialize concurrent admission, but requires a trusted installation-to-namespace binding and a recovery design that survives workflow retention. A private single-host registry fits the current deployment shape and needs no new service.

## Consequences

The installer and all writable entry points need the same trusted configuration. Recovery must retain the registry along with the installation identity and existing lineage. A failed or unknown reservation stays occupied until reconciled. The registry itself confers no remote authority.

## Evidence and revisit conditions

Before installation-wide ownership, two independent CLI processes enrolled a synthetic checkout and a symlink to that checkout under separate project scopes and separate evidence roots. Both receipts were active. Exact replays returned their original run IDs after restarting the disposable Temporal server. The source Git head and worktree stayed unchanged. This demonstrated the ownership gap tracked in [F26](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/47).

The installed regression raced linked worktrees. One owner enrolled, the competing scope received a conflict before dispatch, and replay returned the original run after restart. Independent Git stores with the same history enrolled separately. Missing registry state or a registry that disagrees with the retained witness blocks further admission. Revisit the storage choice if a later supported deployment runs multiple trusted controller hosts. [Repository isolation](../repository-isolation.md) · [Implementation plan](../implementation-plan.md)
