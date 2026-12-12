# ADR-0023: Release the alpha without a manual-work comparison

Status: Accepted
Date: 2026-12-11
Decision authority: Joel Nelson, project owner, directed that the comparison be dropped from the alpha on 2026-12-11

## Context

[ADR-0010](0010-lean-release-and-community-planning.md) made basic outcome
measurements an alpha release requirement and placed a comparison with manual
single-agent work in F11. Three comparison studies were prepared for the signed
`bbb5363` candidate. None produced a usable pair of runs. The operator found
the terminal-based test script confusing and unpleasant to use. The script is
separate from the factory's own interfaces. The
[recorded attempts](../manual-comparison.md#attempts-on-december-11-2026)
describe what happened.

## Decision

Remove the manual-work comparison from the F11 alpha requirements and make it
part of F16. Every other F11 requirement stays in place. Release notes and
documentation for the alpha must say that the comparison was not completed.
They must not claim that the factory is faster, cheaper, or better than
working by hand.

## Alternatives

Keeping the requirement would hold the release until an operator completed
four runs through an interface they had rejected. Counting the single failed
manual run as a factory win would misstate the evidence, because its prompt
asked for an unrelated program and no factory run was started.

## Consequences

The alpha can show that the factory completes and verifies a bounded task. It
provides no evidence about operator effort or relative quality. The
effectiveness question raised in the
[architecture review](../architecture-review.md) stays open until F16 answers
it. F16 needs a simpler way for an operator to take part before it collects
new runs.

## Evidence and revisit conditions

The [comparison record](../manual-comparison.md) keeps the failed and stopped
attempts. Revisit this decision before any release claims an advantage over
manual work, or before adding profiles on the assumption that the factory
saves effort.
