# Repository structure

Keep one repository and, when implementation starts, one Go module. Separate deterministic decisions from external effects and isolate integrations behind narrow contracts. Create packages when they acquire real behavior; empty service scaffolds and generic plugin frameworks are not a prerequisite.

## Present layout

```text
README.md                 Project entry point and truthful capability status
LICENSE, NOTICE           Apache-2.0 terms and attribution
CONTRIBUTING.md            Contribution and validation workflow
SECURITY.md               Private reporting procedure
AGENTS.md                 Instructions for agents working in this repository
.github/                  Issue/PR templates and unprivileged documentation CI
docs/
  architecture.md         Accepted design and failure semantics
  component-decisions.md  Reuse choices, licenses, and primary sources
  implementation-plan.md  Phase outcomes and stable backlog keys
  backlog.json            Portable issue definitions and dependency graph
  adr/                    Architectural decisions and their status
  research-series.md      Editorial plan
scripts/check_docs.py     Local links, backlog, and ADR checks
```

## Implementation layout

These paths are a placement plan, not existing runtime components. F01 introduces the minimum needed for the first fixture; later issues add their own packages.

```text
cmd/factory/              Operator CLI: parse, validate, invoke control service
cmd/factoryd/             Controller composition and process lifecycle
cmd/factory-worker/       Worker supervisor entry point
internal/
  contracts/              Versioned task, attempt, receipt, and evidence types
  control/                Enrollment, authenticated commands, authorization
  workflows/              Deterministic Temporal orchestration
  activities/             Temporal bridges to typed effect operations
  worker/                 Launch journal, process supervision, cancellation
  context/                Cited context assembly and content digests
  policy/                 Policy inputs, evaluation, and verdict records
  evidence/               Artifact manifests, checksums, and evidence lookup
  adapters/               Beads, GitHub, model/harness, gateway-config and artifact-store adapters
  profiles/               Reviewed profile resolution and native configuration materialization
profiles/                 Versioned role/model/tool capability manifests
skills/factory/           Factory-owned skill packs, added with F04
policies/                 Versioned Rego policies and policy tests
schemas/                  External manifest/receipt schemas once needed
examples/                 Public task manifests, role definitions, fake worker
test/integration/         Disposable cross-component and fault tests
test/e2e/                 Operator journeys and release qualification
deploy/local/             Pinned evaluation/persistent profiles and runbooks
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

F01 must translate the relevant rules into import-boundary checks as code appears. The public package layout remains changeable through the [ADR process](adr/README.md); it is not a promise of a permanent API.

Target repositories may keep project-owned packs under `.factory/skills/`, selected explicitly by the enrolled profile. These source paths are not assumed to be native harness discovery paths. F21 stages reviewed packs into each supported harness's isolated settings directory. No personal configuration or target repository is rewritten merely by enrolling it.

Runtime enrollment, working copies, private task-source settings and generated evidence remain outside this source tree and are scoped by project/repository/run. The active factory release is separate from its candidate checkout when developing itself. [Repository isolation and proving order](repository-isolation.md) defines the required boundaries and acceptance evidence.
