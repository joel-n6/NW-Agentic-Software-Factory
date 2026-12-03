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
- Replacing the configured grant and restarting the gateway refuses the old
  JWT's calls to a previously discovered tool. A newly enrolled fixture grant
  still reads the fixed resource. The fixture observes schema drift on fresh
  discovery. The native identity rule does not pin tool schema bytes.
- The exercised stdout log policy removes `error` and `mcp.resource.uri`
  because the default fields can contain a denied resource URI. The check
  retains trusted JWT run and attempt fields and finds no fixture tokens,
  raw resource values or returned content in the log. [MCP authorization](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/security/authorization/mcp-authz/) · [Access log fields](https://agentgateway.dev/docs/standalone/latest/documentation/observability/access-logs/view/)

The pilot covers one fixed resource and the tested policy restart. Runtime
issuer revocation, enrollment and enforcement of production tool schemas,
client integration and access to real services remain open. Local shell and
stdio tools retain their own execution policy. Follow [F23](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/66).
