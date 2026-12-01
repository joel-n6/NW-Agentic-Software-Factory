# Implementation plan

Stable issue keys in the [machine-readable backlog](backlog.json) identify the work. The [architecture](architecture.md) describes the proposed system. Phase 4 qualifies the standalone core for public release without optional profiles or the four-provider claim. Phase 5 gates provider and host claims. Phase 6 qualifies each optional profile independently.

### Phase 1 — Standalone skeleton and local vertical slice

- **F01 — Scaffold the standalone repository and development loop.** Use the established NW Agentic Software Factory repository and Apache-2.0 license. Build the Go CLI, configuration validation, and fixture repository, and document the development distribution path. Document a local Temporal bootstrap and the boundary between evaluation and persistent operations. Follow the [package boundaries](repository-structure.md) and [ADR process](adr/README.md); add formatting, vet, unit-test, import-boundary, dependency, and license checks with the first runtime code.
- **F02 — Define IDs and native manifest admission.** Validate and admit a task manifest to Temporal, then run one deterministic fixture worker. Add CLI submit, status and evidence lookup with structured status, attempt IDs, and hashed filesystem artifacts. Use the workflow history for durable coordination without another scheduler or task store. Enforce closed-ID reuse rejection, request-digest conflicts and a retry horizon bounded by retention; expired or missing lineage requires safe reconciliation.

**Accept:** A clean clone runs one task end to end, restarts the controller mid-run, shows the same run and work evidence, and records one terminal result. The sample needs no external tracker or private setup.

### Phase 2 — Isolated workers, roles, and policy

- **F03 — Implement the worker lifecycle and one native CLI.** Add structured results, process supervision, deadlines, heartbeats, bounded output, and a local Lima isolation profile. Use a fake adapter in repeatable tests and qualify one real harness on one role and OS.
- **F04 — Add Git-backed roles and context assembly.** Ship planner, builder, and reviewer manifests and SKILL.md support. Resolve project and catalog references to an exact Git revision. Test a denied external reference, stale source, and conflicting provenance.
- **F05 — Enforce worker capabilities and local limits.** Bundle a minimal OPA policy with explicit role, repo, tool, write scope, timeout and retry inputs. Enforce outside the model. Prove cross-project filesystem, environment, and tool requests are denied while a valid worker can finish. Phase 3 adds shared quotas.

**Accept:** Separate builder and reviewer role checks run against a fixture patch within bounded resources. They may run sequentially or be triggered manually at this phase. Phase 4 qualifies the integrated workflow. No worker holds credentials capable of publishing or closing work.

### Phase 3 — Beads integration and fault recovery

- **F06 — Qualify the Beads/Dolt task adapter.** Use disposable local and external stores. Check the exact tuple, readiness and claim semantics, compare-and-set completion where available, unchanged endpoint and schema, and preservation of human or foreign claims. Add a compatibility report with a safe refusal path.
- **F07 — Reconcile claims and run admission.** Record dispatch intent and deterministic owner correlation in the admission workflow before the external claim Activity. Reconcile using supported conditional ownership checks under exact pinned versions. Simulate duplicate dispatch and crashes around claim, recording, and child-workflow start. Prove one valid child run per generation and no stale owner closes work.
- **F08 — Make launch recovery, cancellation, and cleanup provable.** Give every actual process launch its own durable ID. Lose completion, time out an Activity, receive late success, detach a descendant, and partition the runner. Prove retries reattach or stop for uncertainty. Quarantine unresolved launches and reject stale callbacks.
- **F20 — Reserve project and provider quotas durably.** Reconcile acquisition, release and usage across worker hosts and retries. Prove racing requests cannot exceed configured concurrency and that missing provider billing data does not look like zero.

**Accept:** Workers on disposable task stores recover without losing or duplicating an authorized claim. A network failure surfaces as uncertainty instead of granting a replacement permission to publish.

### Phase 4 — GitHub review, publication, and operator actions

- **F18 — Implement the delivery workflow and repair loop.** Build, then verify and review the exact candidate in parallel. Repair up to a configured bound and repeat both gates for each new SHA. Use fixture doubles for response ingress and publication until the actual adapters land. Model a permitted draft before PR checks and wait for reserved judgment before merge. Test worker loss and stale evidence.
- **F19 — Add authenticated human response ingress.** Bind requests and decisions to requirement, run, candidate and policy. Test incorrect identity or role, duplicates, withdrawal, deadline, stale SHA and policy change.
- **F09 — Implement GitHub evidence and candidate publishing.** Use a scoped app identity for one fixture repository. Publish a candidate or draft PR only after readback and policy checks. A reserved merge decision can remain pending while a permitted draft triggers PR checks. Reconcile ambiguous publish responses without duplicate PRs.
- **F10 — Qualify conditional merge and task closure.** Exercise preauthorized merge and exact-head protection in a disposable protected repo. Race two controllers and attempt direct transfer, including an ABA transfer, between checking the claim and the write. Enforce the factory claim hold; prove unsafe foreign-write configurations disable unattended promotion. Block promotion on stale, stalled, or failed checks. Verify final merge state before closure. Qualify target-side enforcement of base-sensitive gates and inject a base advance between validation and merge.
- **F11 — Qualify and ship the core operator and deployment profile.** Provide run, inspect, cancel, request review and reconcile commands. Use read-only Temporal UI for diagnosis. Run fixture recovery, persistence and incident drills and publish a support matrix and restore instructions, including quarantine when admission lineage is missing. No optional team service, paid hosted add-on, or four-provider adapter qualification is required.

**Accept:** A controlled run reaches a reviewed PR. A permitted draft triggers PR checks while a reserved merge decision is pending. A disposable run auto-merges only under explicit policy and GitHub protection. Both close only after verified success. The core sample, stop, recovery and evidence procedures are reproducible with no optional profiles or provider charges. This gate carries no full multi-provider claim.

### Phase 5 — Provider and host portability

- **F12 — Qualify a second provider and an ACP candidate.** Use a common conformance suite for output, lifecycle, isolation, cancellation, model identity, usage, and credentials. A two-provider qualification is sufficient for beta and does not establish the four-provider promise.
- **F13 — Qualify remote workers on two hosts.** Register scoped pools and shared artifact storage. Test routing, drain, quota enforcement, reconnect, host loss and lost artifacts. A former worker cannot report authoritative outcomes after replacement.
- **F14 — Qualify all four requested provider families.** Record one passing pinned model and supported harness route each for Claude, OpenAI, Gemini, and xAI, including current authorized access and capability exceptions. Apply the same role and recovery smoke to each exact tuple.

**Accept:** The same fixture runs on two hosts and all four advertised provider families for the full multi-provider release. A beta can ship with two qualified families and an accurate support matrix. More workers do not increase authority or evade limits.

### Phase 6 — Optional team context and research profiles

- **F15 — Ship optional Linear planning and Backstage context.** Use a supported opt-in projector mode for Linear and Backstage-compatible Git descriptors. Verify a pinned source packet can be reconstructed on either profile, with access checks and no required migration or shared tracker.
- **F16 — Publish the experimental evaluation kit.** Add OTel traces and an MLflow experiment profile, Promptfoo cases, and a small Harbor task corpus. Benchmark against a manually dispatched single-agent workflow. Report accepted output, rework, elapsed time, operator minutes and cost per accepted outcome, including failures and missing usage.
- **F17 — Qualify optional profiles independently.** Publish opt-in setup and support evidence separately for planning, catalog and research. Each known gap limits only its own profile claim.

**Accept:** Each optional profile demonstrates its capability independently. The deterministic fixture and core release remain usable with none of the profile services, and the four-provider claim is gated only by Phase 5.
