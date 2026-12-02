# ADR-0004: Interchangeable workers and separate publication authority

Status: Accepted
Date: 2026-12-01
Decision authority: Maintainer-delegated architecture finalization on 2026-12-01; see ADR-0010. Implementation and qualification remain pending.

## Context

Models and coding harnesses change quickly. A capable worker can still produce incorrect code, misleading summaries, or uncontrolled subprocesses. A review of one revision cannot justify publishing a different revision.

## Decision

Bind roles to qualified model/harness adapters behind a common launch, receipt, cancellation, and artifact contract. Keep controller policy, credentials, and external publication separate from worker prompts. Embed OPA evaluation in the Go controller with code-enforced permissions. Build and independently verify/review the exact candidate, repeat affected checks after repair, and reconcile external effects. Distinguish permission to publish a draft from permission to merge. The v0.1 alpha ends at candidate handoff or draft PR; humans mark ready and merge. Later automatic promotion follows separately qualified policy. Human participation follows the action's governing condition; bounded routine work can be preauthorized.

## Alternatives

A universal prompt or shared unrestricted shell is easy to start but does not enforce capabilities. One provider's agent SDK as the factory core would tie orchestration to its semantics. Requiring a human for every action would defeat the intended autonomy while still leaving process and reconciliation defects unresolved.

## Consequences

Adapters require conformance tests for the exact harness/model/OS tuple. Native CLI parity is not assumed, and ACP is an optional route to qualify. More models do not imply independent evidence when they share a flawed basis. The publisher must check current claim, policy, head, required checks, and any reserved decision; base-sensitive gates require target-side enforcement through the merge effect, and workers receive no publisher or task-closure credentials.

## Evidence and revisit conditions

[ADR-0010](0010-lean-release-and-community-planning.md) records the finalization authority and release boundary. Acceptance selects the design; it does not claim implementation or qualification.

See [OPA documentation](https://www.openpolicyagent.org/docs), [the architecture](../architecture.md), and F03/F05/F08/F18/F19/F09/F10/F14 in the [plan](../implementation-plan.md). Revisit isolation or adapters when escape, cancellation, protocol, or usage tests fail. Provider availability never justifies weaker authority boundaries.

## First worker increment

The [offline F03 fixture](../worker-fixture.md) implements a bounded supervisor beneath workflow orchestration. A private host journal reserves one immutable launch per scoped run step; the dedicated guest records intent and fences restart before confirming that its systemd unit and cgroup are absent. Unknown outcomes retain the reservation. This journal records local process evidence and does not replace Temporal's run authority. The standalone diagnostic uses synthetic run identities until the workflow adapter is qualified. Changing or restoring either journal requires separate recovery qualification. Live harness access, capability policy, publication, and concurrent candidate isolation retain their own gates. [ADR-0011](0011-gateway-first-live-qualification.md) defines F03 as the keyless prerequisite, F22 as the first live route, and F30 as a separate direct qualification.
