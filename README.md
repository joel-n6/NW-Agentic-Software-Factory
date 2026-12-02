# NW Agentic Software Factory

Open source research into an AI software factory that can pick up a task, build a change, and show the evidence needed to review or ship it. The design lets projects choose from multiple model providers while keeping task ownership, permissions, and publication under separate controls.

**Status: architecture and implementation plan.** This repository currently contains specifications, research, and documentation checks. It has no installable factory runtime or qualified model integrations yet.

The proposed foundation is a Go controller with Temporal for durable runs, isolated workers for model and tool execution, and policy checks before external writes. A local task manifest will support a standalone demonstration. Beads with Dolt is the first external task-source candidate, GitHub is the first publication target, and Linear is an optional planning connector. The plan targets Claude, OpenAI, Gemini, and xAI, with support claims gated on qualification of each route.

One installation must keep work for multiple enrolled repositories separate. After disposable isolation tests, the factory itself is the first real development target. The second application follows recorded factory qualification; its private configuration stays outside this project.

Start here:

- [Architecture](docs/architecture.md) explains task ownership, recovery, permissions, and publishing.
- [Repository isolation and proving order](docs/repository-isolation.md) defines separate work across codebases and factory-first qualification.
- [Component decisions](docs/component-decisions.md) show what to reuse, what to build, and what stays optional.
- [Architecture review](docs/architecture-review.md) compares existing factories and identifies completeness gaps and unnecessary release coupling.
- [Implementation plan](docs/implementation-plan.md) and [backlog](docs/backlog.json) define the work and release criteria.
- [Gateway evaluation](docs/gateway-evaluation.md) prioritizes portable model/tool access, skills, and managed harness settings.
- [Research series](docs/research-series.md) follows the questions, experiments, and results that shape the project.
- [ADRs](docs/adr/README.md), [repository structure](docs/repository-structure.md), and [engineering practices](docs/engineering.md) guide implementation and review.

Run the documentation checks with Python 3.9 or later: `make check`. See [Contributing](CONTRIBUTING.md) for review expectations and [Security](SECURITY.md) for private reporting.

An independent [NW Agentic](https://nwagentic.ai/) project. Licensed under [Apache-2.0](LICENSE). See [NOTICE](NOTICE).
