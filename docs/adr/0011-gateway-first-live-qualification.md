# ADR-0011: Qualify the first live route through a spend-enforcing model gateway

Status: Accepted
Date: 2026-12-01
Decision authority: Joel Nelson approved qualifying a verified gateway route first and keeping direct access as a separate qualification.

## Context

The supervised Codex fixture already exercises the pinned native CLI with synthetic responses. A live route needs independently attributable results and an enforceable spending bound before paid requests can be sent. A process deadline, local output limit, provider budget alert, or post-response usage count alone cannot bound the aggregate cost of accepted requests.

## Decision

F03 supplies the credential-free native supervisor. F22 evaluates the planned first live route through a separately scoped model gateway on that worker. Start with native Codex Responses HTTP and a pinned gateway engine. Use the smallest configuration that passes the protocol, isolation and spend tests. The worker receives a credential limited to the approved route and current launch. The gateway holds the upstream API credential. The worker cannot reach a direct provider endpoint, and a denial or outage fails closed.

Before each paid dispatch, the gateway or a separately enforced admission boundary must durably and atomically reserve the request's worst-case billable cost against a shared cap. Pin the model, request envelope, supported billable input and output limits, pricing basis and retry policy. Refuse a route or request when a finite conservative maximum cannot be established. Count prior confirmed spend and all open or unresolved reservations across concurrent requests, attempts and retries. A retry acquires separate coverage before any additional upstream charge is possible. Deduplicate exact replays and reconcile ambiguous outcomes. Unknown usage retains the full reservation until independently reconciled. Expiry, timeout, cancellation, worker exit and missing usage do not release it.

Qualify the exact tuple by reconciling supervisor, gateway and independently attributable upstream evidence for the provider result and its charge or conservative retained reservation. Prove denial at the cap, races, restart, lost responses, retry, cancellation and unknown usage using a synthetic upstream before the narrowly approved paid experiment. A usage estimate or unverified model result cannot establish qualification.

F11 requires one qualified live route plus a reviewed live task on a disposable public repository and an exact, verifiable candidate bundle. F22 is the first planned qualification. A passing F22 gateway route or an independently qualified F30 direct route can satisfy the live route requirement. F23 independently evaluates MCP, F24 covers shared gateway deployment, and F20 covers cross-host project and provider quotas. The deterministic fixture needs none of those services. [Implementation plan](../implementation-plan.md)

## Alternatives

Direct API access remains worth testing. Its path must demonstrate its own dispatch-time limits and egress, authentication and lifecycle evidence without relying on results from the gateway. A credential-wide provider budget alert or usage counter is insufficient evidence for a hard bound. Requiring a shared or multihost deployment would add unrelated readiness gates before the first live task.

## Consequences

The first planned live work uses a scoped model gateway. The worker and orchestration contracts stay portable. The project can reject an engine that cannot enforce the required route or budget and assess another pinned implementation. Model gateway qualification grants no MCP, publication, merge, task-closure or release authority. F27 still gates factory self-development and adoption by the next application.

## Evidence and revisit conditions

This decision establishes the planned order and evidence required for both routes. The [first live trial](../model-gateway-fixture.md#first-live-gateway-result) met this route criterion for one fixed, tools-disabled public coding projection using a conservative retained reservation. Record the exact implementation, failure-drill evidence, credential boundaries, request and spend reconciliation, and independently verified result in F22 or F30. A protected review and same-revision activation remain part of F27. Revisit the selected engine or transport if native fidelity, scoped credentials, a finite spend bound or independent reconciliation cannot be proved. [Gateway evaluation](../gateway-evaluation.md) · [Gateway separation](0007-independent-gateways.md) · [First release boundary](0010-lean-release-and-community-planning.md) · [Worker authority](0004-worker-and-publication-boundaries.md)
