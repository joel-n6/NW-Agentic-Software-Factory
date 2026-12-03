# ADR-0017: Create one new branch from a verified Git bundle

Status: Proposed
Date: 2026-12-03
Decision authority: Pending maintainer review

## Context

The accepted draft path starts with a branch staged by the operator. The
factory can also publish the reviewed candidate itself. This adds a
Contents-write permission and a second external effect whose response can
be lost. The uploaded bytes must retain the exact reviewed Git commit.
[Accepted draft reservation](0016-reserve-one-draft-attempt.md)

## Decision

Require a separate, pinned owner approval for the branch push. Use the
disposable public fixture profile and check its current refs, Git format,
effective Actions policy and expected check producer. Require a protected
base and active rules restricting updates and deletion of the proposed head.
The owner controls both refs and the applicable policy during the approved
dispatch and readback window.

Before a single push, reserve the numeric repository ID and full head name
in the private publication journal. Use the existing ownership lock and
digest witness. Transfer the original objects from a verified temporary
bare repository with a Git lease requiring that the head ref be absent.
Give the App token Contents write only for the selected repository, revoke
it after use and inspect the public refs separately. The receipt keeps Git's
acknowledgment, token cleanup and public observations distinct. A matching
ref does not establish who created it. [Operator procedure](../github-draft-observation.md#publish-the-reviewed-candidate-branch)

## Alternatives

Keep manual staging available through ADR-0016. For automatic staging, a
Git push preserves the original Git serialization and commit identity.
Reconstructing the commit through individual REST calls would require
reproducing that serialization and checking its resulting identity.

## Consequences

A factory-staged head can receive one later draft reservation from the same
enrollment under a separate approval. A head with a prior draft reservation
cannot acquire its first branch reservation. The first branch reservation
upgrades the publication journal to schema 2 and preserves earlier draft
records. The installation allows up to 64 reservations for each effect.

A draft-only executable refuses publication with schema 2 and can still run
ordinary local work using the unchanged ownership registry. Preserve the
journal and witness together during rollback. After uncertain dispatch,
read back the original intent and retain the reservation. [Recovery set](../postgres-recovery.md#keep-a-complete-recovery-set)

## Evidence and revisit conditions

Local checks exercise authenticated Git transfer, rejected ref races, lost
responses and expired dispatch windows, scoped tokens, and preservation of
both reservations after restart. Live qualification still requires push and
draft receipts on both disposable GitHub repositories and the corresponding
Actions run identities. Revisit the journal and target policy before
supporting multiple publisher installations or changes to existing refs.
