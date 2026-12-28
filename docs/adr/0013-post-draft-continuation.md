# ADR-0013: One owner-authorized repair after draft feedback

Status: Accepted
Date: 2026-12-03
Decision authority: Joel Nelson approved this design and its implementation on 2026-12-03.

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

The original operator and Temporal trial verified that a completed delivery rejects a new decision. Its retained Git bundle restored the reviewed candidate and its base independently. Revisit this decision if a project needs wider scope or additional builds. [F18 delivery and repair](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/40) · [Installation ownership](0012-installation-writable-repository-ownership.md)

The disposable `TestColdDraftRepairRestore` check uses real Temporal, Git bundles and the owner socket with synthetic feedback and delivery activities. Across two server restarts it counted two children and one build per child, restored each completed handoff, and refused successor recovery when the original bundle or private owner approval was missing. The new workflow code replayed all three captured histories. Protected main at `ad7468e0` replayed the original child and rejected the repaired admission and corrective child. Six ordinary histories, covering pending review, completed handoff and admission with and without clarification, passed in each direction. Use the [release procedure](../fixture.md#switch-the-installed-release) to check a rollback target before restarting pollers.

```sh
capture="$(mktemp -d)"
FACTORY_TEST_DELIVERY_REPLAY_CAPTURE="$capture" \
  go test -tags integration -count=1 -run '^TestColdDraftRepairRestore$' ./test/integration
FACTORY_TEST_DRAFT_REPAIR_REPLAY_INPUT="$capture/TestColdDraftRepairRestore" \
  go test -tags integration -count=1 -run '^TestReplayDraftRepairHistories$' ./test/integration
```

For a cross-version check, run the second command against the proposed rollback source with the same replay test driver. The driver reads saved events without starting a poller.
