# ADR-0020: Retire a disposable publication trial after journal loss

Status: Accepted
Date: 2026-12-09
Decision authority: Joel Nelson, maintainer, authorized a separate trial on the original disposable pair, with preserved history and a fresh candidate branch prefix.

## Context

The first two-repository GitHub trial left drafts, protected merges, and later
branch pushes that can be observed independently. The first publisher journal
and its witness could not be recovered. The later journal covers only the
later branch writes. GitHub's records establish the observed effects and leave
the original reservation history unverified.

## Decision

Keep the existing continuity requirement for recovering or retrying an old
publication attempt. For F09 qualification on disposable targets, allow a
maintainer to retire an old trial and start a separate trial on the same
numeric repository IDs. Record the missing evidence explicitly. Preserve
all historical records, refs, PRs, and existing branch protection.

Before changing a base, stop old publishers and prove old authorization
windows and potentially issued App tokens have expired or been revoked.
Account for visible historical effects and finish every active or uncertain
write and draft repair. Freeze creation of candidate refs outside one new,
never-used trial prefix using a remote rule with no publisher bypass. Keep
all candidate refs immutable. Record the base, ref inventory, rules, and App
scope before and after the cutover. Keep publication stopped if any old
activity or ownership of the relevant refs is uncertain.

Use a separate, verified installation with an empty journal and witness,
fresh enrollments, verification, and exact approvals. Integrate the pinned
fixture workflow through protected review before enrolling new candidate
bases. Retain branch and draft receipts independently and record the
GitHub workflow event and action. Leave the old trial's qualification
incomplete wherever evidence was lost.

## Alternatives

A new disposable pair provides independent repository identities and
remains available when retirement cannot be verified. Reusing an old
reservation key risks repeating a write whose outcome is uncertain.
Reconstructing reservations from GitHub observations would remove facts
about what the original publisher was authorized to attempt.

## Consequences

Retirement adds an explicit repository policy change and review. It uses
the existing publisher, GitHub rules, and local journal format. It grants
no replay of an old effect, no bypass for the App, and no new production
recovery mode.

## Evidence and revisit conditions

[Publication runbook](../github-draft-observation.md#retire-a-disposable-trial-and-reuse-its-repositories) · [F09](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/50) · [Durable reservation](0016-reserve-one-draft-attempt.md)

Qualification requires live readback of the active restrictions, exact
published refs, draft identity, and both workflow events on each repository.
The [December 9 trial](../github-draft-observation.md#december-9-two-repository-publication-trial)
records the fresh publication and workflow readback. If policy cannot isolate
a new prefix without bypassing protection, stop at local handoff.
