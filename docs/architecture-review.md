# Architecture review: product completeness and scope

**Reviewed 2026-12-01. Status: historical findings with design disposition below.** Baseline: `d633e2a1e59c025d118cfb442dfc2f3bae664bb1619e6481de3974d7423d3010`. The findings describe the architecture, 25-item backlog and implementation plan at that revision, not today's dependency graph. Competitor capabilities below are documented behavior, not results of installations or comparative benchmarks. At that revision, the factory had no runtime.

**Subsequent decisions:** [ADR-0009](adr/0009-isolated-repositories-and-factory-first.md) requires multi-repository isolation and the order disposable fixtures → factory → second application. [ADR-0010](adr/0010-lean-release-and-community-planning.md) accepts the narrowed release and the design changes below. The [current architecture](architecture.md), [29-item backlog](backlog.json) and [implementation plan](implementation-plan.md) are authoritative for the implementation baseline. Historical recommendations and present-tense descriptions below retain their original review context.

## Design disposition

| Finding | Applied design change | Runtime evidence still required |
| --- | --- | --- |
| R1 — Independent standalone release | F11 requires 11 issues including itself; no Beads, unattended promotion or distributed quotas. Local recovery and capacity remain required. | F02/F05/F08/F09/F11 |
| R2 — Real operator journey | Pin one macOS arm64/Lima profile, Codex first, install/enroll/doctor and live disposable fixtures before factory adoption. | F01/F03/F11/F27 |
| R3 — Feedback after publication | Visible check waits/failures, authenticated clarification and bounded repair on fresh candidate evidence. | F18/F09 |
| R4 — Isolated verification and target automation | Trusted prescribed checks, isolated secret-free verification, and safety review of both push and PR execution before publication. | F05/F18/F09 |
| R5 — Complete small operator surface | Local authenticated control, actionable run states, Git bundle handoff, redacted export and verified recovery. | F02/F08/F11 |
| R6 — Independent extensions | Second native route before beta; F14 has no fleet dependency; F28 separates ACP and F29 separates Backstage. | F12/F14/F15/F17/F24/F28/F29 |
| R7 — Early effectiveness evidence | JSON/CSV manual-agent comparison, moved from F11 to F16 by [ADR-0023](adr/0023-defer-manual-comparison.md); optional research services need a named gap. | F16/F25 |

This resolves the findings in the specification. It does not claim that their implementation or qualification has passed. Temporal is now the accepted first implementation choice, with measured setup/resource/recovery criteria for revisiting it.

## Verdict

The foundation is coherent, but the product specification needs a few concrete operator journeys before implementation. Its largest scope problem is the first release gate: F11 includes 15 of the 25 issues, counting F11 itself, and transitively requires Beads claims, distributed quota work, merge-decision and withdrawal handling, and unattended merge qualification. A runtime that can omit a component is different from a release that can ship independently of it.

Keep durable execution, interchangeable harness adapters, worker isolation, independent verification, revision-bound evidence, and separate publication authority. Complete onboarding, feedback, handoff, and recovery before expanding the platform. Keep Beads/Dolt as the first external task source, GitHub as the first publication adapter, and Linear optional. The gateway recommendation remains useful; model and MCP profiles should qualify independently.

The proposed first product serves an individual engineer or small team operating explicitly enrolled repositories. It takes a sufficiently specified task through a tested, reviewed candidate and a visible handoff or PR outcome. It need not replace the team's issue tracker, editor, identity provider, production deployment system, or service catalog. A one-harness alpha proves delivery; a two-harness beta proves the portability claim. All four requested provider families still require their own qualification before the full support claim.

## Comparison with existing products

Open-source licensing does not make model inference or hosted execution free. Commercial products sometimes publish SDKs or integrations without publishing their execution platform. The table keeps those boundaries explicit. A missing documented guarantee is not evidence that a competitor lacks it.

| Comparator | Documented scope and distribution | Lesson for this factory |
| --- | --- | --- |
| **Port** | Commercial control plane over existing executors, with workflow stages, context and governance. Factory lines are documented as closed beta; human-input checkpoints are listed as forthcoming. Apache-2.0 Ocean is integration infrastructure, not the Port platform. [Factory lines](https://docs.port.io/factory-lines/overview/) · [Ocean](https://github.com/port-labs/ocean) | Separate work state from the coding agent. Show waiting and failure states clearly. Do not reproduce the enterprise portal or treat a roadmap feature as established support. |
| **Factory / Droids** | Commercial harness and orchestration: Workstreams coordinate parallel agents and PRs; Missions provide staged plans, validation and intervention. Prepared environments support reproducible starts. Its Apache-2.0 TypeScript SDK drives the vendor runtime. [Workstreams](https://docs.factory.com/workstreams/overview) · [Missions](https://docs.factory.com/missions/planning) · [Intervention](https://docs.factory.com/missions/running-cli) · [Environments](https://docs.factory.com/environments/run-droids) · [SDK](https://github.com/Factory-AI/droid-sdk-typescript) | Repository readiness and an inspectable plan are product features. Preserve bounded task decomposition later; skip a general project-planning or visual workflow platform now. |
| **Devin** | Commercial managed coding execution with repository environments, API/CLI entry points, IDE takeover and PR feedback while sessions remain active. The MIT Outposts operator is a separate integration component. [Introduction](https://docs.devin.ai/get-started/devin-intro) · [Environment](https://docs.devin.ai/onboard-devin/environment) · [GitHub](https://docs.devin.ai/integrations/gh) · [Outposts](https://github.com/CognitionAI/devin-outpost-k8s) | A prepared repository and clear human handoff matter. A complete first release does not need remote desktops, live IDE takeover or Kubernetes. |
| **GitHub Copilot cloud agent** | Commercial GitHub-native issue/PR execution with session logs, repository setup and bounded execution controls. Actions on agent PRs may require approval. The MIT SDK and separately licensed CLI do not make the cloud service an open-source factory. [Agent behavior](https://docs.github.com/en/copilot/responsible-use/agents) · [Environment](https://docs.github.com/en/copilot/how-tos/copilot-on-github/customize-copilot/customize-cloud-agent/customize-the-agent-environment) · [Controls](https://docs.github.com/en/copilot/concepts/security-governance-and-network-settings/risks-and-mitigations) · [SDK](https://github.com/microsoft/copilot-sdk/blob/main/LICENSE) · [CLI](https://github.com/github/copilot-cli/blob/main/LICENSE.md) | Complete the PR feedback loop and distinguish approval-waiting, missing, failed and successful CI. Reuse GitHub's review surface. |
| **OpenHands** | MIT Canvas, SDK and automation components document local/self-hosted execution, reusable issue-to-PR/review templates, run history and skills/MCP/ACP integration. The commercial Enterprise backend has separate terms and features. [Quickstart](https://github.com/OpenHands/OpenHands#quickstart) · [SDK](https://github.com/OpenHands/software-agent-sdk) · [Automation](https://github.com/OpenHands/automation) · [Templates](https://docs.openhands.dev/openhands/usage/agent-canvas/prebuilt-automations) · [Enterprise](https://github.com/OpenHands/enterprise#license) | Reusable execution components deserve evaluation before custom harness internals. Adopt reproducible setup and workflow examples; avoid making an entire second platform a dependency of our controller. |
| **Robin / Open SWE** | The current Open SWE repository describes Robin: asynchronous coding, persistent thread environments, PR/CI workflows and multiple intake surfaces. MIT covers project-owned code, with vendor exclusions. The shipped installation requires Managed Deep Agents plus GitHub and Slack applications; the project warns of breaking changes. [Repository](https://github.com/langchain-ai/open-swe/) · [Installation and trust model](https://github.com/langchain-ai/open-swe/blob/main/docs/INSTALLATION.md#repository-trust-model) | Study repair after PR feedback. Do not inherit mandatory chat/hosted dependencies or installation-wide repository authority to obtain that behavior. |
| **Kilo Agent Manager** | MIT VS Code session/worktree management with parallel work, setup output, diff/PR inspection and selected feedback sent to an agent. Hosted cloud compute is separate. Worktrees isolate Git state; they are not a security sandbox. [Agent Manager](https://kilo.ai/docs/automate/agent-manager) · [License](https://github.com/Kilo-Org/kilocode/blob/main/packages/kilo-vscode/package.json) · [Cloud](https://kilo.ai/cloud) | Make setup failures and next actions visible. Defer an editor extension, competing agent variants and a second UI. |
| **OpenAI Symphony** | Apache-2.0 orchestration specification and experimental reference. Versioned workflow instructions, bounded dispatch, per-issue workspaces and observability. Restart reconstructs work from tracker/filesystem rather than restoring every scheduler/session state. [Repository](https://github.com/openai/symphony) · [Specification](https://github.com/openai/symphony/blob/main/SPEC.md) · [Reference](https://github.com/openai/symphony/blob/main/elixir/README.md) | A much smaller orchestrator is possible when its recovery and authority promises are narrower. Borrow clear workflow contracts; compare semantics before substituting it for the proposed durable controller. |

StrongDM's Apache-2.0 [Attractor repository](https://github.com/strongdm/attractor) supplies specifications for graph-based workflows and coding-agent behavior. It is another useful design reference, not a reason to add a DOT language, a second workflow engine, or a custom coding-agent loop. Gas Town is not a recommended foundation in this review.

### Does another factory already solve the problem?

Multiple harnesses alone do not justify a new factory: OpenHands already documents third-party harness execution through ACP. Our proposed value is the combination of Beads/Dolt task ownership, explicit recovery from uncertain launches and effects, independent revision-bound verification, and separately authorized publication. That combination still needs evidence; this review does not establish that competitors cannot supply it. [OpenHands ACP agents](https://docs.openhands.dev/openhands/usage/agent-canvas/acp-agents)

Reuse a native harness or an existing execution SDK wherever it passes the worker contract. Compare the first useful slice against a small existing workflow before growing custom execution code. If configuration of an existing platform satisfies the required behavior with less maintenance, adopting it should remain an option. Research goals justify experiments, not unnecessary permanent infrastructure.

## Completeness assessment

These statuses evaluate the specification, not implemented support.

| Product capability | Current coverage | Required refinement |
| --- | --- | --- |
| Task intake, ownership, dependency checks | Substantial: native manifests, Temporal admission, Beads adapter | Make native delivery independent of Beads qualification. Preserve one authority per task. |
| Durable execution, bounded work, cancellation | Substantial failure semantics | Qualify the actual single-host installation first; isolate distributed extensions. |
| Models, harnesses, skills and tools | Strong proposed boundaries and qualification matrix | Prove a second harness early; qualify gateways independently; no universal plugin promise. |
| Repository preparation and acceptance | Enrollment is described, but adopter acceptance is incomplete | Add a small execution profile and an early readiness check. |
| Review, CI and repair | Internal repair is explicit; post-publication feedback is less explicit | Test changes-requested, late CI failure, missing checks and authorized continuation. |
| Human operation and handoff | Commands and response ingress are planned | Specify blocked-work visibility, clarification and exact-candidate handoff. |
| Release, upgrade, restore and evidence | Engineering requirements exist | Exercise them on the published default installation with a real adopter journey. |
| Effectiveness and cost | Evidence early; comparison infrastructure late | Measure a small manual-agent baseline early without requiring the research services. |

No finding requires another always-on service. A private portal, SSO/SCIM, enterprise tenancy, broad SaaS indexing and production deployment ownership are outside the proposed first product's boundary.

## Findings and recommended changes

### R1 — High: make the standalone release independent

The [backlog](backlog.json) contains these paths: `F11 → F10 → F07 → F06`, `F08 → F07`, and direct `F07` dependencies in F18/F09/F20. Local recovery therefore waits for Beads qualification. Draft publication additionally waits for F19's merge-decision response/withdrawal qualification and F20's shared quotas. F19 already permits CLI-only response ingress; the issue is its required scope, not a mandatory HTTP service. The F11 closure is F01–F11 plus F18/F19/F20/F21: 15 items. This is an implementation-order issue, not evidence that every installation must run all those services.

Separate native admission, local launch recovery, delivery and draft publication from Beads-specific claims and unattended promotion. A reviewed candidate or draft PR can be a successful handoff; it must not be reported as merged or as completed source work. Preserve merge readback and conditional task closure whenever those outcomes are claimed. The operator marks the draft ready in GitHub, then follows protected review and merge. Keep authenticated local commands and attributable clarification responses from the first release; full autonomous-promotion approval/withdrawal handling qualifies separately. [GitHub draft behavior](https://docs.github.com/en/pull-requests/reference/pull-requests#draft-pull-requests)

The correction requires splitting responsibilities and acceptance tests, not simply deleting dependency edges. Local capacity/time/retry limits remain required when cross-host reservations move later. Native submission ownership remains required when the Beads adapter is absent. Profile-dependent gateway behavior must be conditional in F05, and milestone grouping must not override issue-level optionality.

### R2 — High: qualify a real repository and operator journey

At the reviewed baseline, F03 also called for qualifying one live route on the proposed Lima profile. [ADR-0011](adr/0011-gateway-first-live-qualification.md) later allocated live qualification to F22 and F30. F11 emphasizes the fixture and operational drills. Those are necessary but do not establish that someone can use the product on another repository. Move basic install/enroll/readiness behavior into F01/F03/F11 rather than leaving explicit install/doctor support only in F24.

Define one reviewed repository execution profile: base revision, supported runner/toolchain identity, setup commands, permitted network and credential references, prescribed checks and expected evidence. Show effective configuration and missing prerequisites before spending inference budget. Setup failure should distinguish environment, authentication and candidate failures. Reuse existing repository commands and a pinned supported environment; do not invent a build system or require every repository to adopt a new container format.

Acceptance: a new operator on the supported host installs the published artifact, enrolls a second small public repository, supplies the documented scoped credentials, runs a bounded real task, and obtains a candidate with independent validation and review. The same installation demonstrates cancellation or restart/recovery. Record setup effort and failures. Keep the credential-free fake-worker quickstart as a separate test. The first host can remain macOS; a second operating system is not implied by public release.

### R3 — High: close the feedback loop after draft publication

F18's internal repair loop and F09's publish/readback tests need an explicit joint acceptance case. After a draft opens, a required CI check can fail, wait for workflow approval, never arrive, or be superseded. A reviewer can request a change or clarification. Each must produce an observable state rather than an indefinite wait or an implied pass.

Test an authenticated, revision-bound changes-requested response, duplicate and stale feedback, bounded repair, publication of a replacement SHA, and fresh checks/review for that SHA. Treat comment text and logs as untrusted task data. Separate environmental failures from code failures so retries are purposeful. A valid continuation cannot revive an uncertain earlier process or reuse stale evidence. Begin with CLI responses and qualified GitHub reads; a chat bot and general conversation bus are unnecessary.

### R4 — High: include verification in the execution boundary

The verifier runs candidate code and tests. It therefore needs an isolated environment without ambient, model-provider or publishing credentials, even when the verifier's control logic is deterministic. Stage approved private dependency access separately; any required test credentials must be explicitly scoped to disposable test resources. Use approved check definitions and acceptance fixtures from trusted configuration; candidate changes must not silently remove a required check or grant the test process publishing credentials. Generated tests can add evidence without becoming the only independent acceptance oracle.

Extend F18/F09 qualification to an enrolled repository's PR automation. The existing engineering rule for this factory's public PR CI does not prove target-repository safety. Before enabling draft publication, inspect whether triggering its checks could execute candidate code with privileged secrets or on an unsuitable runner. An unsupported target configuration should limit publication or require remediation, not be silently treated as qualified. Test malicious or accidental check weakening and a workflow that requires human approval. [GitHub secure Actions guidance](https://docs.github.com/en/actions/reference/security/secure-use)

### R5 — Medium: specify a small, complete operator surface

Expand F02/F11 acceptance rather than adding a dashboard project. The CLI should list queued, running, waiting-for-input, waiting-for-checks, failed, quarantined and handed-off work, with reason, age/deadline, candidate identity, evidence link and permitted next action. Derive this view from existing workflow state. Support inspection, attributable clarification, cancellation, controlled continuation and export. Temporal UI remains diagnostic and optional.

A local handoff should preserve the candidate commit, for example in a Git bundle, and bind it to evidence and base revision. A patch can also be exported with its digest, but applying it elsewhere does not prove the resulting SHA was reviewed. Report candidate ready, draft published, merged and source closed separately. Include redacted export, retention/deletion procedures and verified upgrade/restore in the release journey; do not store a second authoritative run database for a prettier view.

### R6 — Medium: make portability and optional profiles independent

F14 currently waits for F13's two-host work through an explicit dependency. Four-provider support on one qualified host should not require a remote fleet. F12 also combines the second native harness with an ACP evaluation. Prove the native second harness before attaching an optional protocol experiment to its release claim.

F15 combines Linear and Backstage, and F17 depends on both that issue and the full research bundle. Split their acceptance and tracker work when implementing them. F22 and F23 already have separate pilots; qualify each shared profile independently before F24's combined interoperability claim. Preserve route enforcement whenever a gateway profile is selected. Preserve the two skill ownership scopes, reviewed revisions and pre-launch loading controls; defer broader plugin packaging and automatic planner decomposition until a second concrete use case needs them.

### R7 — Medium: collect evidence before adding the research stack

F16 packages OpenTelemetry, MLflow, Promptfoo and Harbor together. These have different jobs, but the first useful comparison needs none of their services. Use a small public task set, a manually operated single-agent baseline, prescribed acceptance checks, and JSON/CSV results. Record accepted output, rework, elapsed time, operator minutes, failed/abandoned runs and measured or unknown usage. Introduce that comparison alongside the first real delivery path.

Later add a tool only for a named problem: traces for diagnosing cross-process failures; an experiment store for comparisons too difficult to manage as artifacts; prompt-policy cases for repeated regressions; a benchmark harness for repeatable external task environments. Do not add every service merely because it has an appropriate category. Retain F25's requirement that a graph store justify its indexing, freshness and access-control costs.

## What to keep, simplify and defer

| Keep in the first usable path | Simplify the implementation | Keep as independently qualified extensions |
| --- | --- | --- |
| One durable admission/delivery path; exact identities; bounded retry/cancellation and uncertain-effect reconciliation | One host, bounded local concurrency, local evidence artifacts, one supported install profile | Remote workers, shared artifacts and cross-host quota reservations |
| Isolation, trusted check definitions, scoped credentials, exact-candidate verification/review | Small checked-in policy, preferably embedded OPA evaluation in the Go process; no separate policy-control service | Broad policy administration or enterprise identity/tenancy |
| Thin native harness adapters and both skill ownership scopes | One real route first, a second route on the same path before beta; no custom agent loop | Remaining provider families, ACP, broader packaging and plugin support |
| Reviewed candidate and scoped GitHub draft publication; distinguish all terminal outcomes | Existing GitHub review UI plus CLI intervention; no bespoke portal | Preauthorized unattended merge and conditional Beads closure |
| Optional Beads/Dolt as the first recommended external task adapter; not required by native alpha | One pinned store topology initially, with explicit supported write modes | Additional store topologies and optional Linear projection |
| Gateway route contracts and independent pilots | Reuse Agentgateway as proposed; no custom proxies or mandatory gateway install | Shared model and MCP profiles, then combined interoperability |
| Cited repository context, basic evidence and outcome measurements | Git metadata, existing search, artifact-based comparisons | Backstage, graph storage, MLflow and other research tools as justified |

This does not recommend removing proven-authority checks to make unattended work appear simpler. Restricting a first release to draft/handoff outcomes reduces the actions it must support. Once automatic promotion is enabled, claim continuity, current evidence, target-side conditions and reconciliation remain mandatory.

## Original assessment: is Temporal itself too much?

It is the largest operational commitment in the core. At this review's baseline, the recommendation was to keep [ADR-0002](adr/0002-durable-orchestration.md) proposed until F01/F02 demonstrate a manageable install and the recovery behavior we actually need. Self-hosted sustained operation requires persistence and operational care; a development server does not establish the production profile. [Temporal deployment guidance](https://docs.temporal.io/self-hosted-guide/deployment)

Keep Temporal as the first candidate and measure one pinned single-host deployment with PostgreSQL: installation steps, idle resource use, startup, upgrade and restore effort. Do not add Kubernetes, high availability, a second scheduler or a second workflow engine. Do not simultaneously implement a bespoke journal-based orchestrator as a fallback. If the measured operating cost is disproportionate, compare a simpler alternative against the same restart, wait, cancellation and ambiguous-effect tests before changing ADR-0002. Symphony demonstrates a narrower alternative, not equivalent guarantees.

OPA can be embedded through its Go integration, so policy evaluation need not add an operated service. Keep the policy small and enforce its decisions through process, network and credential boundaries. [OPA integration](https://www.openpolicyagent.org/docs/integration)

## Original proposed release sequence and decision boundary

1. **Runnable slice:** one deterministic fixture; durable submit/status/evidence; controller restart; no provider or tracker credentials.
2. **Usable alpha:** one host and real harness, reproducible repository setup, isolated independent checks/review, bounded repair, exact-candidate handoff and scoped GitHub draft publication, actionable operator states, cancellation and recovery. Human merge is a complete supported handoff path. Measure it against manual agent use.
3. **Portable beta:** a second qualified harness/provider on that same delivery path. Keep Beads/Dolt as the first external task adapter and make its qualification visible independently. Continue the model and MCP pilots without making either an installation prerequisite.
4. **Additional automation and scale:** qualify unattended merge/closure, each shared gateway profile, remote hosts and remaining model families independently. Support claims name exactly what passed. Linear remains optional; catalog and research services join only for demonstrated needs.

These were proposed release gates at the reviewed baseline, not completed phases. ADR-0010 and the current plan now apply this direction. Applying R1/R6 requires a coherent update to ADRs, architecture, public backlog scopes, acceptance criteria, dependencies and any configured planning projection—not just relabeling the existing milestones. Preserve stable issue keys where the work retains its meaning. Record splits explicitly. This review does not silently change those contracts or mark the existing backlog complete.

The recommended design change was to narrow the first release and add the missing acceptance journeys within the existing controller, supervisor, CLI and GitHub adapters. The design disposition above records its adoption; implementation evidence remains pending. The comparison does not justify another platform layer.
