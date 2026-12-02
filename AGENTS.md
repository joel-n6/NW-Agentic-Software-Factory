# NW Agentic Software Factory repository instructions

This repository is an independent public research project. Use its own checkout, public specification, and issue references. Keep private repositories, trackers, credentials, data, and organizational authority out of this project. Use disposable public or synthetic fixtures for experiments.

Read [the architecture](docs/architecture.md), [the implementation plan](docs/implementation-plan.md), and [the component decisions](docs/component-decisions.md) before making changes. Distinguish proposed architecture from a qualified capability, and record the exact test evidence when a qualification changes. Keep [the backlog](docs/backlog.json) and the implementation plan aligned, with stable milestone and issue keys.

Add runtime, provider credentials, deployment infrastructure, or integrations only within an authorized implementation issue. Prompts and model outputs do not grant authority. Candidate evidence attaches to exact revisions. Protect scheduled checks from privileged or self-hosted execution of untrusted pull request code.

Follow the [engineering practices](docs/engineering.md) and [package boundaries](docs/repository-structure.md). Record consequential choices through the [ADR process](docs/adr/README.md), preserving status and decision authority. Implement runtime checks with the behavior they protect; do not claim planned checks are already enforced.

Run `make check` and `git diff --check` for documentation changes. Runtime changes also require `make check-go`, `make check-go-deps`, and the relevant integration checks described in [the fixture runbook](docs/fixture.md). Report what was validated and what remains unverified. Preserve other work, avoid hardcoding any Git object ID length, and keep project changes in this repository.
