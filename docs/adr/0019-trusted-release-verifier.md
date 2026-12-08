# ADR-0019: Trust the reviewed native release verifier

Status: Accepted
Date: 2026-12-08
Decision authority: Joel Nelson, project owner, during PR #104 hardening

## Context

Manual release-candidate verification passes a scoped GitHub token to a copied,
digest-pinned `gh` executable. The factory bounds execution and output, stops
its process group on cancellation and after completion, and withholds a receipt
when that group's shutdown is unconfirmed. A native executable can start a
helper in another process group, so process-group cleanup cannot prove that
every descendant has stopped.

## Decision

Treat the independently reviewed, native GitHub CLI executable as trusted for
this manual verifier. Reject launcher scripts. Bind the receipt to the exact
copied CLI digest and the selected workflow attempt. Keep the existing bounded
group shutdown and fail-closed uncertainty checks. Do not describe them as
containment of a deliberately detached helper. The operator supplies a
short-lived, narrowly scoped token from a trusted source and revokes or lets
it expire after verification.

## Alternatives

OS-level descendant containment could make helper escape a separate
qualification gate, but macOS and Linux need different mechanisms and tests.
Deferring the custom verifier leaves the signed workflow and documented manual
GitHub CLI verification available. The owner chose the trusted native-CLI
boundary for this manual verifier rather than either larger change now.

## Consequences

The receipt proves the pinned verifier output and candidate bindings, assuming
the reviewed CLI behaves as trusted. It does not prove that a malicious or
unexpected detached descendant stopped. Operators who cannot make that trust
decision must not use this command or its receipt. The factory still reports
unknown when the tracked process group or staging cleanup is unconfirmed.

## Evidence and revisit conditions

PR #104 implements the verifier and its process, input, and attempt checks;
[the operator procedure](../release-candidate-attestations.md) states the
trust and token handling requirements. Revisit this decision before accepting
unreviewed verifier executables, unattended verifier credentials, or a release
policy that requires proof of all descendants across process groups.
