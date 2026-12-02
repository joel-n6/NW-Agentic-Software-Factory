# Exercise the optional model gateway offline

The F22 fixture uses Agentgateway v1.8.0 on macOS arm64 with Python 3.9 or later. It exercises one native Responses route against a synthetic loopback upstream. The Go spend authorizer checks an exact request grant and records the reservation in a private synthetic pool. All endpoints run on loopback with generated dummy credentials.

Download the official Darwin arm64 release into a temporary directory and verify the published asset hash. The check verifies the same hash before launching the binary. [Agentgateway v1.8.0 release assets](https://github.com/agentgateway/agentgateway/releases/expanded_assets/v1.8.0)

```bash
gateway_dir=$(mktemp -d)
gateway_bin="$gateway_dir/agentgateway-darwin-arm64"
curl -fLSs --proto '=https' --proto-redir '=https' \
  -o "$gateway_bin" \
  https://github.com/agentgateway/agentgateway/releases/download/v1.8.0/agentgateway-darwin-arm64
printf '%s  %s\n' '06e7baa793d07482e97e17baa225595b2f2880374ad28275d0955b2f84ece17b' "$gateway_bin" |
  shasum -a 256 -c - &&
  chmod 700 "$gateway_bin" &&
  go build -o "$gateway_dir/factory-spend-authz" ./cmd/factory-spend-authz &&
  python3 -I scripts/check-model-gateway.py "$gateway_bin" "$gateway_dir/factory-spend-authz"
```

The check runs the binary in a localhost-only macOS sandbox and verifies the four listener addresses. The [synthetic configuration](../deploy/local/model-gateway-fixture.yaml) selects only `POST /v1/responses`, one synthetic model and one fixed upstream. It checks the raw request at the HTTP authorization callback, sends a separate dummy credential to the upstream, and sets `max_output_tokens` to 64. The stream keeps tool argument deltas and completion usage. A duplicate, an invalid credential, an altered body, and an unavailable authorizer forward zero upstream requests. Four separately permitted faults exercise an upstream 503, an upstream 429 with a retry delay, a disconnect after the upstream reads the whole request, and a partial event stream. Each upstream received the body once. An exact retry was denied before and after both processes restarted. Each full reservation stayed booked, and a fresh grant was denied at the pool limit. The fixture stops both processes and removes its temporary state. [Native Responses support](https://agentgateway.dev/docs/standalone/latest/documentation/llm/api-types/responses/) · [HTTP external authorization](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/security/authorization/external-authz/)

## What the controller owns

The controller initializes an existing private directory once with `factory-spend-authz init --state DIR --limit-micro-usd N`. Keep the returned pool ID and ceiling in operator-owned configuration. One US dollar is 1,000,000 micro-USD. For each launch, `factory-spend-authz serve --state DIR --grant FILE` loads one private, time-limited grant and listens on IPv4 loopback. The [fixture](../scripts/check-model-gateway.py) constructs a working grant with synthetic values.

The operator binds the launch identity, bearer digest, request size and digest, model, reviewed pricing basis, and worst-case amount. Before allowing a request, the controller locks the shared ledger, checks remaining funds, and persists the reservation. A lost response, missing usage, or restart leaves the whole amount booked. The pilot keeps at most 96 reservations per pool. Concurrent processes use the same operator-owned directory on one host.

The pilot has no settlement command. Missing or corrupt state stops authorization. Restoring an older, internally valid ledger can hide later reservations. Keep a restored pool offline until independent records account for all dispatches. Opening a new pool is a separate budget allocation.

## Limits observed with this pin

Additional local checks showed that a one-request in-memory bucket denied a second call and reopened on gateway restart. A 10-token bucket let the first mock response report 26 total tokens, then blocked the next call. The outbound token override limits the requested output. A mock response reporting 65 output tokens still reached the client. Agentgateway's database-backed virtual-key budgets also account after a response and can miss usage the provider does not report. [Rate limits](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/resiliency/rate-limits/) · [Budget and spend limits](https://agentgateway.dev/docs/standalone/latest/documentation/llm/cost-controls/budget-limits/)

Durable per-run spend accounting belongs to the controller's pre-dispatch reservation. The gateway supplies the fail-closed HTTP authorization hook and native transport. Real provider authentication, the provider's output-limit contract, billed usage, native harness compatibility, and deployment of the trusted authorization boundary need separate evidence. Follow [F22](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/28).
