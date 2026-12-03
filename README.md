# NW Agentic Software Factory

Open source research into an AI software factory that can pick up a task, build a change, and show the evidence needed to review or ship it. The design lets projects choose from multiple model providers while keeping task ownership, permissions, and publication under separate controls.

**Status: the local fixture, pinned context resolver and optional read-only Beads intake are implemented.** It admits synthetic tasks to Temporal, runs a deterministic worker, and records inspectable evidence across two disposable repositories. The read-only context command resolves reviewed roles, skills, and cited Git sources. An enrolled Temporal worker can supervise a fixed process in Lima and recover its original launch after a restart. A separate native fixture launches Codex against a synthetic responder. It supports host and project capacity limits and an operator grant for a prepared read-only run. A supervised Codex worker has also completed one public coding task through a spend-limited OpenAI gateway. The standalone alpha remains in development. [First live gateway result](docs/model-gateway-fixture.md#first-live-gateway-result)

The planned alpha extends the fixture to PostgreSQL-backed Temporal and isolated coding tasks governed by host policy. The first host qualification target is macOS arm64 with Lima Linux guests. Beads with Dolt is the first optional external task source and read-only intake is qualified. GitHub Issues is the public planning surface, and GitHub is the first publication target. Linear is optional. The alpha needs one qualified live route. A spend-enforcing model gateway is the first planned path. Independently qualified direct access can also satisfy the gate. MCP and shared gateway operation qualify separately. Claude Code follows before beta, then Gemini and xAI. Reviewed local Git bundle handoff is available. Publishing a draft PR for human merge is still being qualified. [Live route decision](docs/adr/0011-gateway-first-live-qualification.md)

On the tested macOS arm64 host, one installed factory ran two disposable repositories in the same project and in separate projects. Linked worktrees shared one ownership claim. Each repository handed off its own verified bundle and exported its own redacted evidence. The factory itself is the first real development target. Its protected self-development and release trial comes before a second application. [Repository isolation results](docs/repository-isolation.md#installation-wide-ownership)

Start here:

- Try the signed macOS arm64 candidate or rebuild it from source. Its archive completed a two-project installation check. [Verified candidate](docs/release-candidate-attestations.md) · [Distribution guide](docs/distribution.md)
- [Run the local fixture](docs/fixture.md#start-the-fixture) to submit a task, restart the controller, and read the result. The [support matrix](docs/fixture.md#pinned-support-matrix) lists the tested profiles and remaining release checks.
- [Test the optional model gateway offline](docs/model-gateway-fixture.md) to see a failed upstream request retain its spend reservation across restarts.
- Exercise a public Python CLI change with a synthetic provider. Inspect the rejected candidate, authorize a repair and restore its verified Git bundle. [Installed delivery walkthrough](docs/delivery-fixture.md#deliver-an-enrolled-public-python-file-through-the-synthetic-route)
- [Run the isolated worker fixture](docs/worker-fixture.md) to inspect launches, retries, and confirmed stops.
- [Authorize a prepared fixture launch](docs/managed-launch.md) and inspect its policy receipt.
- [Prepare a native Codex profile](docs/native-profiles.md) for a scoped launch using reviewed Git inputs.
- [Assemble pinned roles and context](docs/context.md) without a model or external service.
- [Inspect ready beads and exact issues](docs/beads-intake.md) on the qualified local Dolt profile.
- [Architecture](docs/architecture.md) explains task ownership, recovery, permissions, and publishing.
- [Repository isolation and proving order](docs/repository-isolation.md) defines separate work across codebases and factory-first qualification.
- [Component decisions](docs/component-decisions.md) show what to reuse, what to build, and what stays optional.
- [Architecture review](docs/architecture-review.md) records the comparison and the disposition of its seven findings. [ADR-0010](docs/adr/0010-lean-release-and-community-planning.md) records the final release boundary.
- [Implementation plan](docs/implementation-plan.md) and [backlog](docs/backlog.json) define the work and release criteria.
- [Gateway evaluation](docs/gateway-evaluation.md) prioritizes portable model/tool access, skills, and managed harness settings.
- [Research series](docs/research-series.md) follows the questions, experiments, and results that shape the project.
- [ADRs](docs/adr/README.md), [repository structure](docs/repository-structure.md), and [engineering practices](docs/engineering.md) guide implementation and review.

Run `make check` for the documentation, `make check-go` for Go checks, and `make check-go-deps` for dependency checks. See [Contributing](CONTRIBUTING.md) for review expectations and [Security](SECURITY.md) for private reporting.

An independent [NW Agentic](https://nwagentic.ai/) project. Licensed under [Apache-2.0](LICENSE). See [NOTICE](NOTICE).
