# ADR-0027: Opt into signed-in GitHub CLI reads for review decisions

Status: Proposed
Date: 2026-12-12
Decision authority: Maintainer review for [#14](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/14)

## Context

The first hosted plan verified on a disposable repository. Repeated public API reads then exhausted GitHub's anonymous quota before publication. Planning, reserving and reconciling a check depend on fresh state.

## Decision

Allow the operator to select a reviewed native GitHub CLI by absolute path and digest for a single review command. Stage it using the [existing verifier mechanism](0021-trusted-release-verifier.md). Use its own signed-in account for REST GET requests under the configured public repository. For a late summary update, also allow a fixed GraphQL query over POST for the Connector comment identified by that public timeline. Verify the returned node, URL, author and complete edit chain against the timeline. No mutations or caller-provided queries are allowed. Retain the existing API parser, identity checks and completeness rules for each operation. Leave all App authority and branch policies unchanged.

## Alternatives

Waiting for separate quota windows preserves the original path. Caching decisions across writes would sacrifice freshness. Reusing the writing App as the general reader would couple observation to publication.

## Consequences

The operator trusts the reviewed CLI, account configuration, normal GitHub redirect handling and OS credential store. The CLI can have wider account permissions than the factory uses. The explicit command uses a private working directory and constrained environment. It does not read a token from the shell, ask the CLI for a token or give it the App input. A failed read stops the operation. Per-call staging and multiple child processes cost time. Interactive login and nonstandard configuration locations are outside this mode.

## Evidence and revisit conditions

See the [operator guide](../github-draft-observation.md#signed-in-review-reads). The disposable trial requires an identical check plan across transports and independent verification after each write. Revisit if signed-in API access through a narrower identity is available or staging costs affect reliability.
