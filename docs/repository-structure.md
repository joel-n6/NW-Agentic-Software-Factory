# Repository structure

Keep one repository and one Go module. Separate deterministic decisions from external effects and isolate integrations behind narrow contracts. Create packages when they acquire real behavior; empty service scaffolds and generic plugin frameworks are not a prerequisite.

## Present layout

```text
README.md                 Project entry point and truthful capability status
LICENSE, NOTICE           Apache-2.0 terms and attribution
CONTRIBUTING.md            Contribution and validation workflow
SECURITY.md               Private reporting procedure
AGENTS.md                 Instructions for agents working in this repository
.github/                  Issue/PR templates and unprivileged CI
cmd/factory/              Operator CLI for the local fixture
cmd/factoryd/             Temporal poller, owner socket and separate startup notice mode
cmd/factory-beads/        Operator CLI for qualified read-only Beads intake
cmd/factory-worker/       Offline worker lifecycle and guarded fixture result import
cmd/factory-spend-authz/  Loopback admission controller for the optional model gateway pilot
cmd/factory-credential-broker/   Native macOS service and operator commands for approved OpenAI runs
internal/
  brokerpolicy/           Exact preapproved grants and retained spending authority
  brokertransport/        Fixed provider HTTPS route and bounded worker responses
  brokervault/            Application-specific macOS Keychain custody
  spend/                  One-use request grants and durable local spend reservations
  spend/apfs/             Descriptor-based macOS broker volume and file identity
  worker/                 Private launch journal and identity-bound supervision
  candidate/              Trusted local checkout preparation, fixture import, and revision readback
  adapters/lima/          Pinned guest transport and systemd lifecycle evidence
  adapters/broker/        Kernel-authenticated local cancellation for approved provider grants
  adapters/subscription/  Vendor-harness subscription sign-in and classified local status
  adapters/beads/         Qualified read-only task-source inspection
  adapters/github/        Public GitHub observations, create-only Git push and draft creation
  activities/             Typed evidence and supervised process operations
  profiles/               Compiles pinned Codex settings and scoped skill files
  context/                Pinned role/skill resolution and cited Git retrieval
  jsoninput/              Bounded strict JSON input shared by commands and profiles
  contracts/              Versioned enrollment, task and evidence contracts
  control/                Enrollment validation and scoped Temporal operations
  operator/               Owner-checked operation protocol and separate two-account notice socket
  dashboard/              Optional local console, owner settings HTTP, and embedded assets
  providerconfig/         Owner-controlled provider metadata and revisioned settings store
  control/launchpolicy/   Host-side authorization of a prepared synthetic run
  policy/                 Embedded OPA rule, measured inputs and decisions
  evidence/               Scoped artifact writes, checksums and lookup
  reviewevidence/         Private offline review artifact validation
  fixture/                Disposable Git repositories and sample inputs
  workflows/              Deterministic admission and fixture workflows
profiles/roles/          Reviewed builder and reviewer definitions
skills/factory/          Explicitly selected factory skill packs
deploy/local/versions.env Pinned Temporal development server versions
docs/
  architecture.md         Accepted design and failure semantics
  fixture.md              Local fixture installation and recovery
  operator.md             Local owner socket setup and supported commands
  operator-console.md     Local browser console setup and operator views
  context.md              Pinned role/context command and its qualification
  worker-fixture.md       Isolated offline process experiment and limits
  candidate-worktree.md   Operator-owned local candidate checkout exercise
  delivery-fixture.md     Scoped Temporal delivery, repair, review input and handoff
  model-gateway-fixture.md  Reproduce native Responses routing and spend admission offline
  managed-launch.md       Operator grant, inspection and authorization evidence
  component-decisions.md  Reuse choices, licenses, and primary sources
  implementation-plan.md  Phase outcomes and stable backlog keys
  backlog.json            Portable issue definitions and dependency graph
  adr/                    Architectural decisions and their status
  research-series.md      Editorial plan
scripts/check_docs.py     Local links, backlog, and ADR checks
scripts/check_go_boundaries.py  Go package import checks
scripts/start-temporal.sh  Pinned loopback development server
scripts/worker-lab.sh      Explicit isolated Lima guest setup
```

## Planned directories

Add these paths when their capabilities land.

```text
internal/
  adapters/               Beads read intake and planned GitHub, harness, gateway and artifact adapters
profiles/                 Further model/tool capability manifests
schemas/                  External manifest/receipt schemas once needed
examples/                 Public task manifests, role definitions, fake worker
test/integration/         Disposable cross-component and fault tests
test/e2e/                 Operator journeys and release qualification
deploy/gateways/          Optional independently scoped model and MCP profiles
```

Package unit tests live beside their Go implementation. Fixture data belongs in package-local `testdata/` or the cross-component test that consumes it. Keep real-provider experiments separate from deterministic CI. Do not place secrets, user worktrees, local Dolt data, Temporal data, or generated evidence in the source tree.

## Dependency rules

- Contracts contain data and invariants, with no SDK, shell, filesystem, or network imports.
- Workflows use deterministic helpers and activity contracts. They do not invoke providers, GitHub, Beads, wall-clock APIs, or process APIs directly.
- Activities call narrow adapter interfaces. Concrete clients and credentials are wired at process entry points, not acquired from global state.
- Worker and provider adapters return typed receipts. They cannot merge PRs, close tasks, or expand their own permissions.
- Optional Linear, Backstage, and research integrations depend on core contracts; the core cannot depend on their availability.
- Add a public `pkg/` API or separate module only when an actual external consumer needs a supported compatibility contract.

The [import checker](../scripts/check_go_boundaries.py) enforces the current boundaries. Extend it as packages acquire new responsibilities. The public package layout remains changeable through the [ADR process](adr/README.md); it is not a promise of a permanent API.

Target repositories may keep project-owned packs under `.factory/skills/`, selected explicitly by the enrolled profile. These source paths are not assumed to be native harness discovery paths. F21 stages reviewed packs into each supported harness's isolated settings directory. No personal configuration or target repository is rewritten merely by enrolling it.

Runtime enrollment, working copies, private task-source settings and generated evidence remain outside this source tree and are scoped by project/repository/run. The active factory release is separate from its candidate checkout when developing itself. [Repository isolation and proving order](repository-isolation.md) defines the required boundaries and acceptance evidence.
