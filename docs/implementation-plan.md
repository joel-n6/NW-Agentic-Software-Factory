# Implementation plan

The first deliverable is a runnable fixture, followed by a local alpha that can take one approved task through a reviewed code change. Use the [architecture](architecture.md) for system contracts and the [backlog](backlog.json) for issue scope, dependencies and acceptance criteria. F01/F02 now have a credential-free implementation and an automated recovery fixture; [the runbook](fixture.md) defines its tested scope and limits. F04 adds [pinned roles and local context assembly](context.md). F03 qualifies the [supervised credential-free Codex worker](worker-fixture.md). F22 is the first planned live route and F30 tracks direct access separately. F21 can [prepare and verify a native Codex profile](native-profiles.md) for one launch and exercise it in a disposable guest. F06 provides [read-only Beads/Dolt intake](beads-intake.md). This fixture does not qualify the standalone alpha or factory self-development. F08 connects native admission to the deterministic worker journal and preserves unknown launches for reconciliation. [Live route decision](adr/0011-gateway-first-live-qualification.md)

## Release and adoption gates

| Gate | Required evidence | Scope |
| --- | --- | --- |
| Runnable fixture · F02 | A new operator submits a manifest, restarts the controller mid-run and gets the same result and evidence. Two disposable repositories can use the same local task ID independently. | Deterministic worker, no credentials or external tracker |
| Standalone alpha · F11 | A clean, pinned installation completes a reviewed live task on a disposable public fixture and produces a verifiable Git bundle. Qualify the optional GitHub draft path and run cancellation, restart and restore drills. | One supported macOS arm64 host with a Lima Linux guest, one qualified live route through F22 or F30, local operator control and capacity |
| Factory adoption · F27 | The running factory develops its own repository first, a human merges the verified candidate under protected rules, and the operator activates a compatible artifact from that observed merge revision. | Factory qualification before enrolling Cruuvo |
| Portable beta · F12 | The same delivery and recovery suite passes with two pinned native harness and provider tuples on the supported host. | Codex/OpenAI first, Claude Code/Claude second |
| Extended profiles | Each profile publishes its own supported tuple, failure tests, setup and disable procedures. F14 gates the four-provider claim, F13 gates operation across hosts, and F10 gates unattended promotion and Beads closure. | Opt-in installation, rollout and support independent of the alpha |

The delivery path is F01 → F02 → isolated execution and recovery → F18 → F09 → F11. F11 requires F26 and one passing live route. F22 takes the credential-free supervisor through the first planned live gateway qualification. A passing F30 direct qualification can also meet the route gate. F05 qualifies local policy controls without a live endpoint, so that work can precede F22. Work on roles and context can start after F02. The backlog lists required issues under `dependsOn`. An issue with `requiresOneOf` also requires at least one listed alternative. Direct access, MCP, shared gateway rollout, Beads/Dolt and remote hosts qualify independently. The local Git bundle handoff uses no GitHub credential. F09 still qualifies the optional draft adapter for the F11 release.

## First implementation increment

1. In F01, pin Go and the Temporal development setup, create the CLI entry point and config validation, and add synthetic repository fixtures and CI checks as the code arrives. Use ordinary reviewed development to bootstrap the first executable.
2. In F02, define versioned enrollment, manifest, admission and evidence contracts. Implement the CLI submit, status and evidence path around a deterministic Temporal workflow and fake worker. Exercise duplicate identity, conflict, expired admission, restart and two repositories with colliding local task IDs.
3. Record the run identity, terminal result, artifact hash, measured setup effort and restart evidence from a clean checkout. Hand that fixture to F03 as the compatibility test for the first real worker. The development server is appropriate for this fixture. F11 establishes the persistent Temporal/PostgreSQL profile and its operating cost.

Use public GitHub Issues for community intake. An operator turns an approved issue into a native task manifest or an enrolled Bead with the source URI recorded for traceability. The selected task source owns its execution claim. A public issue, PR comment or Linear update supplies context, never dispatch or merge authority. The [portable backlog](backlog.json) keeps stable issue keys without requiring a tracker.

### Phase 1 — Runnable fixture

- **F01 — Scaffold the standalone repository and development loop.** Establish the development CLI, pinned evaluation environment, two disposable repositories and required Go and documentation checks. Capture setup and resource measurements.
- **F02 — Define IDs and native manifest admission.** Submit and inspect one deterministic task through Temporal. Check scoped identity, stable request digests, replay, expiry, conflicts and restart. Keep the terminal result and checksummed local evidence inspectable.

**Accept:** A clean clone runs a credential-free task against the deterministic worker. Restart the controller in flight, recover the same run and evidence, and record one terminal result. A second disposable repository with a colliding local task ID admits separately.

### Phase 2 — Isolated local execution

- **F03 — Implement the credential-free worker lifecycle and one native CLI.** Pin the macOS arm64 host, Lima Linux guest, toolchain and Codex CLI. Qualify the deterministic process and native synthetic turn. Record bounded results, cancellation and confirmed stop. The live routes have their own gates.
- **F04 — Add Git-backed roles and context assembly.** Resolve builder and reviewer roles, cited Git context and factory and project skill packs from trusted revisions. Deny unapproved scope and preserve source provenance. Keep task decomposition operator reviewed.
- **F21 — Resolve versioned harness profiles and two skill scopes.** The [pinned Codex fixture](native-profiles.md) reads the effective settings from the isolated harness before the turn. Its receipt identifies the actual route, executable, enabled skills, denied MCP permissions and retry limits. Two reviewed revisions and a rollback exercise future launches. An exact retry reads the original receipt.
- **F05 — Enforce worker capabilities and local limits.** The [managed fixture](managed-launch.md) checks the enrolled grant before starting the isolated native harness. The [worker and project limits](worker-fixture.md#optional-local-capacity-pool) hold capacity for unconfirmed launches. The reviewed single-file proposal and separate behavioral verifier passed with synthetic provider credentials, bounded retries and a closed route. Each live route qualifies its provider credential and egress separately.
- **F08 — Make launch recovery, cancellation, and cleanup provable.** The [worker recovery drills](worker-fixture.md#validation-and-remaining-qualification) exercise real Temporal timeouts, late replies, partitioned cancellation, detached-child cleanup and guest restart. A new guest boot keeps the original uncertain launch and blocks reuse of its slot. The scoped result relies on the enrolled worker journal. F11 qualifies recovery of the persistent installation.
- **F26 — Qualify concurrent repository isolation.** The [two-repository runs](repository-isolation.md#prepared-workers-and-delivery-effects) demonstrate distinct admissions, homes, caches and evidence for colliding local identifiers. The host refuses a foreign gateway approval, verifier enrollment or review decision while both authorized tasks still hand off. The native alpha supports explicitly pinned source enrollments. Competing aliases for an external task source require separate ownership evidence before the factory can write through that source.
- **F22 — Qualify the first live route through a spend-enforcing model gateway.** The [offline gateway fixture](model-gateway-fixture.md) verifies a native Responses stream and pre-dispatch reservations against a synthetic upstream. Qualify the supervised route with real provider credentials next, after the worker policy and recovery prerequisites pass. Prove authorized routing, no bypass, durable worst-case spend reservations across concurrent requests and retries, failure handling and independently reconciled upstream evidence before recording qualification.
- **F23 — Pilot the optional read-only MCP gateway.** Evaluate a separate Agentgateway instance against one disposable fixed-resource upstream. Prove discovery and invocation authorization, scope, attribution, denied requests and failure handling.
- **F30 — Qualify optional direct native provider access.** Evaluate a pinned direct API-key route on its own credential, egress, request bounds, aggregate spend and reconciliation evidence. A passing F30 qualification can supply the F11 live route.

**Accept:** A pinned credential-free native supervisor passes lifecycle and policy checks. Two disposable repositories make progress within and across projects, including cancellation and recovery.

### Phase 3 — Optional Beads and Dolt task intake

- **F06 — Qualify the Beads/Dolt task adapter.** Pin one disposable topology. Test readiness, supported ownership operations and scoped source mapping while preserving Dolt and foreign claims. The [read-only intake profile](beads-intake.md) is implemented. The pinned exact-ID claim does not recheck dependency readiness, so this profile exposes reads only.
- **F07 — Reconcile claims and run admission.** Persist owner identity and dispatch intent before a conditional Beads claim. Reconcile uncertain outcomes, deduplicate the child workflow and reject stale owners. The F10 extension owns automated promotion and conditional task closure.

**Accept:** A pinned Beads and Dolt tuple preserves the existing store and foreign claims. On qualified write configurations, fault injection shows one authorized run per claim generation. Unproven configurations remain read-only or refuse unsafe work.

### Phase 4 — Standalone alpha and factory adoption

- **F18 — Implement the delivery workflow and repair loop.** Run the builder, isolated deterministic verification and independent review on the same candidate commit. Bound repairs and repeat affected checks on each new candidate. Support idempotent clarification and continuation bound to the candidate, including after a draft’s CI or review feedback. Export a Git bundle with exact candidate, base and evidence. The [scoped fixture](delivery-fixture.md) verifies keyless repair and handoff through the local owner socket. Clarification, post-draft feedback and substantive live review remain open.
- **F09 — Qualify optional GitHub draft publication.** Check the actual enrolled target, branch push and PR triggers, check configuration, permissions and runner isolation before any write. Publish a draft through scoped App credentials, classify GitHub feedback and reconcile unknown effects. The operator uses GitHub review to mark ready and merge. The [anonymous observer](github-draft-observation.md) reads exact public draft and check identities. Publication and Actions safety still require qualification.
- **F11 — Qualify and ship the standalone alpha.** Document install, enrollment and doctor for one pinned host. Complete a reviewed live task using one qualified route through F22 or F30 and hand off a verifiable Git bundle. Separately exercise the no-credential fixture. The [local owner socket](operator.md) supports exact-child status, cancellation, and reconciliation with an OS-resolved UID. Extend it to list work with its current state, reason, deadline, candidate, evidence and permitted next action. Verify durable restart, restore and quarantine with the disposable pair. Publish a support matrix and outcomes against a manual single-agent baseline.
- **F27 — Prove factory self-development before external adoption.** Establish protected branch and checks with no publisher bypass before the first real enrollment. Use the pinned factory to produce a meaningful code/test change, verify and review the exact candidate, and observe a protected human merge. Build from that same merged revision. Under existing release authority, activate it with compatible upgrade and rollback evidence. Cruuvo follows this recorded qualification.

**Accept:** F11 qualifies native intake, a reviewed live task through one qualified route, Git bundle handoff, optional draft publication and recovery. F27 separately proves a live code change in the factory, a protected human merge, and activation of a compatible artifact built from that revision before a second application can enroll.

### Phase 5 — Independent portability and automation

- **F12 — Qualify a second native harness and provider.** After Codex/OpenAI, qualify Claude Code with a Claude API-key route on the same host. Apply the same profile, scope, output, lifecycle, recovery and evidence suite before claiming beta.
- **F14 — Qualify all four requested provider families.** Apply the same conformance gates to Gemini and xAI routes and publish the exact supported tuple for each family. The four-provider claim does not require remote workers.
- **F19 — Qualify decisions for automated promotion.** Authenticate decisions and withdrawals against the exact candidate, policy and required role. Handle replay, changed conditions and ambiguous dispatch.
- **F10 — Qualify conditional merge and task closure.** Use a disposable protected repo and qualified Beads store. Test current reviewed head, required checks and target enforcement of base-sensitive gates. Exercise racing ownership transfers and unknown effects. Verify the observed merge before conditional closure. Unsafe foreign writes disable unattended promotion.
- **F20 — Reserve project and provider quotas durably.** Test launch-scoped reservation concurrency, retry and reconciliation across hosts, including unconfirmed launches and unknown usage.
- **F13 — Qualify remote workers on two hosts.** Extend routing, drain, scope, quotas, artifact access, reconnect and recovery to a second host. Prove stale launch refusal and explicit handling of missing required artifacts.
- **F24 — Qualify shared gateway profiles across harnesses and hosts.** Qualify each optional profile in its own service and enforce scoped routing and revocation. Combine support claims only after both profiles pass their separate conformance and failure tests.
- **F28 — Evaluate optional ACP execution.** Run the worker conformance suite on one exact ACP-backed route. Track missing capabilities independently of native provider support.

**Accept:** A second native route qualifies beta on one host. Four-provider support, remote operation, decisions and unattended promotion, shared gateway deployment, and ACP qualify independently against their own dependency and evidence requirements.

### Phase 6 — Optional team context and research

- **F15 — Qualify optional Linear planning projection.** Verify scoped, workflow-bound progress in an opt-in Linear project. Preserve the selected source's claim authority and make setup and recovery independently reproducible.
- **F16 — Evaluate research tooling against the baseline.** Use the public task set and simple artifact records from F11. Add a telemetry, experiment or benchmark tool only after identifying a concrete gap it can address.
- **F17 — Qualify optional profiles independently.** Publish the supported versions, scope, setup, smoke, failure behavior and disable procedure per profile. A failing extension limits its own support claim.
- **F25 — Evaluate bounded context relations against a retrieval baseline.** Compare correctness, cited provenance, access, freshness, cost and latency on held-out public tasks. Add a graph store only if the improvement justifies the operating cost.
- **F29 — Evaluate optional Backstage context.** Qualify Git descriptors and scoped relation queries independently of planning and research integrations. Catalog ownership cannot grant access.

**Accept:** Each enabled profile has independent support evidence. Context and research additions show a measured improvement against the Git and artifact baseline. The standalone release works with these profiles absent.
