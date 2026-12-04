# Engineering practices

Run `make check` for documentation and its regression tests, and `git diff --check` for whitespace. Runtime changes use `make check-go`, `make check-go-deps`, and focused tests of the affected behavior. Add new runtime gates with the backlog issue they protect.

## DORA practices in the factory

We follow DORA’s software delivery recommendations when people or agents change the factory. Three practices guide everyday work.

- Give a task one observable outcome that can be tested and reviewed on its own. If a feature needs several PRs, make each safe to merge while the rest is in progress. [Working in small batches](https://dora.dev/capabilities/working-in-small-batches/)
- Use short-lived branches and integrate ready changes into protected `main` frequently. When several agents have open PRs, review and land completed dependencies before starting more work on top of them. [Trunk-based development](https://dora.dev/capabilities/trunk-based-development/)
- Run fast, deterministic checks on each PR. If an integrated change breaks the build, prioritize a fix or revert. The offline fixtures give contributors feedback without model credentials. [Continuous integration](https://dora.dev/capabilities/continuous-integration/) · [Tests and CI](#tests-and-ci)

![A deployable trunk with 1.0.x and 1.1.x release lines. Dashed arrows show bug fixes flowing between a release line and trunk.](images/dora-trunk-based-development.svg)

*DORA’s typical trunk-based development timeline.* The release lines illustrate how a fix can reach the next version. A factory contributor integrates that fix through a reviewed pull request to protected `main`. Graphic by DORA / Google LLC, reproduced unchanged. [Original diagram and explanation](https://dora.dev/capabilities/trunk-based-development/) · [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)

### Measuring delivery

Use DORA’s five delivery metrics to improve one application or service over time. Change lead time runs from commit to production. Deployment frequency counts production deployments over a stated period. Failed deployment recovery time runs from a failed deployment to restored service. Change fail rate is the share of deployments that need immediate intervention. Deployment rework rate is the share of deployments made in unplanned response to a production incident. Interpret these measures together and in the context of the service. [DORA’s software delivery performance metrics](https://dora.dev/guides/dora-metrics/)

A community GitHub Release tells us when a version became available. Its timestamp can support release frequency and commit-to-publication time. To measure production outcomes for the factory or an enrolled application, identify its production environment and use its deployment, incident, and recovery records. Count one deployment spanning several repositories once for that service. Leave unavailable outcomes unknown.

For the factory’s research, time to a verified handoff, repair attempts, operator effort, and model cost help explain where work slows down. Report them alongside the task and repository that produced them. [Manual comparison protocol](manual-comparison.md#experimental-protocol)

## Changes and decisions

Start from a reproducible problem and an acceptance criterion. Keep changes small enough to review, preserve unrelated work, and prefer an existing dependency or local abstraction when it satisfies the need. Use an [ADR](adr/README.md) for consequential changes to ownership, persistence, authority, protocols, public contracts, or required dependencies. Routine fixes do not need ADRs.

Every PR explains observable behavior, relevant validation, compatibility effects, and remaining limitations. An independent reviewer checks the actual candidate and its acceptance criteria. A new candidate requires fresh evidence for affected checks. Tests and reviews support permission decisions; they cannot grant authority. Releasing or merging requires the repository's configured policy, which may preauthorize bounded work.

### Acceptance review pilot

On December 3, 2026, an independent reviewer evaluated the factory's reviewer
report against criteria set before inspection. The focused Go and Python
tests passed. An existing two-attempt fixture exposed one missed requirement.
The first verifier had run and rejected the change, but the report could only
say its outcome was unconfirmed. The durable stage also allows a rejection
before dispatch, so changing the label alone would have misled reviewers.

The corrected report checks the exact retained worker receipt. In the installed
synthetic trial, the first candidate showed **failed** with that receipt and
**unconfirmed** when the fixture temporarily removed it. The second candidate's
unified diff applied to the reviewed base and matched the diff after handoff.
Removing its bundle made the diff unavailable. Reading the reports preserved
the workflow activities, spending reservations and worker receipts.

Reproduce this case on the [prepared disposable guest](model-gateway-fixture.md)
with `python3 -I scripts/check-supervised-gateway.py "$lima_home" "$agentgateway" --public-task-review-source`.
This pilot supports using an independent acceptance pass
on further changes that affect reviewer trust. Measure additional findings and
review effort before making it a required role. The factory's protected
self-development and release qualification remains a separate F27 outcome.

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
