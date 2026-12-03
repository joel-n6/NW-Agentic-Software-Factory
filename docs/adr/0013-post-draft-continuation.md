# ADR-0013: One owner-authorized repair after draft feedback

Status: Proposed
Date: 2026-12-03
Decision authority: Pending maintainer review

## Context

The delivery child closes after a reviewed Git bundle handoff. CI or a reviewer can identify a defect in that exact candidate later. The draft observer can attribute feedback to the candidate. Replaying the original submission returns the completed handoff. A new ordinary submission starts from the enrollment's base. Neither operation gives the builder the reviewed draft as its Git parent. [Delivery workflow](../delivery-fixture.md) · [Draft feedback](../github-draft-observation.md)

## Decision

Let the installation owner authorize one corrective child through the existing local socket. Keep the original enrollment, epoch, task, allowed paths, checks and model policy. Apply the existing two-build limit across both children. Only a handoff on the first build leaves a build available. A successor is terminal for that lineage.

Have the existing admission workflow reserve the successor once per original child run. Bind its input to the verified handoff, draft and head, one attributable failed code check or change-request review, and the owner's bounded correction. The controller rereads the original history, bundle and current feedback. Duplicate identical requests return the same child. Conflicting input, expired enrollment, uncertain publication, or stale feedback requires reconciliation before further work.

Start the successor from the verified draft commit and make that commit the new candidate's sole parent. Retain the original base for scope and verification. Require a fresh launch plan, spend grant where applicable, independent checks and owner review. Any subsequent GitHub write needs its own publication authority. Only the operator's approved correction enters the prompt.

## Alternatives

A new ordinary task can address a different requirement, but it loses the connection to this draft and resets the attempt allowance. A new enrollment at the candidate commit would also change the repository claim to solve a same-task repair. Reopening a completed child would discard the terminal handoff boundary that operators already rely on.

## Consequences

Admission, candidate preparation, the verifier and cold restore must distinguish the enrolled base from the immediate Git parent. Ship the owner command when all four can read and verify that relationship. Preserve existing serialized histories and qualify upgrade and rollback before activation.

On disposable repositories, exercise changed heads and checks, damaged bundles, an exhausted allowance, concurrent owner requests, a lost reply, and restart after reservation. Verify that the original handoff remains readable, the successor uses one fresh grant, the new candidate descends from the original draft, and an independent restore recovers both histories and bundles.

## Evidence and revisit conditions

The existing operator and Temporal run reproduced the closed-child refusal. The retained Git bundle restored the original candidate and its base ancestry independently. Implementing a continuation would change the accepted input and permission boundary. Revisit the proposal if the public issue requires wider scope or additional builds. [F18 delivery and repair](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/40) · [Installation ownership](0012-installation-writable-repository-ownership.md)
