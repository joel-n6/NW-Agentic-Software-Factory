# ADR-0026: Verify hosted Codex Security receipts for signed decisions

Status: Proposed
Date: 2026-12-12
Decision authority: Maintainer review of the implementation for [#14](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/14)

## Context

A hosted Connector review can finish without reporting finding counts in its summary. A second comment carries the explicit review outcome. A hosted review has no local plugin manifest. The operator needs to know which evidence the factory checked before signing.

## Decision

Offer an explicit hosted source for the security half of a decision on an open, same-repository public PR. Require a matching pair of GitHub-attributed Connector records and one linear history from the expected base. Bind the redacted records to the local operator signature alongside the independently captured code review. Re-read GitHub when verifying. Leave check production, human review, protected rules and merge authority unchanged.

When a rerun moves the completion timestamp, verify the original pair through [signed-in comment history](0027-signed-in-review-reads.md). Require the first completion within one minute of the receipt and a clean current summary. Bind the history digest to the decision. This keeps the original freshness limit and prevents a later edit from substituting for missing evidence.

## Alternatives

Local-only review remains available. A completion badge alone cannot establish an outcome. Converting a hosted comment into a synthetic plugin manifest would misrepresent the source and coverage.

## Consequences

The read path relies on GitHub HTTPS, numeric publisher identities, API availability and a versioned, experimental comment format. It cannot prove what the provider examined internally. The base is inferred from the PR history. The connector does not attest a base or provide a signed raw report. Unavailable, edited or ambiguous evidence can keep a PR on hold. The first implementation deliberately supports a bounded timeline and explicit clean outcomes only. Require local evidence when detailed coverage, exclusions or findings are needed.

## Evidence and revisit conditions

The [operator guide](../github-draft-observation.md#hosted-security-evidence) describes the live checks. The disposable [summary](https://github.com/joel-n6/factory-publish-test-a/pull/7#issuecomment-7664623224) and [receipt](https://github.com/joel-n6/factory-publish-test-a/pull/7#issuecomment-7664636269) illustrate the format. Revisit when the provider offers a stable machine-readable result with explicit base, head and coverage. Production rollout depends on the protected two-revision trial.
