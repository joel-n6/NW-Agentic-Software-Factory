# Exercise the optional model gateway offline

The F22 fixture uses Agentgateway v1.8.0 on macOS arm64 with Python 3.9 or later and the macOS system OpenSSL command. It exercises one native Responses route against a synthetic loopback upstream. The Go spend authorizer checks an exact request grant and records the reservation in a private synthetic pool. All endpoints run on loopback with generated dummy credentials.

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

The hosted check uses an ephemeral loopback TLS server with the exact `approved.test` DNS SAN and a private fixture CA. The stock gateway uses that CA and verifies the configured hostname. The fixture requires TLS 1.3 and checks the negotiated version on the upstream request before accepting the bounded overrides. An unrelated CA and a hostname outside the SAN each produce a gateway 503, a certificate verification diagnostic, and zero upstream HTTP requests. The reservations were already recorded before the TLS connection and stay booked through exact retry and gateway and authorizer restart. Certificate generation uses temporary files and leaves the host trust store untouched. The separate supervised fixture still uses its private synthetic relay; live provider TLS and deployment authority require their own evidence.

## What the controller owns

The controller initializes an existing private directory once with `factory-spend-authz init --state DIR --limit-micro-usd N`. Keep the returned pool ID and ceiling in operator-owned configuration. One US dollar is 1,000,000 micro-USD. For each launch, `factory-spend-authz serve --state DIR --grant FILE` loads one private, time-limited grant and listens on IPv4 loopback. The [fixture](../scripts/check-model-gateway.py) constructs a working grant with synthetic values.

The operator binds the launch identity, bearer digest, request size and digest, model, reviewed pricing basis, and worst-case amount. Before allowing a request, the controller locks the shared ledger, checks remaining funds, and persists the reservation. A lost response, missing usage, or restart leaves the whole amount booked. The pilot keeps at most 96 reservations per pool. Concurrent processes use the same operator-owned directory on one host.

The pilot has no settlement command. Missing or corrupt state stops authorization. Restoring an older, internally valid ledger can hide later reservations. Keep a restored pool offline until independent records account for all dispatches. Opening a new pool is a separate budget allocation.

## Review the exact pending callback

The keyless pending mode waits for the original HTTP authorization callback while a trusted local reviewer inspects its raw bytes. Use an owner-only enrollment file with `host_route_sha256` and `terms`. Choose a free loopback port for the authorization callback and set it in the reviewed gateway configuration. Set the first value to the SHA-256 of those measured configuration bytes. Supply the same trusted fields as a reviewed spend grant in `terms`, leaving `request_sha256` and `request_bytes` unset. The enrolled launch, model, token digest, price basis, ceiling and validity window remain fixed. The reviewer supplies only the exact pending request identity.

```bash
review_dir=$(mktemp -d /tmp/factory-review.XXXXXXXX)
chmod 700 "$review_dir"
factory-spend-authz serve-pending --state "$pool_dir" \
  --enrollment "$enrollment" --review-dir "$review_dir" --listen "$callback_address"
```

Verify the printed loopback address matches the callback address in the measured gateway configuration. The same process prints a private Unix socket path under `review_dir`. A trusted local reviewer can read `GET /pending` on that socket. The response contains `request` and the exact `body_base64` bytes. Review the bytes against the enrolled route and cost basis, check their digest, and send the unchanged `request` object to `POST /approve` with `Content-Type: application/json`. Approval binds the route digest, launch, callback ID, exact body hash, size and deadline. A successful POST means the decision was accepted. Only the original callback can reserve and receive the gateway permit.

The total callback window is 1.2 seconds, further limited by the request context and enrollment expiry. The ledger checks both deadlines before and after the durable write. If persistence crosses a deadline, the reservation stays held and the request is denied. This suits a bounded automatic reviewer working under owner authority. Test any longer interactive design separately. The socket grants review authority to processes running as its host owner. Use a trusted host account and keep both the socket and its directory outside worker mounts. The route digest binds the operator's measured configuration. Deploy that exact pinned configuration with the verified gateway as the only caller.

Scope and bearer fences survive restart and count toward a limit of 48 pending records per pool. The ledger stores hashes and outstanding reservations. Raw bytes are available on the owner socket only while awaiting a decision. The authorizer drops its reference when the callback returns. Close the process to remove its socket. After a crash, remove only its stale socket after verifying the original process has stopped. Preserve the ledger and its fences. Drain the pool before upgrading and run one compatible authorizer version across it. Do not reclaim a fence or reservation to retry an expired or uncertain callback. The owner-only `reserved-dispatch` command reads the dispatch ID for an exact enrollment with a durable reservation. The release procedure compares it with the independently observed gateway trace. Historical reservations without this attribution still count against the ceiling and cannot be attributed by this command.

## Limits observed with this pin

Additional local checks showed that a one-request in-memory bucket denied a second call and reopened on gateway restart. A 10-token bucket let the first mock response report 26 total tokens, then blocked the next call. The outbound token override limits the requested output. A mock response reporting 65 output tokens still reached the client. Agentgateway's database-backed virtual-key budgets also account after a response and can miss usage the provider does not report. [Rate limits](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/resiliency/rate-limits/) · [Budget and spend limits](https://agentgateway.dev/docs/standalone/latest/documentation/llm/cost-controls/budget-limits/)

The hosted check also verifies that a sparse, data-only HTTP 200 stream can report token counts without a returned model in gateway telemetry. The supervised check uses typed Responses events and requires the observed model and token counts independently. Leave missing fields unknown.

Durable per-run spend accounting belongs to the controller's pre-dispatch reservation. The gateway supplies the fail-closed HTTP authorization hook and native transport. Real provider authentication, the provider's output-limit contract, billed usage, native harness compatibility, and deployment of the trusted authorization boundary need separate evidence. Follow [F22](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/28).

## Exercise the supervised synthetic transport

Use Python 3.11 or later and prepare a dedicated [Lima worker fixture](worker-fixture.md) with pinned Codex. Use a private Lima home under the host's temporary directory. Start that instance before running the check and stop it after inspecting the receipt. The check builds temporary factory binaries and uses the pinned Agentgateway asset above. With Go dependencies already cached, run:

```sh
python3 -I scripts/check-supervised-gateway.py /absolute/disposable/lima /absolute/agentgateway
```

The integration check builds the shipped worker and sets the trusted `synthetic_gateway` option. The option selects a different native profile and runner identity. It requires a prepared profile and a managed grant for the measured synthetic host route. The default mode serves its response inside the guest. To upgrade recipes, drain or reconcile existing launches with their original worker binary and configuration. Inspect the new profile and policy digests before approving a fresh launch.

The Codex process has a private network namespace and one launch-specific dummy credential. Its companion connects to the stock gateway over a host-provisioned SSH Unix forward at a fixed socket. The host owns the synthetic upstream and injects a separate dummy credential. The gateway sends only fixed content headers plus the required transport headers and provider authorization. It fixes `max_output_tokens` to 64, `service_tier` to `default`, and `store` to `false`. The check disables gateway management listeners, verifies the worker cannot traverse the relay directory, and removes the relay and launch token files after the exercises.

Each launch starts a fresh Go pending authorizer against one shared synthetic pool. The owner's Unix reviewer checks the exact raw callback against the reviewed fixture and launch before approving it. The callback binds the measured stock gateway configuration and fixed synthetic pricing envelope. The gateway sandbox and upstream both stay on loopback. This profile is for synthetic generation only.

`serve-pending` requires a `worker` binding in the owner-only enrollment file. Set `state_root` to the private worker journal location, `journal_sha256` to `factory-worker doctor`'s `journal_id`, and `request_sha256` to the exact request digest from `factory-worker inspect`. The command selects the exact host-gateway native profile independently of this binding. A valid managed in-guest-only launch still refuses host gateway admission. Only the owner-run authorizer reads the journal. Neither Agentgateway nor the guest receives its location or access. A missing journal, changed identity, unavailable launch, or unbound pending configuration denies admission. Drain older pending authorizers before upgrading and supply the new binding when restarting them. The separate exact static `serve` fixture and on-disk ledger format are unchanged.

The pending authorizer checks the original launch under the same private step lock used by `factory-worker cancel`, first before recording a callback and again before reserving spend. Cancellation is durable before the CLI attempts to stop the guest. If cancellation wins the lock, neither an owner approval nor a process restart can make the original request dispatch. If the reservation wins, retain its full amount because forwarding can already be possible. A pending review acknowledgment alone does not authorize forwarding. A confirmed terminal receipt also refuses further admission. Reconcile the original worker journal and spend ledger after either is lost or restored.

The receipt distinguishes a completed synthetic result, denied launch credential, synthetic upstream 503 and exhausted pool. Completion and the single 503 dispatch each consume one reservation. A wrong credential produces no callback for the owner and consumes no reservation. A distinct launch after authorizer restarts reaches the exhausted pool and sends zero upstream requests. The check restarts the first authorizer and proves exact and modified HTTP replays cannot reopen its approval. The worker's exact retries return the stored terminal receipt. The check retains hashes, route status and counts in its output and leaves raw input in memory.

The receipt labels the compiled native model route separately from the selected synthetic host-gateway effect and measured host configuration digest. The route substitutes the synthetic loopback endpoint only in this reviewed fixture. It grants no authority to use or configure a live route.

On a successful durable authorization, the Go authorizer emits the callback identity. Agentgateway projects that trusted identity to the synthetic upstream as `X-Client-Request-Id` and denies callers that supply their own correlation IDs. The receipt correlates the dispatch with the separately returned synthetic `X-Request-Id`. It records the model and usage observed on the completed stream and leaves usage absent on the upstream 503. The synthetic upstream returns a distinct fixed model label so the check can verify that the observed label came from the stream. The check verifies that its raw request and credentials stay out of gateway access logs. These observations carry no billing, settlement or administrative authority.

### Exercise one text-only request through verified TLS

Add `--text-only` to the same supervised command. The pinned Codex build sends a developer `additional_tools` item with a tool namespace even when shell, MCP and extensions are disabled. The fixture reviewer checks the observed native text envelope and its exact pending fingerprint. Agentgateway projects only the allowed text messages, pins the model and default service tier, disables tools and storage, and caps output at 64 tokens. The existing one-use permit still applies to the original request. A synthetic TLS peer independently checks the forwarded fields, bounded overrides, trusted dispatch header and distinct upstream credential. Receipts retain the projected body hash and size from that peer, the measured CA and route hashes, and the gateway’s returned synthetic model, request ID and usage when observed. Prompt contents remain out of receipts and gateway logs.

This check keeps the worker’s synthetic effect and result. It runs on loopback and supplies no live provider authority. A real grant needs an independent bound on billable input for the exact projected body, current prices for every enabled billable dimension, and the pinned upstream identity and output-limit contract. A text byte limit and synthetic usage cannot supply that bound. An incomplete stream or unknown usage keeps its reservation booked.

### Preview and exercise the reviewed public coding route

Use the same disposable Lima setup and pinned gateway. To capture only the reviewed public `percent.py` task for an independent input count, run:

```sh
preview_dir=$(mktemp -d)
chmod 700 "$preview_dir"
python3 -I scripts/check-supervised-gateway.py "$lab/lima" "$gateway_bin" \
  --preview-public-clamp "$preview_dir/projected.json"
```

The preview uses a separately pinned `codex-reviewed-responses` launch and the owner-only pending socket. It verifies the native incoming envelope, keeps only the exact selected public user message, and rejects ambiguity or substitution. Generated developer instructions, skills inventory, environment, metadata, and all tool declarations stay out of the projected file. The preview refuses even an exact approval, sends zero requests to the local TLS peer and makes zero reservations. The file contains the canonical semantic projection with its SHA-256. The actual wire SHA is observed separately during the TLS exercise because JSON member ordering can differ.

Use `--reviewed-provider` with the same command and without an export path to test the same measured launch and typed result against a local TLS stub. It captures the preview, then uses sealed route and TLS-policy files, the exact projection digest, a quote with explicit synthetic rates, and one launch-scoped bearer. The gateway's distinct upstream bearer stays on the host. The finished receipt preserves the exact bounded UTF-8 proposal and its hash in the private journal with the request and response IDs, model, stop proof, and observed usage if present. The worktree stays read-only. No provider access or repository write is granted by this fixture.

The clamp route preserves the selected user task and the supported Responses stream lifecycle, including text updates, completion, observed model identity and usage. The worker buffers the bounded Responses stream for verification before relaying it, so this does not measure incremental delivery or time to first token. The outgoing request contains no harness-generated developer instructions, skills, tool declarations or environment context. This qualifies one text-only coding proposal. Transparent Codex behavior, native tool execution and general chat fidelity require separate evidence. The hosted synthetic fixture still checks full event streaming and tool argument deltas independently.

An operator-attested external quote binds the reviewed route and TLS-policy SHA-256, pricing evidence, exact projected input, model, expiry, one dispatch, and a 512-token output cap including reasoning. Use the maximum applicable rates across context bands and cache-write rules. Rates are integer micro-USD per million tokens. The authorizer computes the rounded-up full input bound at the larger uncached or all-in cache-write rate, including any surcharge, plus the full output bound. The cap includes retained reservations for missing or unresolved usage. Real provider operation still needs verified live endpoint and egress enrollment, independently checked token limits and current pricing, and external result and cost reconciliation. The fixture authorizes neither live generation nor reimbursement.

### Exercise an operator-pinned public file task

With the same prepared guest and gateway binary, run the supervised fixture with `--public-task`.
It sends a rounding task and the original `minutes.py` text through stock Codex to a synthetic
Responses server. The scripted replacement exists only in that synthetic server. The result
receipt binds the proposal bytes to the approved native launch and both stopped units.

For a local launch, select `public_task_gateway` on the worker and use the matching native
profile digest from `factory-worker doctor`. A `codex-public-task-responses` launch carries
`public_task` containing the reviewed `task` and its exact UTF-8 `preimage`. The task pins the
file, original file SHA-256, instructions, and independent check digest. Review the normal
worker grant with `factory-worker inspect`, which binds the task input to the launch request.
Run `factory-spend-authz public-task-projection --input FILE` on the same `public_task` object.
Copy the resulting proof into `public_task_projection` in the pending enrollment and select
`serve-pending --public-task-gateway`. The authorizer compares the exact prompt and projection
with the pending callback, then checks the task and prompt against the durable authorized
worker request before allowing a synthetic reservation. The owner review still approves
only the exact bounded callback.

The dispatching fixture uses locally generated dummy credentials. A separately selected
quote preview supports the Sol public-file projection. The live Sol qualification covers the original public clamp projection. Keep the task
description and preimage public. The native harness remains read-only with tools disabled.

For the separate Luna tuple, use `--public-task-luna` with the same launcher and
local synthetic upstream. Set `public_task_model: "gpt-6-luna"` in the worker
configuration, set `profile.model` to `"gpt-6-luna"` when compiling, and set
`public_task.model` in the launch to the same value. Use the new profile SHA-256
from `doctor` and a new exact worker grant, launch and spend projection. The
fixture compares the effective native configuration, the raw request's model,
the projected upstream request, the returned model, and the terminal evidence.
Leaving the setting out preserves the existing Sol public-task selection.
A model switch needs its own grant and launch. The keyless
`--public-task-luna-delivery` run exercises model selection in the installed
candidate and repair workflow.
This tuple uses a dummy credential and synthetic pricing. The [funded task profile](#fund-one-operator-selected-luna-task) has its own worker identity and authorization.

The post-draft repair preflight uses the measured allocation for these pinned public-task
profiles. It reserves 5 KiB of the gateway's 16 KiB text limit and 36 KiB of its 64 KiB
JSON limit for the harness context and request envelope. The remaining budget covers the
complete repair prompt, including JSON escaping. The guest also checks its own transport
limit. Both delivery fixture modes report the decoded non-task text size and the JSON size
outside the task string, and fail if those observations exceed the allocation. The profiles
pin the Codex binary, configuration, instructions and skills. Measure the envelope again
when qualifying a new pin.

The allocation reflects the supervised fixture. The guest and authorizer still enforce
their actual limits. If the harness unexpectedly exceeds those limits after a repair is
reserved, the callback is rejected before the gateway reserves spend or forwards inference.
The existing repair reservation may need reconciliation.

### Preview the cost of a public-file request

An owner can inspect the cost assumptions for an enrolled Sol file task before funding it.
To bind a price basis to a reviewed public task, export its proof and the exact request
bodies locally. Set `task` to the absolute path of the public task JSON.

```bash
umask 077
review_dir=$(mktemp -d)
factory-spend-authz public-task-projection --input "$task" > "$review_dir/proof.json"
factory-spend-authz public-task-projection --input "$task" --format generation > "$review_dir/generation.json"
factory-spend-authz public-task-projection --input "$task" --format input-tokens > "$review_dir/count.json"
```

The SHA-256 of the generation file equals `request_sha256` in the proof. Both body
files contain the public source and task instructions. Keep them in the review directory.
Hash the exported bytes directly. The token-count body carries the same `model`, `input`,
`tools`, `tool_choice`, and `parallel_tool_calls` values. Those five fields form the
body for a separately authorized `POST /v1/responses/input_tokens`. Exporting the files
requires no network access. A provider count measures the submitted input at that time.
Record its body digest, model, time and result if one is obtained. A paid launch still
needs an independently established ceiling and rates applicable to the actual route,
tier and cache-write policy. [Provider token-counting guide](https://developers.openai.com/api/docs/guides/token-counting)

Start the authorizer with both `--public-task-gateway` and `--preview-reviewed-gateway`.
In its private enrollment set `preview_only` to true and supply the reviewed task projection,
quote, route file and TLS policy. The quote must cover the grant lifetime. The reservation
amount in the proposed terms must match the rounded-up cost of one request at the supplied
rates, using the higher of the input and cache-write rates.

While the native request is pending, the owner socket returns its launch, request digest
and byte count, together with the quote and projection digests, model, assumed input ceiling,
projected output limit, quoted exposure in micro-USD, and quote expiry. The cost preview
omits the raw callback body. Only the owner can read that socket. Approval of a preview returns HTTP 403. A new priced task still needs
an independently established input bound and a measured external route before a paid launch.

To reproduce the check, use the prepared worker guest and pinned Agentgateway executable
from the supervised fixture above.

```bash
python3 -I scripts/check-supervised-gateway.py \
  "$lima_home" "$agentgateway" --public-task-quote-preview
```

The fixture runs the same disposable `check_digit.py` task twice. The first run uses a synthetic
TLS peer to observe the exact projected request and its 512-token output limit. Six signed-integer
test cases check the returned file. The second run previews a separate launch against the same
projection. The owner sees the quote, the peer sees zero requests, and the ledger contents match
their pre-preview state. All rates and usage in this exercise are synthetic.

To preview your own public task, pass two additional absolute, canonical paths.
The second file supplies the assumptions to display. Set `projected_request_sha256`
to the 64-character lowercase digest from the proof. The following example uses
synthetic rates in integer micro-USD per million tokens.

```json
{
  "model": "gpt-6.2-sol",
  "projected_request_sha256": "<request_sha256 from proof.json>",
  "max_input_tokens": 1000,
  "input_micro_usd_per_million": 1,
  "cache_write_micro_usd_per_million": 2,
  "output_micro_usd_per_million": 1,
  "source": "Synthetic fixture"
}
```

```bash
python3 -I scripts/check-supervised-gateway.py \
  "$lima_home" "$agentgateway" --public-task-quote-preview "$task" "$price_basis"
```

The fixture checks the digest before starting the worker and binds the exact price
file to the quote. It uses a disposable ledger sized to display one hypothetical
request, including up to 512 output tokens. The native worker presents the task
through the owner socket. This mode always denies approval, checks for zero upstream
requests, and compares the ledger bytes before and after. It uses no provider
credential and reserves no operator funds. The existing live result covers the approved clamp task.

### Exercise the exact egress compartment

Use the same disposable macOS arm64/Lima setup and add the official `agentgateway-linux-arm64` v1.8.0 binary. Verify its SHA-256 `a797d8d74f7536ba93b3622208e4e868f792f35999c9e1fa7ca4af09fab91e42` before running. The checker verifies the binary again on the host and inside the guest. The guest needs its bundled `ip`, `nft`, `setpriv` and systemd commands. [Agentgateway v1.8.0 release assets](https://github.com/agentgateway/agentgateway/releases/expanded_assets/v1.8.0)

```sh
python3 -I scripts/check-supervised-gateway.py "$lab/lima" "$gateway_bin" \
  --reviewed-linux-gateway "$linux_gateway_bin"
```

The checker keeps the authoritative launch journal and pending authorizer on macOS. The same scoped SSH connection binds the worker's private Unix relay to the gateway and carries authorization callbacks back over a second owner-only Unix socket. The stock Linux gateway runs without privileges in its own network namespace. nftables permits one synthetic TLS peer `/32` and TCP port and replies to the designated local SSH ingress. There is no default route. The worker cannot read the callback socket or the peer credential. The checker measures the guest route and CA against the sealed host copies before dispatch and again after gateway restart.

The separate TLS namespace records the expected Host, SNI, TLS version, projected request and trusted dispatch header. One case drops the admitted TLS connection before response headers. Verify the unchanged full reservation, absence of a provider result or observed usage, and no new dispatch after both the gateway and authorizer restart. An additional fresh request encounters the exhausted pool. The drill deletes both namespaces, the staged compartment and the scoped sockets. It supplies no external connection or live key. A reviewed real deployment still needs the exact provider IP route enforced in this compartment and a separately approved live quote and reconciliation.

### Exercise custody and routed egress with separate guests

The routed check uses an additional [gateway-only Lima guest](../deploy/local/gateway-lima.yaml). It has no Codex binary, builder account, host mounts or SSH agent forwarding. Use a new short, private `LIMA_HOME` outside the builder state and start `gateway` from the pinned image. The builder fixture remains a separate VM.

```sh
mkdir -m 700 "$gateway_lima"
LIMA_HOME="$gateway_lima" limactl --tty=false start --name gateway deploy/local/gateway-lima.yaml
python3 -I scripts/check-supervised-gateway.py "$lab/lima" "$gateway_bin" \
  --reviewed-routed-gateway "$linux_gateway_bin" "$gateway_lima"
LIMA_HOME="$gateway_lima" limactl stop gateway
```

Both Linux profiles provision only the pinned public Agentgateway executable
at `/opt/factory/bin/agentgateway`. The installer verifies its size, SHA-256,
root ownership and read-only executable mode and refuses to replace a
different file. Each activation streams credential and configuration bytes
over SSH directly into the measured guest `/run` tmpfs, which remains
`noexec`. Activation requires inactive guest swap. The guest retains no
transfer archive. An exclusive activation record prevents an overlapping
attempt or its cleanup from altering an existing compartment. The guest
uses an absolute expiry and a monotonic timer as a second bound if its clock
moves backward. [systemd timer behavior](https://www.freedesktop.org/software/systemd/man/latest/systemd.timer.html)

This compartment reaches an independently held host loopback TLS fixture through the gateway guest's private VZ network interface. The custodian uses one namespace `/32` route and scoped nftables rules for the exact destination and port. A narrow forward and NAT rule in the disposable gateway guest handles only that source and tuple. The builder cannot access the custodian's files. The one-use bearer, TLS trust, exact public projection and retained-reservation checks match the isolated drill. Cleanup removes the compartment and restores the custodian's initial forwarding setting. The check leaves host-wide network rules untouched. It supplies no real credential, public upstream socket or billing authority.

### Prepare a future external transport release

The default checks use only synthetic peers. External activation requires a separately authorized pilot, current tariff evidence and an independent input-count bound for the exact public projection. macOS Seatbelt rejected exact public-IP rules in the release drill. The approved route therefore uses the separate Linux custodian and its namespace and nftables policy. First pass the routed two-guest check on the same pinned setup. Build `factory`, `factory-worker` and `factory-spend-authz` from the reviewed release. Use Python 3.11 or later and the exact Linux gateway binary. Put the reviewed CA bundle at `roots.pem` (mode `0400`) in the canonical private release directory (mode `0700`). Independently confirm one eligible global IPv4 address for the reviewed provider. The released gateway has no DNS, redirects or alternate destinations.

#### Enroll the provider key on macOS

Use an OpenAI-issued API key (`sk-…`) limited to the approved project and Responses permission. Run the following command in a private terminal from the checkout supplying the gateway scripts. Enter the key at the hidden prompt. The command stores it in the current user’s default encrypted Keychain under service `org.nwagentic.software-factory.provider` and account `openai-api-key`. After verifying the Keychain readback, it returns the SHA-256 of those stored bytes. Activation uses this checksum to verify the credential sent to the guest. Keep that pin with the private release approval. Entering the same key again returns its pin. A conflicting existing item stops enrollment.

```sh
upstream_key_sha=$(python3 -I scripts/provider_keychain.py enroll)
```

For installations that used a host `upstream.token`, retire the old provider key, remove the legacy plaintext file, and enroll its replacement through the hidden prompt. In Keychain Access, remove the old factory item if replacing an enrolled key. Keep historical approvals and review evidence. Prepare and approve a fresh release for the new key. The gateway refuses a legacy manifest or a release directory containing a token file or symlink. The earlier live result below used the previous storage method.

To verify enrollment, readback, conflict handling and locked-store denial on a Mac, run `FACTORY_TEST_MACOS_KEYCHAIN=1 python3 -m unittest discover -s tests -p test_provider_keychain.py`. This creates and removes a separate encrypted Keychain with a disposable value.

#### Prepare and activate the reviewed release

```sh
python3 -I scripts/reviewed-provider-release.py prepare "$release_dir" \
  --gateway "$linux_gateway_bin" --authorizer "$lab/bin/factory-spend-authz" \
  --lima "$canonical_limactl" --builder-home "$lab/lima" --gateway-home "$gateway_lima" \
  --peer "$reviewed_ipv4" --listen "$gateway_port" --callback "$callback_port" \
  --observed-model "$reviewed_response_model" --upstream-credential-sha256 "$upstream_key_sha"
```

`prepare` writes the sealed route, egress plan and version 2 release manifest using the independently recorded pin. Preparation and funding require no Keychain access. Review their digests, the two measured Lima profiles and the exact response model before approving the release. The gateway connects to only the approved IP on port 443. Its request URL rewrite sets `api.openai.com` as the HTTP authority. SNI and certificate verification use the same hostname and the sealed CA bundle. The stock gateway supports TLS 1.2 and 1.3. The local peer drill measured TLS 1.3 with a peer that required it. At activation, the host reads the key from Keychain into memory and checks it against the approved pin. If Keychain is locked, the key is missing or its value has changed, activation stops before transfer. Workers receive an unrelated one-launch bearer through the private relay; provider credentials never enter their filesystem or environment.

Prepare the managed worker using the same [Lima and profile setup](native-profiles.md). Select `reviewed_gateway: true` with `synthetic_gateway` absent, run `doctor` to obtain the exact available profile and policy SHA-256, and create a temporary worker Unix relay aimed at a known closed host loopback port. That permits `doctor` to verify the pinned native identity without giving the worker a provider route. The relay exposes only the approved host loopback data port. Generate the one-launch bearer inside the builder after verifying its `/run` is tmpfs and `/proc/swaps` has no active entries. Hold it in a private directory on that tmpfs and return only the SHA-256 of its 43 token characters for enrollment. Once activation creates the relay directory, install the bearer there as the full systemd unit name followed by `.token`, owned by root with mode `0400` and one trailing newline. Remove the staging copy. Keep the bearer out of host files, command arguments and shell history. Use `check-native-profile-fixture.py --managed PROFILE FACTORY DOCTOR` to compile the public fixture, then `--worker-request BUNDLE DOCTOR REQUEST_DIR 0` to write the `codex-reviewed-responses` request. Use `factory-worker inspect` with that request and its prepared profile arguments to measure the exact launch and expected effect. Enroll an independent managed grant over those facts. Prepare the owner-only pending enrollment with the same launch, request and journal digests and the reviewed hostname/CA/route and pricing constraints. Hash the complete enrollment file and keep it sealed. The inspected request, grant and price quote must still be within their deadlines. Shut down the temporary relay and remove its socket and directory before activation. Keep the builder guest on the same boot and use the exact worker request and grant.

```sh
python3 -I scripts/reviewed-provider-release.py activate "$release_dir" \
  --release-sha256 "$approved_release_sha" --enrollment "$sealed_enrollment" \
  --enrollment-sha256 "$approved_enrollment_sha" --pool "$private_pool" --review-dir "$review_dir"
```

`activate` rechecks the release, binaries, route and egress policy, both guest profiles and the exact approved enrollment. It verifies the builder runtime is memory-backed and swap is inactive. It checks the authorizer is ready before opening Keychain. The funded route also claims the approved activation before opening Keychain. The custodian receives the same route, CA and credential bytes measured against release approval. Guest readback checks the staged hashes against those bytes. The command creates the scoped relay, starts the Go authorizer on macOS, and stages the provider key in the verified separate Linux custodian's `/run` tmpfs. The builder receives no upstream key. Before the custodian reads the key, it arms an owner-bound systemd timer at the approved expiry. The timer removes the key and retires that activation even if the host and relay disconnect. The gateway also has a systemd runtime limit. Cleanup from an earlier activation cannot affect a newer one. A suspended guest processes its timer on resume, and a reboot clears the tmpfs. After an interrupted activation, stop the dedicated guest and retire the key. Keep the independently stored authorization ledger for reconciliation. The authorizer verifies the quote and active worker journal. Start the one prepared worker with its reviewed grant. The trusted local reviewer inspects the one pending callback and only approves its exact identity. Once the worker returns complete stop proof, publish the matching terminal status as `terminal-receipt.json` in the release directory using a private temp file, mode `0400` and an atomic rename. The host saves only the expected dispatch and provider request IDs, approved model IDs and bounded token counts from the gateway log. The gateway and authorizer then exit and compare the gateway's dispatch ID, provider request ID, returned model and observed usage with the terminal result. They also exit on the approved deadline or operator interrupt. Stop the private relay, remove the guest launch credential and revoke the external key independently. Preserve the private ledger and reconcile the provider account record; missing trace or billing information keeps the reservation held. The [first live result](#first-live-gateway-result) records the exact scope exercised with this procedure.

### Fund one operator-selected Luna task

This opt-in profile takes the initial build of an enrolled public Python file
through the isolated Responses gateway. A failed check ends that funded run.
The keyless verifier, local candidate approval and Git bundle handoff still
operate on the exact candidate. The public reproducible exercise uses a local
TLS upstream and a synthetic tariff. The live result below applies to Sol.

1. In the ordinary public-file delivery setup, select
   `funded_public_task_gateway: true` and `public_task_model: "gpt-6-luna"`
   on the builder. Measure the new native profile with `factory-worker doctor`
   and the effective grant with `inspect`. The grant must allow the reviewed
   provider effect. Use a separate keyless verifier. After native admission,
   save the initial request from `factory delivery prepare-attempt` as
   `task-launch.json` under the operator's release directory.
2. Supply the independently reviewed `task-price-basis.json`. Its version is
   1, its model is `gpt-6-luna`, its service tier is `default`, its region is
   `global-or-regional-upper`, and its context band is `full-context`.
   Set `max_input_tokens` to 1,050,000. Record positive integer
   `input_micro_usd_per_million`, `cache_write_micro_usd_per_million`
   and `output_micro_usd_per_million`, a UTC `expires_at` covering the
   launch, and the `source_evidence_sha256` of the tariff used. Include
   applicable long-context, regional and cache-write prices. The ceiling is
   the sum of 1,050,000 times the larger input rate and 512 times the output
   rate, divided by one million and rounded up to a whole microdollar.
   [Provider model limits](https://developers.openai.com/api/docs/models/gpt-6-luna)
   and [current tariff](https://developers.openai.com/api/docs/pricing).
3. Reuse an independently controlled aggregate spending pool for all these
   launches. To establish a new aggregate budget, an operator initializes it
   once with `factory-spend-authz init --state "$parent" --limit-micro-usd "$total"`
   and saves its returned pool JSON. For each task, initialize a separate
   child pool with the single-launch ceiling and save its pool JSON. Set
   both pool JSON files to mode 0400 and use existing mode-0700 directories. Keep both pools outside the release,
   worker and review directories. Preserve the authoritative parent ledger
   and activation records across child restarts.
4. Prepare the gateway release using the existing two-guest `prepare`
   command above. Add `--funded-public-task`, the reviewed
   `--task-price-basis-sha256` and use the same Keychain enrollment pin
   for `--upstream-credential-sha256`. Use Luna as the observed model. Keep
   `task-launch.json`, `task-price-basis.json` and the TLS roots as canonical
   owner-only mode-0400 files. Preparing this release reads the credential
   digest supplied by its custodian.

Assemble the spend enrollment using the local worker journal and the digest
of the per-attempt bearer presented by the worker. Review its task, request,
quote, child pool and deadline. In the commands below, each SHA variable
is the SHA-256 of the **exact file bytes**, including a final newline when
present. Save the parent pool JSON and funding receipt in canonical
owner-controlled paths under a directory separate from child state.

```bash
umask 077
factory-spend-authz prepare-funded-enrollment --release-dir "$release_dir" \
  --worker-state "$worker_state" --child-pool "$child_pool_json" \
  --credential-sha256 "$worker_bearer_sha" > "$enrollment"
chmod 400 "$enrollment"
factory-spend-authz validate-funded-enrollment --state "$child" --enrollment "$enrollment"

enrollment_sha=$(shasum -a 256 "$enrollment" | cut -d " " -f 1)
pins=(--release-sha256 "$release_sha" --enrollment "$enrollment" --enrollment-sha256 "$enrollment_sha")
python3 -I scripts/reviewed-provider-release.py reserve-funded-task "$release_dir" \
  --pool "$child" --parent-state "$parent" --parent-pool "$parent_pool_json" \
  --parent-pool-sha256 "$parent_pool_sha" "${pins[@]}" > "$parent_receipt"
chmod 400 "$parent_receipt"
parent_receipt_sha=$(shasum -a 256 "$parent_receipt" | cut -d " " -f 1)
parent_pins=(--parent-state "$parent" --parent-pool "$parent_pool_json"
  --parent-pool-sha256 "$parent_pool_sha" --parent-receipt "$parent_receipt"
  --parent-receipt-sha256 "$parent_receipt_sha")

python3 -I scripts/reviewed-provider-release.py seal-funded-approval "$release_dir" \
  --pool "$child" "${pins[@]}" "${parent_pins[@]}" > "$release_dir/approval-summary.json"
approval_sha=$(jq -er .approval_sha256 "$release_dir/approval-summary.json")
python3 -I scripts/reviewed-provider-release.py activate "$release_dir" \
  --funded-public-task --pool "$child" --review-dir "$review_dir" \
  --approval-sha256 "$approval_sha" "${pins[@]}" "${parent_pins[@]}"
```

`reserve-funded-task` verifies the release and exact spend terms before
debiting the aggregate pool. The underlying `fund-task` command can recover
the original receipt for that allocation. `seal-funded-approval` rechecks
the release and debit, then prints the approval digest used by `activate`.
The credential custodian records one activation in parent state before
opening the credential. The existing owner Unix review still approves the
exact callback. At dispatch the authorizer records that callback in the parent
and reserves the child amount before returning a permit. A timeout or lost
reply retains the allocation. Restore the original authority and reconcile
the callback and candidate before making any new funding decision.

The disposable two-guest exercise runs the installed CLI and daemon, an
independent verifier, a local TLS upstream and both spending pools. Use the
same measured binaries and guest homes as the isolated gateway exercise.

```bash
python3 -I scripts/check-supervised-gateway.py "$builder_home" "$host_gateway" \
  --funded-public-task-delivery "$linux_gateway_bin" "$gateway_lima"
```

### Exercise cancellation during control loss

Run the same check with `--recovery`. A valid managed in-guest launch with its exact journal and request digest cannot create an owner review or a spend reservation on the host gateway. The CLI then cancels a gateway worker while its exact request awaits review. Replay through the running authorizer and after restart forwards nothing and creates no spend reservation. Next the synthetic upstream holds an accepted request, and a test transport drops observation and stop calls for that launch. Fresh worker CLI processes record an unconfirmed cancellation, reattach to the same worker and companion, and deny the waiting request in the one-slot journal. Restoring control verifies both units and cgroups are gone, the start fence is set, and the unit's scoped credential is absent. The waiting request can then start. The fixture deletes its own staged dummy token. Replaying the consumed credential and request through the gateway cannot forward again, and the reservation remains booked. A subsequent native launch with a fresh dummy credential can still complete.

This drill covers pre-dispatch cancellation, control loss after an accepted synthetic dispatch, and ordinary process cleanup in the selected runner. Provider credential revocation, detached processes outside the verified cgroups, and persistent restore still require separate evidence.

The public clamp trial records provider access and usage for one local tuple. Shared and production gateway deployment require separate qualification. Follow [F22](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/28).

## First live gateway result

On December 2, 2026, the protected factory revision below ran one public coding task through Codex CLI 0.173.0 on Linux arm64. A second Lima guest ran Agentgateway v1.8.0 and held the OpenAI API key. The builder received one launch credential. The gateway sent the reviewed public prompt through Responses HTTP with streaming enabled, a ceiling of 512 output tokens including reasoning, and no tools. The expected and returned model IDs were both `gpt-6.2-sol`. This is an observed provider alias. [Protected factory revision](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/bb1b4c27ef94c84e9274d695bf2815c930b42a964af575dab55638a3f4615f43)

| Observation | Result |
| --- | --- |
| Public task | Preserve integer percentages from 0 to 100 inclusive and clamp values outside that range in `percent.py`. |
| Dispatch | One reviewed projection, one durable launch reservation, one correlated provider result. The worker exited successfully and the gateway stopped. |
| Usage and spend | 96 input and 21 output tokens, including zero cached input and zero reasoning tokens. Ordinary list-price estimate of $0.000402. The full $4.617680 maximum remained reserved pending billing reconciliation. |
| Candidate | `f05e8f4d1045ba8859a8c1f7dcfce69ce722cbd69ca1c5f6c723163c0d8ea7b8` with the single parent `59f6f96b5c1b3c0d5b5911a63147a50183d3398537bf219274a0c6e67b25c10e`. |
| Review input | The model’s proposed file and restored `percent.py` shared SHA-256 `718344887fed69641e723a70f1dc74edbbc4d44d718ae646586674ce18956c57`. The 1,259-byte Git bundle had SHA-256 `f3705bbdc6bacb1418ab82291ae05c3d32988f11efc82cd055a4a13c7bcfe7c5`. |

The gateway trace and worker agreed on the upstream request ID, model, and total input and output counts. The provider completion supplied the cache and reasoning breakdown. The outer budget reserved the full model input window at the maximum applicable cache-write rate plus the capped output at the maximum output rate. The operator granted one dispatch before the trial. The local approval callback compared the actual native request and its outgoing projection to the exact authorized bytes. [Model pricing](https://developers.openai.com/api/docs/models/gpt-6.2-sol) · [Caching terms](https://developers.openai.com/api/docs/guides/prompt-caching)

The factory committed the returned file, ran behavioral checks in a separate confined process, and restored the Git bundle into an independent repository. The parent, changed path, file digest and tree matched the review input. A separate reviewer inspected the complete change, `return max(0, min(100, value))`, and independently reproduced its file digest. Both enrolled source repositories remained at their original revisions.

The owner approved that exact candidate through the authenticated local socket. Temporal recorded a successful handoff on the first attempt. After stopping both guests and restarting the Temporal development store, the operator checked the exact parent and child histories, the completed child's evidence digest, and the artifact bytes. A fresh clone of the handed-off bundle reproduced the reviewed commit. The ordinary `factory evidence` command needed a live polling process at the tested revision. The post-shutdown readback used the server histories directly.

This tuple satisfies the alpha’s live-route prerequisite for the fixed, tools-disabled public projection under ADR-0011. The public release procedure takes a pre-funded pool. The operator supplied the outer budget and one-use authorization for this run. General native requests, tool traffic and additional models need their own live evidence. The standalone alpha and installation-wide adoption have additional gates. Direct access keeps its own qualification. [F22 tracker](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/28) · [Direct qualification](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/29)
