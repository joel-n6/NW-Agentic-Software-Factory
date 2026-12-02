# ADR-0007: Independent model and MCP gateway profiles

Status: Accepted
Date: 2026-12-01
Decision authority: Maintainer-delegated architecture finalization on 2026-12-01; see ADR-0010. Implementation and qualification remain pending.

## Context

The factory should keep model and tool access portable across coding harnesses. Direct per-worker integrations duplicate secrets, routing and audit configuration. A mandatory enterprise gateway platform would add cost before the standalone fixture works.

## Decision

Define separate model and MCP route contracts in Phase 2. Evaluate the Apache-2.0 Agentgateway engine for both, in separate processes or containers with distinct credentials, policy, egress, administration and failure handling. Use native model dialects first and a synthetic read-only MCP upstream. Keep the managed deployment optional; when selected, its routes are mandatory and failures cannot trigger direct bypass. Temporal remains the orchestrator. Deterministic effect adapters retain publication and task closure authority.

The [evaluation](../gateway-evaluation.md) defines transport/authentication limits, resource authorization, evidence and test cases. F22 and F23 establish independent route results. [ADR-0011](0011-gateway-first-live-qualification.md) plans the F22 model gateway as the first live qualification. A qualified F30 direct route can also meet the alpha route requirement. The credential-free fixture uses neither gateway and F24 separately qualifies sharing across harnesses and hosts. No runtime support is established by accepting this direction.

## Alternatives

Direct provider access remains an independently qualified option under F30. LiteLLM is a model fallback if essential Agentgateway behavior fails. ContextForge is an MCP fallback when registry/administration needs justify it. Building custom proxies would duplicate protocol maintenance. One combined privileged service would couple two credential and failure domains. Mandatory Kubernetes, automatic service crawling, and blanket SaaS exposure are unnecessary for the initial work.

## Consequences

The optional profile adds two services and concentrates upstream credentials. Qualification must cover native protocol fidelity, denied paths/models/resources, attribution, revoked credentials, cached discovery, outage, and bounded retries. MCP tool-name rules alone cannot establish resource scope. Responses HTTP and WebSocket are distinct capabilities. Provider subscriptions require separate supported auth qualification. A central gateway does not govern native shell or filesystem access by itself.

## Evidence and revisit conditions

[ADR-0010](0010-lean-release-and-community-planning.md) records the finalization authority and release boundary. Acceptance selects the design; it does not claim implementation or qualification.

See [Agentgateway](https://github.com/agentgateway/agentgateway), [native API types](https://agentgateway.dev/docs/standalone/latest/documentation/llm/api-types/), [MCP authorization](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/security/authorization/mcp-authz/), [Uber's MCP design](https://www.uber.com/us/en/blog/designing-mcp-gateway/), and F22/F23/F24 in the [plan](../implementation-plan.md). Revisit the engine if a required semantic or policy test fails, a necessary feature is unavailable under the selected open-source license, or the measured operating burden exceeds value. Keep each route unqualified until its evidence exists.
