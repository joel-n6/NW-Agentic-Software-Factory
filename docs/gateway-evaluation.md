# Gateways and portable factory capabilities

**Status: Accepted direction for the first live route and independent gateway profiles.** The credential-free Codex fixture is implemented. The [live clamp trial](model-gateway-fixture.md#first-live-gateway-result) exercised one spend-limited text route with Codex and OpenAI. [ADR-0011](adr/0011-gateway-first-live-qualification.md) This evaluation informs [ADR-0007](adr/0007-independent-gateways.md), [ADR-0008](adr/0008-versioned-harness-profiles.md), and the [implementation plan](implementation-plan.md).

## Recommendation

Qualify one model gateway route as the first live path in F22. Keep the MCP pilot, optional direct access and shared gateway rollout separate. The local synthetic fixture runs without a gateway. Keep Temporal responsible for durable work. A gateway routes and governs requests; it does not replace task admission, worker supervision, review, or reconciliation.

Evaluate **Agentgateway** first for both profiles. Reusing its standalone engine could avoid maintaining two gateway products. Run model and tool traffic in separate processes or containers with separate credentials, policies, network access, administration, and failure handling. No Kubernetes installation is required for this evaluation. Agentgateway is Apache-2.0 and documents native model routes and MCP authorization. These are reasons to test it, not evidence that the factory's required behavior already works. [Repository and license](https://github.com/agentgateway/agentgateway) · [Standalone documentation](https://agentgateway.dev/docs/standalone/latest/documentation/)

Use **LiteLLM's MIT core** as the model fallback if Agentgateway fails an essential route. Consider **ContextForge, Apache-2.0**, for MCP if a richer registry or management interface earns its added operational cost. ToolHive is another credible choice for isolated MCP server lifecycle. Do not install all of them by default. Compare exact open-source distributions, their security advisories, and required features; hosted or enterprise editions do not count as available core functionality. [LiteLLM](https://github.com/BerriAI/litellm) · [ContextForge](https://github.com/IBM/mcp-context-forge) · [ToolHive](https://github.com/stacklok/toolhive)

## What transfers from Uber

The supplied podcast excerpt makes a useful architectural point: keep shared capabilities independent of a particular model or harness. Uber's published MCP design separates its registry from request execution and leaves discovered tools disabled until owners enable them. Its crawler, service-mesh integrations, and company-wide discovery solve a much larger installation's problems. We can begin with reviewed Git manifests and explicit enrollment. [Uber MCP design](https://www.uber.com/us/en/blog/designing-mcp-gateway/)

The [episode transcript](https://softwareengineeringdaily.com/wp-content/uploads/2026/11/SED1984-Uber-Software-Factory.txt) describes shared model and MCP gateways, central and team skills in a shared repository, a harness wrapper, and a context graph. We carry over those capability boundaries. The two repository ownership scopes below are our adaptation for a reusable factory and independently maintained application repositories. Uber's [factory article](https://www.uber.com/us/en/blog/efficient-software-factory/) also motivates retrieving relevant organizational relationships. Our first context query uses cited Git metadata; a graph store must earn its place through an experiment.

## Model gateway: one control point, several native protocols

The gateway can centralize approved upstream routes, credential brokerage, request attribution, rate controls, and observed usage. Preserve provider-native protocols first. An endpoint labeled OpenAI-compatible does not prove equivalence for Responses, streaming, tool results, reasoning state, or errors. LiteLLM, for example, documents routes that translate Responses through Chat Completions unless native forwarding is explicitly selected. [Native Responses behavior](https://docs.litellm.ai/docs/response_api_native_passthrough)

| Harness or model family | First qualification target | Important limit |
| --- | --- | --- |
| Claude Code / Claude | Native Anthropic Messages, required headers and SSE events | Beta features and authentication modes need separate checks. A gateway does not establish that every model works well or is supported in Claude Code. |
| Codex / OpenAI | Native Responses with API credentials and HTTP streaming | Agentgateway currently documents HTTP POST Responses, not Responses WebSocket. Qualify compaction or other auxiliary endpoints required by the chosen harness. Realtime WebSocket support is a different capability. |
| Gemini | A supported Gemini harness or headless adapter using native Gemini requests | Pin the actual harness/model/auth route. Do not infer compatibility with current models from an older Gemini CLI recipe. |
| Grok / xAI | A qualified harness and the supported xAI API dialect | A consumer subscription and API access are different modes. An API-compatible request is not a complete coding-agent qualification. |
| Open-weight models | One explicitly selected server/model/protocol combination | Tool behavior, context limits, usage reporting, and model licensing remain specific to the selected combination. |

Sources: [Claude gateway protocol](https://code.claude.com/docs/en/llm-gateway-protocol), [Agentgateway Claude Code integration](https://agentgateway.dev/docs/standalone/latest/integrations/llm/clients/claude-code/), [Codex integration](https://agentgateway.dev/docs/standalone/latest/integrations/llm/clients/codex/), [Responses transport](https://agentgateway.dev/docs/standalone/latest/documentation/llm/api-types/responses/), [native Gemini](https://agentgateway.dev/docs/standalone/latest/documentation/llm/api-types/gemini/), [xAI APIs](https://docs.x.ai/developers/model-capabilities/text/comparison).

Some vendors document subscription-forwarding modes. Treat each as a separate, explicitly enabled identity and credential contract. The initial managed pilot uses API credentials. A central gateway cannot make an unsupported login or billing mode portable, and personal subscription tokens do not belong in a shared worker environment. Model inference routing does not automatically cover login, telemetry, plugin downloads, MCP, or other harness traffic. [Codex gateway modes](https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway) · [Claude connection modes](https://code.claude.com/docs/en/llm-gateway-protocol)

For every route, pin the harness and gateway versions, protocol, authentication mode, approved endpoint, requested model, and policy digest. Record the returned model identity where available; disclose unknowns and mutable provider aliases. The worker receives a narrowly scoped gateway credential, not model administration or general upstream credentials. Establish attribution from verified identity, not a worker-supplied project header.

Explicitly reject unapproved HTTP methods and paths, upstreams, model IDs, and endpoint overrides. Agentgateway's simplified `llm` routing can forward unmatched paths through passthrough. Use explicit route matches and prove default denial instead of copying a permissive integration example. Opaque passthrough does not apply request-body LLM guardrails; use it only when the required route/model policy is independently enforceable. No arbitrary catch-all proxy is part of this design. [Routing](https://agentgateway.dev/docs/standalone/latest/documentation/llm/about/) · [Passthrough](https://agentgateway.dev/docs/standalone/latest/llm/api-types/passthrough/)

Replay the same synthetic conversation at the gateway and reference upstream to check headers, tool-call/result IDs, error shape, streaming, partial output, timeouts, rate limits, cancellation and usage/cache fields. Pin one retry owner. Retrying a worker or Activity cannot implicitly send another billable request. A model change starts a new, attributable attempt. An unavailable route fails closed.

### Pre-dispatch spend admission

Use the smallest enforceable reservation mechanism at the gateway or an independently enforced boundary in front of its upstream dispatch. Pin the effective route, priced dimensions, pricing basis and conservative maximum charge for the exact request. Enforce bounds on billable input and output, including enabled ancillary costs. Deny request classes without a provable maximum.

Use a dedicated spend pool or prove every charge-capable path in the authorized pool shares one reservation ledger. Persist the reservation atomically before sending upstream. Confirmed spend plus open and unresolved reserves plus the proposed maximum must fit under the authorized cap across all concurrent requests, launches and attempts in the pool. An exact replay reconciles the original dispatch and reservation. Each retry that could incur another charge needs fresh coverage. Deny dispatch when budget state is unknown or the ledger has an unresolved restore gap. Expiry, cancellation, lost responses and missing usage retain the conservative amount pending independent reconciliation.

Agentgateway documents response-time charging for per-key budgets. The request that crosses the threshold can finish, and a response without the required usage unit incurs no budget charge. That behavior makes those counters insufficient for F22's admission policy. [Agentgateway budget behavior](https://agentgateway.dev/docs/standalone/latest/documentation/llm/cost-controls/budget-limits/#how-per-key-budgets-work)

Prove races at the cap, retry, restart, denial, cancellation, unknown usage and ambiguous completion with a synthetic upstream before the approved paid trial. Record an independently verified native result and correlate supervisor, gateway and upstream request evidence. Reconcile the charge or retain its conservative reservation. F20 covers broader cross-host quotas.

F30 separately qualifies a direct transport if it can enforce the same bounds and scoped worker authority. A mediated result supplies evidence for its mediated route.

## MCP gateway: an approved tool boundary

Start with one synthetic read-only upstream over Streamable HTTP. Keep merge, branch publication, and Beads closure in the existing deterministic effect adapters. General Slack, Google, or tracker writes are later capabilities with their own authority and unknown-outcome tests.

The reviewed inventory records server/tool identity, owner, exact package/schema revision, transport, allowed roles and repositories, and read/write classification. Discovery does not enable a server. Filter discovery and authorize every call, including calls from clients that cached the tool list. Verify the actual harness/gateway/upstream protocol matrix rather than assuming all MCP versions interoperate. Local stdio servers are separately registered supervised processes; a network gateway cannot intercept them automatically. [Agentgateway MCP compatibility](https://agentgateway.dev/docs/standalone/latest/documentation/mcp/spec-compatibility/)

Tool-name authorization alone is insufficient. Agentgateway's `mcpAuthorization` rules cannot read tool arguments, but route-level `authorization` and expression-based `mcpGuardrails` can. Qualify those existing mechanisms before building a new argument-aware boundary. Tests must deny malformed, missing and out-of-scope arguments and recognize both HTTP denial and an MCP tool result with `isError: true`. A GitHub token's access to selected private repositories does not establish a restriction against other public repositories. The initial synthetic tool has a fixed enrolled resource; a real multi-repository tool is withheld until resource enforcement is proven. [MCP authorization rules](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/security/authorization/mcp-authz/) · [GitHub MCP scope filtering](https://github.com/github/github-mcp-server/blob/main/docs/scope-filtering.md)

The [fixed-resource pilot](mcp-gateway-fixture.md#bind-the-fixed-tool-to-its-enrolled-input-schema) uses the Agentgateway 1.8.0 schema check for discovery. Its cooperating upstream checks the gateway-stamped reviewed schema atomically with the fixed operation, including invocations from cached discovery. An upstream without that capability needs an independently verified immutable deployment before enrollment can rely on a schema pin.

Validate the inbound principal and token audience. Use distinct upstream credentials or a supported audience-bound token exchange. Do not relay an inbound MCP bearer token as a general SaaS credential. Check role, project and resource scope, revocation, tool/schema drift, and policy version at execution time. Logs retain attributed decisions and request IDs while excluding tokens, prompts, and raw tool arguments/results by default. [MCP authorization specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization)

Authorization must identify the current attempt and launch, not just the project or run. A signed token and its expiry alone do not establish timely revocation. F24 must prove the configured revocation bound at the broker or trusted supervisor, including new calls and cached MCP sessions after cancellation or host replacement. Blocking new calls does not cancel operations already accepted upstream.

A managed route must fail closed on outage or denial. It cannot silently fall back to a direct MCP connection. Isolation also has to restrict worker egress, native tools, ambient configuration, executable skills and plugins; the gateway alone cannot enforce those boundaries. The core fake-worker fixture remains usable without either gateway. This is a separate installation profile, not an automatic outage escape hatch.

## Two skill scopes and a thin harness wrapper

Use factory-owned skills from this repository and project-owned skills from an explicitly enrolled target repository. Resolve both through a reviewed profile at exact revisions and full package digests. Namespace native skill names (`factory-*` and `repo-*`) and reject implicit shadowing. Project skills contribute procedures and can narrow scope; they cannot expand the factory's authority. Executable helpers, hooks, plugins and MCP definitions require declared capabilities. A candidate PR's edits cannot silently become the instructions governing its own run. [Agent Skills format](https://agentskills.io/specification)

The wrapper resolves and validates a profile, materializes native configuration in an isolated worker home, checks installed harness identity/capabilities, and launches through the existing supervisor. An isolated home alone does not prevent repository or system configuration from loading. Before process start or credential exposure, suppress unreviewed configuration, auto-discovered skills and startup hooks, including files changed by the candidate. Verify the chosen harness's precedence and loading controls; a post-start inventory is too late. The F21 real-harness smoke uses a trusted fixture under F03 isolation; F05 qualifies enforcement before untrusted managed work.

The wrapper does not reimplement coding-agent internals. One managed profile can express portable skills and tool routes, but plugins, hooks, permissions, transports, and duplicate-name rules vary by harness. Unsupported required behavior rejects the launch. Optional APM can materialize reviewed packages after qualification; its documented Git pin format needs particular attention because this repository uses SHA-256 Git object IDs. [APM targets](https://microsoft.github.io/apm/reference/targets-matrix/) · [APM lockfile](https://microsoft.github.io/apm/reference/lockfile-spec/) · [Claude settings precedence](https://code.claude.com/docs/en/settings)

Pin a profile to each run and record the normalized effective configuration and discovered capability digest. Publish updates through review, a canary, and rollback for future launches. Emergency revocation acts on active credentials and future brokered actions explicitly; it does not pretend to rewrite the historical run inputs. Existing personal harness installations are opt-in and must not be silently overwritten. Installing an arbitrary plugin in one harness is not a promise that the others can load it.

## Context without a mandatory graph database

Start in F04 with a read-only query over versioned repository metadata: ownership, declared dependencies, relevant ADRs and documents. Return cited source identities and freshness, with explicit missing, denied, and stale outcomes. Enforce access on every returned node and relation. Preserve source authority; a catalog's owner field does not grant permission.

F29 can add Backstage's existing catalog relation API. F25 evaluates bounded multi-hop questions against lexical/reference lookup on public fixtures. Add a graph store only if measured retrieval quality or latency justifies its indexing, update, deletion, and access-control costs. Do not index all connected SaaS merely because a gateway makes it reachable. [Backstage relations](https://backstage.io/docs/features/software-catalog/descriptor-format/#common-to-all-kinds-relations) · [Catalog API](https://backstage.io/docs/features/software-catalog/software-catalog-api/)

The [offline model gateway fixture](model-gateway-fixture.md) exercises one pinned native Responses route with synthetic credentials and an HTTP authorization hook.

## Priority and release boundaries

| Priority | Work | Placement |
| --- | --- | --- |
| First prerequisite | F01/F02: prove one durable fixture | Phase 1 remains unchanged |
| High | F04/F21: two skill scopes and versioned route/configuration contracts | Phase 2, required core boundaries |
| High, first live route | F22: spend-enforcing model gateway | After the credential-free supervisor, isolated policy and recovery |
| Independent pilots | F23: read-only MCP gateway; F30: direct access | Each earns an explicit opt-in qualification |
| Normal | F12: second native harness on one host; F24: shared profiles across qualified harnesses/hosts, canary/revocation/recovery | Phase 5; gate shared-profile claims |
| Low, evidence-driven | F25: bounded context relation experiment | Phase 6; no graph-database commitment |

F11 requires one qualified live route. F22 is the first planned qualification. F30 can satisfy the same live-route gate on independent evidence. F23 and F24 gate their own support claims. The deterministic fixture needs no provider credentials. The F22 live trial may incur approved provider charges. GitHub draft qualification uses separate scoped credentials. No paid gateway license, hosted subscription or Kubernetes deployment is a first-route requirement.
