# ADR-0010: A bounded first release and public community planning

Status: Accepted
Date: 2026-12-01
Decision authority: Joel Nelson's direction to finalize the architecture and implementation plan after the completeness, bloat and publication reviews

[ADR-0023](0023-defer-manual-comparison.md) replaces this record's requirement for a
manual-work comparison in F11. The rest of this decision still applies.

## Context

The initial specification covered the desired capabilities, but its dependency graph made a native release wait for Beads claims, automatic merge and distributed quota work. The public project also needs a contribution path that does not require a private planning service. The [architecture review](../architecture-review.md) identified these couplings and missing operator, verification and feedback journeys.

## Decision

Accept ADR-0002 through ADR-0005 and ADR-0007/0008 as implementation directions, with runtime qualification still pending. Use one Go module, a Go controller and CLI, Temporal with PostgreSQL for persistent operation, embedded OPA and local evidence files. The first host target is macOS arm64 with isolated Lima Linux guests. Pin actual versions and supported configuration during implementation. The local development server is an evaluation profile; persistent operation needs its own restore evidence.

The v0.1 alpha admits native task manifests, supervises isolated execution, verifies and independently reviews exact candidates, handles bounded repair and operator intervention, and exports a reviewed Git bundle or publishes a scoped GitHub draft. Humans mark drafts ready and merge through protected GitHub review. Alpha does not autonomously merge, close an external task, or activate its own release. Install/readiness checks, concurrent repository isolation, cancellation/recovery and basic outcome measurements are release requirements.

Qualify Codex CLI with an explicit API-key route first and Claude Code on the same host before beta. [ADR-0011](0011-gateway-first-live-qualification.md) plans a spend-enforcing model gateway first and allows a separately qualified direct route to meet the same live-route requirement. These targets remain subject to qualification. Each tuple must prove configuration loading, scoped credentials, tool isolation, cancellation and evidence. Provider selection stays behind adapters. Gemini and xAI qualification does not depend on a remote fleet; ACP is a separate extension. Automatic model decomposition is deferred while operator-defined tasks suffice.

Keep Beads with Dolt as the first optional external task source. Keep model and MCP routes independent and enforce their settings when selected. F22 qualifies the first live model route. MCP and shared gateway rollout retain their separate gates. Qualify unattended merge/task closure, shared quotas, remote hosts and each team/research profile separately. Do not erase their failure safeguards merely to remove a first-release dependency.

Use GitHub Issues for the factory's public planning and contribution surface. The versioned backlog retains portable F-keys, scopes, acceptance and dependencies. Approved issues enter execution as native manifests or Beads with source references and one task owner. No automated GitHub intake or two-way tracker sync is needed for alpha. Linear remains optional and private installation mappings stay outside the public project. Choosing this public workflow does not authorize copying private tracker content.

The factory remains its first real target. F27 requires a meaningful code/test task produced by a qualified live harness, independent review and protected merge, then an artifact from that same merged revision, separate activation, compatible upgrade/rollback and post-activation smoke. Establish required checks and a publisher without merge bypass before enrollment. Only then can Cruuvo enter its first real run. Disposable public/synthetic qualification repositories do not change that order.

## Alternatives

Completing every adapter, gateway and automatic promotion feature before a usable release would postpone evidence that the factory saves effort. Removing durable recovery, isolation or independent checks would weaken its central claim. A private planning service as the community default would add unnecessary access requirements. A second database, orchestration engine, custom coding harness, portal or graph store would add work without resolving the first release's gaps.

## Consequences

F11 is the alpha qualification gate; F27 is the separate real-target adoption gate. F12 establishes the second harness/provider on the same host; F14 establishes the four-family claim. Phase numbers group work and do not make every optional item a prerequisite. F28 separates ACP from F12; F29 separates Backstage from F15's Linear connector. The plan keeps stable keys and records scope changes.

A draft/handoff outcome is useful but does not complete the source task. Beads claims and external effects retain their own reconciliation rules whenever selected. No runtime capability, protected repository configuration or support matrix is established by this ADR. The first implementation work remains F01/F02.

## Evidence and revisit conditions

See the [accepted architecture](../architecture.md), [implementation plan and dependency graph](../implementation-plan.md), and R1–R7 in the [architecture review](../architecture-review.md). F01/F02 measure Temporal setup, resource use and recovery; replace it only if a simpler approach satisfies the same failure tests at lower measured operating cost. F11 compares a small public task set with manual single-agent use, recording rework, operator time and observed or unknown cost. If the factory adds effort without improving accepted outcomes, simplify before adding profiles. New supported hosts, provider routes and automated effects require their own qualification evidence rather than a silent scope expansion.
