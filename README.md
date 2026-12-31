# NW Agentic Software Factory

Open source research into an AI software factory that can pick up a task, build a change, and show the evidence needed to review or ship it. The design lets projects choose from multiple model providers while keeping task ownership, permissions, and publication under separate controls.

The optional [factory operator console](docs/operator-console.md) shows run history and pending reviews across local repository enrollments. Run `factory gui --demo` from a current build to try it with sample data.

The optional [macOS credential broker](docs/credential-broker.md) connects an OpenAI provider once and serves preapproved worker requests under an aggregate spending cap.

Open the reviewer report for the exact delivery attempt to see which checks need attention and inspect the verified Git diff. [Reviewer report](docs/operator.md#read-the-reviewer-report)

We follow recommendations from DORA (DevOps Research and Assessment) in developing the factory. We ask people and coding agents to work in small batches, integrate changes frequently on protected `main`, and use automated tests for fast feedback. Our engineering guide explains how we apply these practices and which delivery outcomes we can measure. [DORA practices in the factory](docs/engineering.md#dora-practices-in-the-factory)

![DORA’s trunk-based development timeline. Release lines 1.0.x and 1.1.x branch from trunk, with bug fixes merged back into trunk.](docs/images/dora-trunk-based-development.svg)

*DORA’s example shows how release fixes reach trunk. In the factory, changes reach protected `main` through pull requests.* Graphic by DORA / Google LLC, reproduced unchanged. [Trunk-based development](https://dora.dev/capabilities/trunk-based-development/) · [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)

**The first standalone alpha is available.** [Download v0.1.0-alpha.1](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/releases/tag/v0.1.0-alpha.1) for Apple silicon Macs. This signed build completed one reviewed public coding task through the spend-limited OpenAI broker, handed off the verified Git bundle, and passed PostgreSQL backup and restore drills. The broker is built separately from source. This is an early research release for disposable or public repositories. The support matrix lists the tested configurations and known limits. [Support matrix](docs/fixture.md#pinned-support-matrix)

The factory uses Temporal for run history, Lima for isolated workers, and reviewed Git sources for roles, skills, and context. Native task manifests work on their own. Beads with Dolt is optional and has a qualified read-only profile. GitHub Issues is the public planning surface, GitHub draft publication is an optional preview, and Linear is optional. The alpha needs one qualified live route. The owner accepted the OpenAI route through the macOS credential broker for small, single-file tasks with tools disabled. [Evidence and limits](docs/credential-broker.md#first-live-broker-result) Direct access, MCP, shared gateways, and other provider families follow their own qualification paths. [Live route decision](docs/adr/0011-gateway-first-live-qualification.md)

On the tested macOS arm64 host, one installed factory ran two disposable repositories in the same project and in separate projects. Linked worktrees shared one ownership claim. Each repository handed off its own verified bundle and exported its own redacted evidence. The factory itself is the first real development target. Its protected self-development and release trial comes before a second application. [Repository isolation results](docs/repository-isolation.md#installation-wide-ownership)

Start here:

- Verify and install the signed macOS arm64 candidate or rebuild it from source. [Verified candidate](docs/release-candidate-attestations.md) · [Distribution guide](docs/distribution.md)
- Submit a deterministic task, restart the controller, and read the result. [Credential-free quickstart](docs/fixture.md#start-the-fixture)
- [Test the optional model gateway offline](docs/model-gateway-fixture.md) to see a failed upstream request retain its spend reservation across restarts.
- Exercise a public Python CLI change with a synthetic provider. Inspect the rejected candidate, authorize a repair and restore its verified Git bundle. [Installed delivery walkthrough](docs/delivery-fixture.md#deliver-an-enrolled-public-python-file-through-the-synthetic-route)
- [Run the isolated worker fixture](docs/worker-fixture.md) to inspect launches, retries, and confirmed stops.
- [Authorize a prepared fixture launch](docs/managed-launch.md) and inspect its policy receipt.
- [Prepare a native Codex profile](docs/native-profiles.md) for a scoped launch using reviewed Git inputs.
- [Assemble pinned roles and context](docs/context.md) without a model or external service.
- [Inspect ready beads and exact issues](docs/beads-intake.md) on the qualified local Dolt profile.
- [Check optional profile support](docs/optional-profiles.md) before enabling an integration.
- [Architecture](docs/architecture.md) explains task ownership, recovery, permissions, and publishing.
- [Repository isolation and proving order](docs/repository-isolation.md) defines separate work across codebases and factory-first qualification.
- [Component decisions](docs/component-decisions.md) show what to reuse, what to build, and what stays optional.
- [Architecture review](docs/architecture-review.md) records the comparison and the disposition of its seven findings. [ADR-0010](docs/adr/0010-lean-release-and-community-planning.md) records the final release boundary.
- [Behavioral verification and continuous learning](docs/behavioral-verification.md) is planned after unattended operation. The first journeys cover provider status after restart, switching repositories and recovering an interrupted review.
- [Implementation plan](docs/implementation-plan.md) and [backlog](docs/backlog.json) define the work and release criteria.
- [Gateway evaluation](docs/gateway-evaluation.md) prioritizes portable model/tool access, skills, and managed harness settings.
- [Research series](docs/research-series.md) follows the questions, experiments, and results that shape the project.
- [ADRs](docs/adr/README.md), [repository structure](docs/repository-structure.md), and [engineering practices](docs/engineering.md) guide implementation and review.

Run `make check` for the documentation, `make check-go` for Go checks, and `make check-go-deps` for dependency checks. See [Contributing](CONTRIBUTING.md) for review expectations and [Security](SECURITY.md) for private reporting.

An independent [NW Agentic](https://nwagentic.ai/) project. [Project credits](CREDITS.md) name the people and projects behind the factory’s software and design. Licensed under [Apache-2.0](LICENSE). See [NOTICE](NOTICE).
