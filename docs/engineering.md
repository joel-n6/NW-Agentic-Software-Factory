# Engineering practices

Run `make check` for documentation and its regression tests, and `git diff --check` for whitespace. Runtime changes use `make check-go`, `make check-go-deps`, and focused tests of the affected behavior. Add new runtime gates with the backlog issue they protect.

## Changes and decisions

Start from a reproducible problem and an acceptance criterion. Keep changes small enough to review, preserve unrelated work, and prefer an existing dependency or local abstraction when it satisfies the need. Use an [ADR](adr/README.md) for consequential changes to ownership, persistence, authority, protocols, public contracts, or required dependencies. Routine fixes do not need ADRs.

Every PR explains observable behavior, relevant validation, compatibility effects, and remaining limitations. An independent reviewer checks the actual candidate and its acceptance criteria. A new candidate requires fresh evidence for affected checks. Tests and reviews support permission decisions; they cannot grant authority. Releasing or merging requires the repository's configured policy, which may preauthorize bounded work.

## Code and contracts

- Follow the [package boundaries](repository-structure.md). Keep orchestration deterministic and external effects explicit. Avoid speculative interfaces and a generic framework before a second real use case.
- Validate configuration and external input at ingress. Version serialized contracts; reject unknown incompatible versions before writes. Preserve opaque provider and Git identifiers without assuming lengths.
- Use typed errors that distinguish rejection, retryable failure, cancellation, and unknown outcome. Preserve causes and correlation IDs; never silently turn missing evidence or usage into success or zero.
- Bound time, concurrency, retries, output size, and resource use. Pass cancellation explicitly, close owned resources, and prove process termination separately from a cancellation request.
- Treat an external effect as a reconciliation problem. Persist intent, supply supported preconditions, and read back ambiguous results. Do not imply exactly-once side effects from workflow durability.
- Keep logs useful and redacted. Record task/run/attempt/launch/effect identity, exact revision, and pinned configuration; exclude credentials and private prompt contents by default.

## Tests and CI

Use deterministic fake workers by default. Add tests for behavior and invariants, not assertions that merely copy implementation. A defect fix should add a focused regression when its failure can be reproduced.

| Layer | Required evidence when implemented |
| --- | --- |
| Pure contracts and policy | Table-driven boundary cases, denied actions, malformed input; fuzz parsers where useful |
| Temporal workflows | SDK workflow tests, replay of representative histories, timers/retries/signals, worker-version compatibility |
| Adapter contracts | Disposable target, exact version/topology, typed errors, conditional writes, duplicate and unknown outcomes |
| Worker lifecycle | Launch failure, lost receipt, descendant process, timeout, cancellation, host loss, bounded output |
| Delivery | Changed SHA, independent verifier/reviewer, repair limit, permitted draft with reserved merge, stale/failed checks |
| Release | Clean-clone fixture, persistence/recovery, supported platforms, exact published revision and artifacts |

Go CI runs formatting, module checks, package boundary checks, `go vet`, and race tests. The dependency job checks known vulnerabilities and license compatibility. Pin the Go toolchain, modules, Actions, images, and harness versions used for qualifications. Run meaningful integration checks separately when they need services. Public PR CI uses disposable hosted runners, read-only permissions, and no production or provider credentials. Live-provider evaluation is explicit, budgeted, and reports nondeterminism separately from core correctness.

## Dependencies, compatibility, and releases

Before adding a dependency, check maintenance, license, transitive cost, security exposure, and the behavior it replaces. Record material choices in ADRs. Keep lockfiles and qualified version tuples; update deliberately and rerun affected contract tests. Add vulnerability and license scanning with the first runtime dependency set.

Changes to durable histories, schemas, or stored records need an upgrade and recovery plan tested on disposable data. Do not reset a user's Beads/Dolt store or silently rewrite external state. Backups count as useful only after a restore test. Workflow changes must account for in-flight histories before deployment.

Use pre-release versions until the applicable phase acceptance passes. A release records its source revision, supported tuples, checks, known limits, migration/recovery instructions, artifact checksums, and dependency inventory. Produce an SBOM and provenance for distributed runtime artifacts. Use the [manual candidate workflow and verification procedure](release-candidate-attestations.md) to exercise distribution before release. Release binaries, adapters, and optional profiles only with the support claims their evidence establishes. The local fixture is available for evaluation. Release and supported runtime claims require their corresponding qualification.
