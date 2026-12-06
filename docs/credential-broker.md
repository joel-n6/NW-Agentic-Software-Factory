# Run the OpenAI credential broker on macOS

Connect a provider once in a dedicated macOS login. Approve a batch of exact launches against one spending cap. The sandboxed workers can then run those launches without a Keychain prompt or a person approving each HTTP callback. This source-built alpha supports the reviewed, tools-disabled OpenAI Responses profiles on Apple Silicon. The ordinary signed CLI archive and the earlier live two-guest trial have separate qualification records. [F22 gateway decision](adr/0011-gateway-first-live-qualification.md) · [Broker decision](adr/0018-unattended-provider-broker.md)

## Install and connect once

1. Create a standard macOS login named `nwfactorybroker` with its own login Keychain. Use a different account for the factory checkout, controller, workers and Lima. Give only trusted operators access to the broker login. This boundary protects the credential and the spending ledger from code running under the ordinary factory account. Root and the broker administrator are trusted.
2. From a reviewed source revision, build with the pinned Go toolchain and Apple command-line tools. The build signs a hardened executable and prints its SHA-256. By default the Keychain trusts this exact local build. For a managed signing identity set `FACTORY_BROKER_SIGN_IDENTITY` to its codesigning identity before building. Use a fresh output path.

   ```sh
   bash scripts/build-credential-broker.sh "$PWD/factory-credential-broker"
   ```

3. As administrator, verify the build digest and install the executable. Use a fresh broker installation for initial setup. Preserve the existing state directory when upgrading. The service directory grants clients access to the Unix socket and reserves directory writes for the broker.

   ```sh
   base='/Library/Application Support/NW Agentic Software Factory/Broker'
   sudo install -d -o root -g wheel -m 0755 "$(dirname "$base")" "$base"
   sudo install -o root -g wheel -m 0755 ./factory-credential-broker "$base/factory-credential-broker"
   sudo install -d -o nwfactorybroker -g staff -m 0700 "$base/state"
   sudo install -d -o nwfactorybroker -g staff -m 0711 "$base/run"
   sudo install -o root -g wheel -m 0644 deploy/local/org.nwagentic.software-factory.credential-broker.plist "$base/"
   ```

4. Sign in to the **broker account** and unlock its login Keychain. Initialize a positive lifetime cap in integer micro-USD, then enter the project-scoped OpenAI key at the hidden prompt. Use the amount available after existing commitments. When migrating an active budget, drain and disable the previous writer, reconcile retained and uncertain reservations, and assign only the independently verified remainder. Never treat the original budget total as fresh money. Initialization is exclusive and fails on an occupied or interrupted state directory.

   ```sh
   base='/Library/Application Support/NW Agentic Software Factory/Broker'
   broker="$base/factory-credential-broker"
   "$broker" init "$approved_remaining_micro_usd"
   "$broker" enroll
   mkdir -p "$HOME/Library/LaunchAgents"
   ln -s "$base/org.nwagentic.software-factory.credential-broker.plist" "$HOME/Library/LaunchAgents/"
   launchctl bootstrap "gui/$(id -u)" "$base/org.nwagentic.software-factory.credential-broker.plist"
   ```

   For a foreground session use `"$broker" serve` in place of the LaunchAgent. The broker checks its installed path, account and directory ownership. It listens on `$base/run/gateway.sock`. Credential reads disable Keychain interaction and validate the item's application-specific ACL. Operator sign-in after a reboot, a locked Keychain, and a new binary identity require attention. Repeated runs under the enrolled identity use the stored key without prompting.

## Approve and run a batch

Prepare the pinned reviewed Codex worker as in [the worker profile guide](native-profiles.md). For an admitted public-file task, save the original output of `factory delivery prepare-attempt` before supplying its managed launch grant. Confirm that the measured effect authorizes the reviewed provider route. The broker grant and the worker launch grant are separate. [Prepare the builder attempt](delivery-fixture.md#deliver-an-enrolled-public-python-file-through-the-synthetic-route) · [Inspect the prepared attempt](managed-launch.md#inspect-the-next-delivery-before-authorizing-it)

Stage a fresh bearer for each launch inside its own builder's verified, swap-disabled tmpfs. Supply the canonical builder Lima home, canonical Lima 2.2.1 executable and its independently verified SHA-256. The read-only `unit` command derives the systemd unit with the worker's own validation and serialization.

```bash
umask 077
jq -e '.facts.effect.model_route == "reviewed-provider-responses"' "$prepared" >/dev/null || exit 1
jq -e '.request' "$prepared" > "$worker_request" || exit 1
unit=$("$broker" unit < "$worker_request") || exit 1
relay=(python3 -I scripts/broker-worker-relay.py --lima "$limactl_path" --lima-sha256 "$limactl_sha" --builder-home "$builder_home")
worker_key_sha=$("${relay[@]}" stage "${unit}.token")
"${relay[@]}" relay
```

Run the relay in its own process. It forwards the builder socket to the installed broker. Only the single-use bearer and its digest participate in worker provisioning. Keep the reusable provider credential in the broker account.

For each initial public-file launch, use the reviewed worker request, the bearer digest for **that unit**, the approved public IPv4 address of `api.openai.com`, the expected response model and current tariff evidence. Pin the independent evidence document and supply conservative integer micro-USD rates per million tokens covering the actual provider project, context band, cache write and output charges. The broker fixes the projection and service tier, reserves **1,050,000 input tokens** and **512 output tokens**, and rounds up to a whole micro-USD. A small task can therefore require a substantial reservation. The operator verifies the tariff, its scope and its validity through the end of the grant window. [Provider pricing](https://developers.openai.com/api/docs/pricing)

The following creates one plan entry. `rates.json` supplies `pricing_evidence_sha256`, `input_micro_usd_per_million`, `cache_write_micro_usd_per_million` and `output_micro_usd_per_million`. Review those values with the source evidence. Use the launch's UTC timestamps. Each window is at most ten minutes. Distinct launches can have different windows.

```sh
jq '.public_task' "$worker_request" > task.json
factory-spend-authz public-task-projection --input task.json --format proof > projection.json
"$broker" route "$peer_ipv4" > route.json
jq -n --slurpfile w "$worker_request" --slurpfile p projection.json --slurpfile r route.json \
  --slurpfile rates rates.json --arg bearer "$worker_key_sha" --arg ip "$peer_ipv4" \
  --arg observed "$expected_response_model" \
  '$w[0] as $w | {schema_version:1, launch:$w.ref, public_task:$w.public_task,
    credential_sha256:$bearer, peer_ipv4:$ip, observed_model:$observed,
    not_before:$w.issued_at, reviewed_quote:($rates[0] + $r[0] + {
      schema_version:1, model:($p[0].binding.model // "gpt-6.2-sol"),
      projected_request_sha256:$p[0].request_sha256, max_input_tokens:1050000,
      max_output_tokens:512, dispatches:1, expires_at:$w.deadline})}' > grant-one.json
jq -s '.' grant-one.json grant-two.json > plan.json
shasum -a 256 plan.json
```

Run the following as the broker operator with the **independently reviewed** digest. A successful command binds the entire batch atomically to the enrolled provider connection. Future windows can be approved together. Identical resubmission preserves the existing grants. An altered duplicate rejects the whole batch. Workers cannot issue grants or change the budget over the socket.

```sh
"$broker" approve "$reviewed_plan_sha" < plan.json
```

Start the prepared workers through their usual isolated launch path. Each authorized bearer can send one matching projection. The broker holds the entire worst-case amount durably before accessing the key. It sends the reconstructed, reviewed body in one TLS request to the pinned IP, with hostname verification for `api.openai.com`. It returns validated response fields to the worker. A replay, conflicting project/launch credential, unsupported task, exhausted budget or expired grant cannot authorize another paid dispatch. A key mismatch or locked Keychain stops before network dispatch. A provider-side revocation may first be observed as an upstream rejection. The reservation stays held on every uncertain outcome. After the worker stops, release the corresponding guest credential with `"${relay[@]}" retire "${unit}.token"`.

The broker sends empty interim HTTP responses while it validates a slow provider response. The worker receives the final output only after validation. The earlier of the grant expiry and a three-minute exchange limit ends the request. A timeout retains the reservation.

## Stop, reconcile and recover

- Stop the LaunchAgent with `launchctl bootout "gui/$(id -u)/org.nwagentic.software-factory.credential-broker"` in the broker account. Stop the worker relay and retire its launch tokens. Stop the broker before moving its state or replacing its binary.
- Preserve the complete fixed state directory and its file metadata, including lock files, approvals, configuration and reservations. The ledger is bound to the original directory identity. The broker refuses to start against missing or inconsistent state. Never restore a stale snapshot to resume spending: it can omit a dispatch made after that snapshot. Reconcile held amounts against the independent provider record before explicitly funding a successor installation. The alpha retains at most 96 grants and 96 reservations and has no automatic refund or pool-reset command.
- To rotate, revoke the old key at the provider. In the broker account's Keychain Access remove the generic password with service `org.nwagentic.software-factory.credential-broker` and account `openai-api-key`, then enroll the replacement. Existing grants remain pinned to the previous connection. Review new launches against the remaining cap. A changed local ad hoc binary identity may require reenrollment; keep the ledger and reconcile uncertainty before upgrading.
- To uninstall, stop the agent, remove its LaunchAgent link and the administrator-installed executable. Keep the ledger for audit. Remove the Keychain item and revoke its provider credential when retiring the connection. Older Python enrollment or file-backed release approvals cannot activate the broker. Retire any old provider key and remove its legacy item or plaintext file after reconciliation.

## Verify without provider spend

On macOS run `bash internal/brokervault/testdata/check_keychain.sh` to verify two unattended uses, refusal of a different signed executable and locked-store handling with a disposable Keychain. Run `go test -race ./cmd/factory-credential-broker ./internal/broker... ./internal/spend` for the spending, transport, native response and listener tests. Synthetic tests use a local TLS peer. No credentials from the user's login Keychain are required.
