# ADR-0016: Reserve a draft creation attempt in installation state

Status: Accepted
Date: 2026-12-03
Decision authority: Joel Nelson, maintainer, accepted the staged draft reservation by merging [PR #90](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/90) on 2026-12-03.

## Context

The delivery workflow returns a verified Git bundle. An optional GitHub App
can open a draft after an operator stages the reviewed candidate in a
disposable public repository. GitHub's create API names the head and base
branches. The response can disappear after GitHub has created a draft. A
fresh request from another process or a reenrollment must preserve the
original attempt's hold. [Worker and publication boundaries](0004-worker-and-publication-boundaries.md)
· [F09 publication qualification](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/50)

## Decision

Have the installation owner approve one verified handoff for one staged
branch. Bind the approval to the installation, exact completed child, handoff
evidence digest, intent bytes and App scope. The reviewed target uses the
same public repository for both refs, with protected `main` and a candidate
under `factory-fixture/**`. Require active rules that prevent head updates
and deletion. The owner establishes effective Actions safety and control of
both refs and their rules through dispatch and readback.

Verify the exact target, workflow bytes, App identity and token scope.
Immediately before the draft request, append a reservation to a private
publication journal under the existing installation ownership lock. Use a
separate digest witness for that journal. Key each reservation by numeric
GitHub repository ID and full head branch. Once the reservation is
durable, a process may send one create request. Every later attempt for that
key must use readback of the original intent. GitHub review and merge remain
under the protected approval process. [Repository ownership](0012-installation-writable-repository-ownership.md)
· [Operator procedure](../github-draft-observation.md#create-one-draft-from-an-operator-staged-candidate)

## Alternatives

A read for an existing PR helps recover a result when it is visible. An
empty list can follow a successful request whose effects are still uncertain,
and two processes can observe the same empty list. The publication journal
uses the installation's established lock and writer lineage. Keeping it
in its own files preserves the ownership registry format for rollback.
A separate service or publication workflow would need its own recovery and
still need to reconcile GitHub.

## Consequences

A timeout, crash, denied write or elapsed dispatch window can leave a
reservation with no visible draft. Reconciliation can confirm the exact
created draft. It never frees the reservation. Retain the approved documents,
journal and witness. The factory detects a partial restore. A coherent
rollback of both files requires comparison with independently retained
state. Suspend draft writes after a restore gap until the operator has
reconciled the target and established journal continuity.

This single-host profile permits up to 64 reserved heads per installation.
A new installation creates the private journal and witness. Upgrading an
existing installation keeps ordinary operations available. Publication on
that installation requires a journal with verified lineage. Earlier
releases preserve the journal files through binary rollback and continue
to use the original ownership registry for ordinary operations.
[Recovery set](../postgres-recovery.md#keep-a-complete-recovery-set)

## Evidence and revisit conditions

Local adapter and journal fixtures exercise one scoped draft write, lost
responses, reconciliation and refusal to reserve the same head twice.
Live qualification still requires an installed App, both disposable targets,
the branch effect and actual push and PR workflow receipts. Revisit the
reservation witness and ownership protocol before enabling multi-host
publication, head updates or broader target profiles.
