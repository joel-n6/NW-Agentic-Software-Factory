# ADR-0019: Pin manual comparison inputs before recording

Status: Proposed
Date: 2026-12-08
Decision authority: Pending maintainer review

## Context

The comparison, now part of F16, sets factory delivery beside a manually operated agent on the same
public task. A run log can identify an assignment by name while leaving the
underlying task or starting checkout ambiguous. Both arms need to start from
one independently reviewed input, and reviewers need to recover that input
when interpreting accepted and unsuccessful results.

## Decision

Use version 2 study records for new comparisons. Retain the exact reviewed
task manifests, assigned arm order, base revisions and sealed bundle digests
before either arm starts. Store the study digest independently of the study
directory and require it when staging inputs, recording new sessions and
reporting results. Keep evaluator-only checks separate from both arms until
they finish. Stage each arm from the pinned public Git bundle in its own
checkout after verifying the bundle and applying the fixture resource limits.

Record outcome and active human intervals with the existing clock. Verify
candidate and handoff evidence independently. Retain the original results
when reporting failed, blocked, exhausted and abandoned assignments. Treat
missing time and accounting as unknown.

## Alternatives

A mutable plan and a shared working directory require fewer preparation
steps. They also make it harder to detect edits between arms or reproduce the
starting bytes. Recording only the commit identifies Git history, while the
sealed bundle and worktree checks bind the actual input staged for each arm.
An external experiment service could store these inputs, with additional
installation and recovery requirements for a small local study.

## Consequences

The evaluator owns the independent pin and keeps the exact public inputs.
Staging is limited to the disposable fixture profile in the comparison
runbook. Version 1 records remain readable through explicit historical opt-in
and retain their original evidence scope. Existing observations cannot gain
preregistration evidence after the fact. The reporter distinguishes the two
formats so a historical result keeps its original interpretation.

## Evidence and revisit conditions

The [comparison protocol](../manual-comparison.md) describes how to
freeze the exact assignment, stage both arms, record observations and compare
outcomes. Local tests cover changed and missing pins, independent checkouts,
stale or incompatible bundle input, and historical readback. Live comparison
qualification still requires eligible public tasks and measured results from
both arms. Revisit the storage design if several evaluators need to share
preregistration records and local verification becomes impractical.
