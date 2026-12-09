# Exercise the read-only MCP gateway pilot

This optional F23 rehearsal uses Agentgateway 1.8.0 on macOS arm64 with the
system OpenSSL command and Python 3.11 or later. The gateway runs separately
from the model route. A synthetic Streamable HTTP server returns one fixed
string. The fixture supplies generated credentials and starts no coding agent.
The core factory fixture requires no MCP gateway.

```sh
python3 -I scripts/check-mcp-gateway.py /absolute/path/to/agentgateway-darwin-arm64
```

Use the official binary release. The script checks its SHA-256, confines the
gateway to one loopback listener and one synthetic upstream, and disables
the management listeners. Both client and gateway upstream initialization use
MCP revision `2025-06-18`. [Agentgateway 1.8.0 release](https://github.com/agentgateway/agentgateway/releases/tag/v1.8.0) · [MCP transport specification](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports)

- A signed fixture JWT binds the expected audience, project, role, run and
  attempt. Native MCP policy filters discovery and authorizes each fixed tool
  call or resource read. A caller with other project, role, run or attempt
  claims receives empty tool and resource lists. Its calls and reads stop
  before reaching the upstream. The configured upstream may still initialize
  for discovery. Wrong audience, expiry and a different route are rejected
  at HTTP ingress.
- Native MCP expression guardrails reject a foreign resource argument,
  missing required field, wrong type and extra field with `isError: true`.
  Those calls add no upstream requests. HTTP credential denials and MCP
  denials are checked separately. A synthetic upstream 503 produces no
  success or retry. The upstream's Authorization header carries its own
  generated credential. The check searches the received request line, every
  header and the body for all minted inbound bearers.
- Replacing the configured route grant reloads it in the same gateway process.
  The fixture verifies that the replacement grant is denied before the swap.
  Within five seconds of starting the swap, discovery plus successful tool
  and resource reads confirm the replacement grant on an existing session
  and a session opened after reload. The pinned gateway's policy denial
  confirms retirement on the original and fresh sessions.
  The upstream records successful tool and resource reads separately. The
  fixture then observes upstream traffic for 250 ms with the gateway
  still running, rechecks both grants, and repeats the observation before
  shutdown. It checks again for retired traffic after shutdown. The cached invocation runs before discovery is
  refreshed. An otherwise matching fixture token with the retired grant ID
  also fails both reads. These permissions are rechecked after restart. Treat
  the transition as pending until the checks pass. A failed reload can leave the previous
  configuration serving.
  [Configuration reload behavior](https://agentgateway.dev/docs/standalone/latest/documentation/setup/update/)
- The exercised stdout log policy removes `error` and `mcp.resource.uri`
  because the default fields can contain a denied resource URI. The check
  attributes successful and denied reads to each grant's distinct signed run
  and attempt. Successful reads use the same synthetic probe ID at the
  gateway and upstream. A separate signed identity proves the log drops
  invalid probe markers from attributed discovery, tool and resource events.
  The log accepts only
  bounded decimal probe IDs. The fixture finds no tokens,
  raw resource values or returned content in the log. [MCP authorization](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/security/authorization/mcp-authz/) · [Access log fields](https://agentgateway.dev/docs/standalone/latest/documentation/observability/access-logs/view/)

## Bind the fixed tool to its enrolled input schema

The [reviewed manifest](../deploy/local/fixed-mcp-tool.json) pins the target,
tool, resource, protocol and input schema. The fixture computes the SHA-256 of
the schema's compact JSON with sorted keys. A native Agentgateway expression
rejects discovery when the allowed tool returns a different input schema.
In the pinned single-target mode, call authorization uses the target and
tool name. The fixed upstream checks the schema during the call. [Agentgateway target resolution](https://github.com/agentgateway/agentgateway/blob/131238ca603537775c76456586825f280f00a32f/crates/agentgateway/src/mcp/handler.rs#L472) · [Agentgateway invocation](https://github.com/agentgateway/agentgateway/blob/131238ca603537775c76456586825f280f00a32f/crates/agentgateway/src/mcp/session.rs#L660)

For the cooperating fixture, a target-level header modifier replaces any
caller-supplied schema digest with the reviewed digest. The upstream
authenticates its dedicated gateway credential and compares that digest to
its active schema under the same lock that protects the fixed read. This
closes the gap between discovery and invocation. The test pauses a forwarded
call before it takes that lock, changes the active schema, and verifies the
call returns an MCP error without reading the resource. It also refuses a
subsequent cached call while the schema is changed and permits the fixed read
after the enrolled schema is restored.

For an upstream that cannot enforce the precondition as part of the
operation, a separate discovery check leaves a gap between validation and
dispatch. Enrollment needs an independently verified immutable deployment
or an upstream that checks the reviewed revision atomically with the
operation. The loopback result is specific to one cooperating fixed endpoint.
Runtime issuer revocation, production tool enrollment, harness integration
and access to real services remain open. Local shell and stdio tools retain
their own execution policy. Follow [F23](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/66).
