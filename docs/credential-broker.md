# Run the OpenAI credential broker on macOS

Connect a provider once in a dedicated macOS login. Approve a batch of exact launches against one spending cap. The sandboxed workers can then run those launches without a Keychain prompt or a person approving each HTTP callback. This source-built alpha supports the reviewed, tools-disabled OpenAI Responses profiles on Apple Silicon. The ordinary signed CLI archive and the earlier live two-guest trial have separate qualification records. [F22 gateway decision](adr/0011-gateway-first-live-qualification.md) · [Broker decision](adr/0018-unattended-provider-broker.md)

## Install and connect once

The broker trusts OpenAI, the issuer of the key, to protect the Authorization header at its authenticated API endpoint and bill at the approved tariff. The broker sends the header only to that endpoint. The worker receives selected response fields. The response filter catches accidental verbatim key reflection, including JSON escapes and joined text deltas. An upstream that deliberately encodes the credential in generated output can disclose it. Choose a dedicated project key for this connection and revoke it at the provider if the endpoint or key is compromised. The local cap governs requests sent through this broker.

1. Create a standard macOS login named `nwfactorybroker` with its own login Keychain. Select one separate, non-root Mac account to run the factory controller and Lima. Set `controller_login` to that account's short login name. It can supervise multiple isolated workers across multiple repositories. Give only trusted operators access to the broker login.

2. Build the reviewed source **as the build user** with the pinned Go toolchain and Apple command-line tools. Use a new absolute output path inside a directory that only you or the administrator can modify. The build refuses directories with extended allow ACLs and directories writable by other accounts. The alpha's Keychain tests use the default hardened ad hoc signature, which binds access to the exact executable. An organization evaluating `FACTORY_BROKER_SIGN_IDENTITY` must also verify which other builds its signing identity would allow to read the item before enrolling a real key.

   ```sh
   bash scripts/build-credential-broker.sh "$PWD/factory-credential-broker"
   ```

3. Have the administrator independently verify the SHA-256 of the [installer](../scripts/install-credential-broker.py), the hardened executable, and the [LaunchAgent](../deploy/local/org.nwagentic.software-factory.credential-broker.plist). Supply those approved digests in order, followed by the selected controller login. The installer records that account’s numeric UID in the root-owned `controller.uid` file. The shell streams the three files without privileges. System Python verifies the exact installer bytes before executing them. The installer verifies the executable and LaunchAgent in root-only staging, including the native signature and exact LaunchAgent properties. It publishes the guard and installation with no-replace renames.

   ```sh
   set -o pipefail
   installer="$PWD/scripts/install-credential-broker.py"
   artifact="$PWD/factory-credential-broker"
   agent="$PWD/deploy/local/org.nwagentic.software-factory.credential-broker.plist"
   {
     for source in "$installer" "$artifact" "$agent"; do
       /usr/bin/stat -f '%z' "$source" && /bin/cat "$source" || exit 1
     done
   } | sudo /usr/bin/env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin LC_ALL=C \
      /usr/bin/python3 -I -S -c '
   import hashlib, re, sys
   stream = sys.stdin.buffer
   header = stream.readline(16)
   if not re.fullmatch(rb"[1-9][0-9]{0,5}\n", header):
       sys.exit("invalid installer length")
   source = stream.read(int(header))
   if len(source) != int(header) or hashlib.sha256(source).hexdigest() != sys.argv[1]:
       sys.exit("installer differs from the independently approved digest")
   del sys.argv[1]
   exec(compile(source, "<verified broker installer>", "exec"), {"__name__": "__main__"})
   ' "$approved_installer_sha" "$approved_binary_sha" "$approved_plist_sha" "$controller_login"
   ```

   Treat an interrupted install as occupied until the administrator has confirmed which directories were published. Leave the original guard and ledger in place on upgrades. The initial installer never replaces them. Before replacing an earlier development installation, stop the old broker and have an administrator retire its shared sockets and writable runtime directory. Startup refuses legacy endpoints. Retain and reconcile the original ledger and guard before bringing up the isolated installation. Stop the agent and reconcile held reservations before separately reviewing any change to the installed binary or signing identity.

4. Sign in to the **broker account** and unlock its login Keychain. Initialize a positive lifetime cap in integer micro-USD, then enter the project-scoped OpenAI key at the hidden prompt. Use the amount available after existing commitments. When migrating an active budget, drain and disable the previous writer, reconcile retained and uncertain reservations, and assign only the independently verified remainder. Initialization is exclusive and fails on an occupied or interrupted state directory.

   ```sh
   base='/Library/Application Support/NW Agentic Software Factory/Broker'
   broker="$base/factory-credential-broker"
   "$broker" init "$approved_remaining_micro_usd"
   "$broker" enroll
   mkdir -p "$HOME/Library/LaunchAgents"
   ln -s "$base/org.nwagentic.software-factory.credential-broker.plist" "$HOME/Library/LaunchAgents/"
   launchctl bootstrap "gui/$(id -u)" "$base/org.nwagentic.software-factory.credential-broker.plist"
   ```

   For a foreground session use `"$broker" serve` in place of the LaunchAgent. The broker checks its installed path, account and access controls. It listens on `$base/run/<controller-uid>/gateway.sock`, `control.sock`, and `readiness.sock`. The broker-owned directory admits only the enrolled controller through a macOS search ACL. The broker checks the kernel-reported UID again before processing any request. Credential reads disable Keychain interaction and validate the item's application-specific ACL. Operator sign-in after a reboot, a locked Keychain, and a new binary identity require attention. Repeated runs under the enrolled identity use the stored key without prompting.

### System Keychain preview

The source-built broker can enroll and read an OpenAI credential in System
Keychain. It selects this path only on an installation with a
protected administrator-owned `keychain.mode` marker. Readiness, approval and
dispatch use the same selected vault and exact-broker ACL. A missing or
unreadable item stays unavailable.

For a fresh preview installation, the source installer accepts the reviewed
[boot service definition](../deploy/local/org.nwagentic.software-factory.credential-broker.system.plist).
Build and independently review the native enrollment prompt alongside the
broker, and build the matching controller CLI from this same reviewed source:

```sh
bash scripts/build-credential-broker.sh --connect "$PWD/factory-openai-connect"
go build -trimpath -o "$PWD/factory-preview" ./cmd/factory
```

In step 3, set `agent` to the boot service definition, append
`"$PWD/factory-openai-connect"` to the streamed files and use this argument
list after the verified inline Python:

```sh
"$approved_installer_sha" --system-keychain "$approved_binary_sha" "$approved_plist_sha" "$approved_helper_sha" "$controller_login"
```

The installer verifies both hardened binaries and the service definition,
records the selected vault, and publishes the service under
`/Library/LaunchDaemons`. It refuses to overwrite a broker, guard or service.
The System service invokes `serve-system` and refuses to start if its protected
vault marker is missing. Broker operator commands, including grant approval,
also refuse to fall back to the login vault while the System service is
installed. Use a fresh installation for this preview.
Once System mode is validated, the unprivileged broker does not need to read
the administrator-owned LaunchDaemon directory to start or approve grants.

For this preview, use the system service in place of the login LaunchAgent in
step 4. After independently verifying the installed service definition, start
it as a macOS administrator:

```sh
sudo launchctl enable system/org.nwagentic.software-factory.credential-broker
sudo launchctl bootstrap system "/Library/LaunchDaemons/org.nwagentic.software-factory.credential-broker.plist"
```

The service runs under the dedicated standard account. A fresh installation
can report local credential readiness before funding. Start the installed
prompt from the enrolled controller's desktop:

```sh
"/Library/Application Support/NW Agentic Software Factory/Broker/factory-openai-connect"
```

Paste the key into the native prompt and confirm with macOS administrator
approval. Then, from the enrolled controller account, run:

```sh
"$PWD/factory-preview" credential-status
```

The result is `keychain-readable`, `keychain-unavailable`, `probe-busy` (retry), or
`broker-unreachable`; it exposes no key material. Check it before funding and
after rotation. If the prompt says the save is unconfirmed, retry **the same
key** for exact-match verification. Readiness alone can refer to an older key.
If the prompt reports a different saved key, follow the rotation procedure
below before trying a replacement. The helper sends the credential through an authenticated
local socket. The elevated broker runs the Keychain write in a child process with
an eight-second deadline. A timeout is unconfirmed because the item may already
have been committed; retry the same key for exact-match reconciliation. The
broker reports only credential readiness on its separate readiness endpoint.
An inspected incompatible Keychain access policy is a confirmed rejection;
follow the rotation procedure before reconnecting. An ACL inspection failure
is unconfirmed and calls for exact-match reconciliation.
A readable but malformed existing key is a confirmed conflict and also requires
rotation; repeating the same enrollment cannot replace it.

After independently approving a lifetime cap and reconciling any prior
commitments, initialize the System-mode ledger as the dedicated broker account
and restart the already bootstrapped system service:

```sh
broker='/Library/Application Support/NW Agentic Software Factory/Broker/factory-credential-broker'
sudo -u nwfactorybroker "$broker" init "$approved_remaining_micro_usd"
sudo launchctl kickstart -k system/org.nwagentic.software-factory.credential-broker
"$PWD/factory-preview" credential-status
```

Do not run the login-account `enroll` or LaunchAgent commands from step 4 in
System mode. Gateway requests and spending controls stay closed until the
approved ledger is initialized and the service restarts. A fresh installation
still needs an installed reboot qualification; record it as described below.
Keep existing broker state and spending records for a separately reviewed
migration.

#### Record the boot trial

The trial shows that launchd starts the System-mode broker at boot, under its
dedicated account and with no one signed in to that account, and that the
broker can then read the saved Keychain item. It makes no provider request and
needs no funding.

On a disposable Mac arm64, install the exact reviewed broker, enrollment
prompt and boot service definition as above. Enroll a synthetic key through
the native prompt. In Settings, save an enabled OpenAI connection with route
`openai-codex-funded-broker` and credential reference `macos-broker:openai`,
then confirm that **Check saved connection** reports the Keychain item
readable. Leave the dedicated broker account signed out.

From the enrolled controller account, record a baseline in a persistent,
private directory. Supply independently reviewed SHA-256 pins for the
controller CLI, the broker, the enrollment prompt and the service definition,
and the absolute path of the persistent Settings directory:

```bash
umask 077
verify_boot=(python3 -I scripts/check-broker-boot.py
  --factory "$factory" --settings "$settings_dir" --connection openai
  --factory-sha256 "$approved_factory_sha" --broker-sha256 "$approved_binary_sha"
  --helper-sha256 "$approved_helper_sha" --daemon-sha256 "$approved_plist_sha")
"${verify_boot[@]}" > "$trial_dir/before.json"
```

The check is read-only. It requires the protected, signed installed artifacts
to match the pins, the System Keychain marker and enrolled controller, a
service definition that starts the broker at load under the dedicated account,
a running system broker whose process belongs to that account, no GUI session
for that account, and an authenticated `keychain-readable` result for the
exact saved Settings revision.

Reboot and sign in only as the controller. Let launchd start the broker; do
not start, restart or kick it manually. Run the same command with the retained
baseline:

```bash
"${verify_boot[@]}" --before "$trial_dir/before.json" > "$trial_dir/after.json"
```

The comparison additionally requires a new boot session, the same pinned
artifacts, accounts, connection and Settings revision, and a broker on its
first launch since boot. Keep both receipts with the reviewed digests, and
record that the trial used no manual start. A failure prints only its reason
and exits with status 1. This procedure records the trial; the reboot
qualification stays open until a trial on a fresh installation passes.

## Connect the worker journal

Use a dedicated worker journal for each enrolled worker configuration. The controller owns the journal, observes the isolated worker, and reports whether it is running. Before funding, decide whether you trust that controller account to report worker state accurately. Each funded grant must name its controller UID and explicitly select `"worker_liveness_authority": "controller-journal"`. An omitted or unsupported choice is refused.

The broker takes the worker step's existing lock, checks the controller's recent observation for the exact launch, and records the spending reservation. The broker independently enforces the approved request, bearer, spending limit and revocation. If the trusted controller is compromised and obtains the one-use bearer, it can falsely report a running worker and consume that exact funded request. Deployments that require independent proof of guest execution need a separate source of attestation. Only approve controllers whose observation you can rely on.

Build the controller and worker from the broker-capable revision. Set `"credential_broker": true` on the trusted native worker configuration for the reviewed Sol route or funded Luna route. The prepared launch must carry the same setting so its request digest commits to broker-controlled spending and cancellation. Keep the broker's `run/<controller-uid>/control.sock` on the controller host. The guest relay forwards only `run/<controller-uid>/gateway.sock`.

The broker releases the installation spending lock while waiting for an individual worker. Other ready workers can reserve during that wait. The broker checks the current approval and spend checkpoint again under the worker lock before reserving.

As the controller, create a fresh, empty journal at a canonical path outside Git. Its ancestors must permit the broker to traverse the path. A private subdirectory under `/Users/Shared` is one option. Give the broker read-only inherited access **before** enrolling the worker with this `state_root`. These ACLs apply to new steps, locks and atomically replaced receipts. Keep each worker's private configuration, unrelated journals and the broker spending ledger outside this directory. Preserve an existing journal and its evidence when retiring a previous worker configuration.

```sh
mkdir -m 0700 "$worker_journal" || exit 1
chmod +a 'user:nwfactorybroker allow list,search,readattr,readsecurity,directory_inherit' "$worker_journal" || exit 1
chmod +a 'user:nwfactorybroker allow read,readattr,readsecurity,file_inherit,directory_inherit,only_inherit' "$worker_journal" || exit 1
```

Record the controller's numeric UID, the worker's journal ID from `factory-worker doctor` and the pinned profile from the trusted preparation. Keep ordinary POSIX permissions at 0700 for directories and 0600 for records. The controller normally observes a running worker every two seconds. At admission the broker checks that the named controller reported the exact worker running within the last 30 seconds. A missing, stale, mismatched or canceled observation stops before a spending reservation. Resume normal observation to refresh a still-running worker.

## Approve and run a batch

Prepare the pinned reviewed Codex worker as in [the worker profile guide](native-profiles.md). For an admitted public-file task, save the original output of `factory delivery prepare-attempt` before supplying its managed launch grant. Confirm that the measured effect authorizes the reviewed provider route. The broker grant and the worker launch grant are separate. [Prepare the builder attempt](delivery-fixture.md#deliver-an-enrolled-public-python-file-through-the-synthetic-route) · [Inspect the prepared attempt](managed-launch.md#inspect-the-next-delivery-before-authorizing-it)

Stage a fresh bearer for each launch inside its own builder's verified, swap-disabled tmpfs. Use the controller login selected at installation. Provision a private SSH agent with the approved control identity. Independently record the builder's runner ID, boot ID, SSH port and login, Ed25519 host public key and client public key from trusted provisioning. The enrollment JSON uses `schema_version: 1`, `runner_id`, `boot_id`, `ssh_port`, `ssh_user`, `ssh_host_key`, and `ssh_client_key`. Each key is an `ssh-ed25519` public key followed by its base64 payload. Keep the enrollment's reviewed SHA-256 with the operator's records. Use a separate enrollment when a builder or its identity changes.

```bash
umask 077
jq -e '.facts.effect.model_route == "reviewed-provider-responses" and .request.credential_broker == true' "$prepared" >/dev/null || exit 1
jq -e '.request' "$prepared" > "$worker_request" || exit 1
unit=$("$broker" unit < "$worker_request") || exit 1
relay=(python3 -I scripts/broker-worker-relay.py --enrollment "$builder_enrollment"
  --enrollment-sha256 "$reviewed_builder_sha" --ssh-agent-socket "$control_agent_socket")
request_args=(--request "$worker_request" --request-sha256 "$reviewed_request_file_sha")
"${relay[@]}" stage "${request_args[@]}" > "$stage_receipt" || exit 1
worker_key_sha=$(jq -er --arg enrollment "$reviewed_builder_sha" --arg request "$reviewed_request_file_sha" \
  --arg unit "$unit" --slurpfile w "$worker_request" 'select(.builder_enrollment_sha256 == $enrollment
    and .prepared_request_sha256 == $request and .unit_name == $unit and .boot_id == $w[0].boot_id
    and .runner_id == $w[0].runner_id) | .credential_sha256' "$stage_receipt") || exit 1
"${relay[@]}" relay
```

Use the independently reviewed digest of the exact launch **file bytes** for `reviewed_request_file_sha`. The separately recorded worker journal digest identifies the parsed request. Run the relay in its own process. It forwards the builder socket to the broker. The reusable provider credential stays in the broker account. The macOS directory ACL restricts all three sockets to the enrolled controller. Gateway dispatch, durable cancellation, and Keychain readiness each have an independent Unix listener and quota. Each accepts up to 32 connection attempts per second with a burst of 16, including attempts that fail authentication. Each allows four simultaneous connections from the controller and a burst of four HTTP requests replenished at two per second. A stalled Keychain read runs in a child process with a two-second deadline on the readiness socket, so it cannot use a cancellation connection. Workers under this controller share the gateway quota. The guest relay never opens the controller’s cancellation socket.

The gateway, control, and readiness sockets have separate limits. Each accepts connections using a burst of 16 permits replenished at 32 per second, including connections it subsequently rejects. A listener can reserve one permit while waiting for a connection. Each socket allows up to 16 admitted connections and a burst of 16 HTTP requests replenished at eight per second. Each account gets up to four admitted connections and a burst of four HTTP requests replenished at two per second. Revocation and close-undispatched use the control socket; readiness uses its own socket and admits at most one in-flight Keychain probe. Multiple workers using the same controller account share its quota. These limits apply before grant authorization or spending. Clients allowed to connect to the same socket share its operating-system listen queue and can still delay each other before broker admission. The relay reaches the gateway socket only.

The fixed Sol clamp profile and the initial funded Luna public-file profile can use the paid route. Synthetic worker profiles have separate permissions. For each funded public-file launch, use the reviewed worker request, the bearer digest for **that unit**, the approved public IPv4 address of `api.openai.com`, the expected response model and current tariff evidence. Pin the independent evidence document and supply conservative integer micro-USD rates per million tokens covering the actual provider project, context band, cache write and output charges. The broker fixes the projection and service tier, reserves **1,050,000 input tokens** and **512 output tokens**, and rounds up to a whole micro-USD. A small task can therefore require a substantial reservation. The operator verifies the tariff, its scope and its validity through the end of the grant window. [Provider pricing](https://developers.openai.com/api/docs/pricing)

The following creates one plan entry. `rates.json` supplies `pricing_evidence_sha256`, `input_micro_usd_per_million`, `cache_write_micro_usd_per_million` and `output_micro_usd_per_million`. Review those values with the source evidence. Use the launch's UTC timestamps. Each window is at most ten minutes. Distinct launches can have different windows.

```sh
jq '.public_task' "$worker_request" > task.json
factory-spend-authz public-task-projection --input task.json --format proof > projection.json
"$broker" route "$peer_ipv4" > route.json
jq -n --slurpfile w "$worker_request" --slurpfile p projection.json --slurpfile r route.json \
  --slurpfile rates rates.json --arg bearer "$worker_key_sha" --arg ip "$peer_ipv4" \
  --slurpfile prepared "$prepared" --arg state "$worker_journal" --arg journal "$worker_journal_id" \
  --argjson uid "$controller_uid" --arg observed "$expected_response_model" \
  '$w[0] as $w | {schema_version:1, launch:$w.ref, public_task:$w.public_task,
    credential_sha256:$bearer, peer_ipv4:$ip, observed_model:$observed,
    worker:{state_root:$state, journal_sha256:$journal, request_sha256:$prepared[0].facts.binding.request_sha256},
    worker_uid:$uid, worker_liveness_authority:"controller-journal", worker_profile_sha256:$w.profile_sha256,
    not_before:$w.issued_at, reviewed_quote:($rates[0] + $r[0] + {
      schema_version:1, model:$p[0].binding.model,
      projected_request_sha256:$p[0].request_sha256, max_input_tokens:1050000,
      max_output_tokens:512, dispatches:1, expires_at:$w.deadline})}' > grant-one.json
jq -s '.' grant-one.json grant-two.json > plan.json
shasum -a 256 plan.json
```

Run the following as the broker operator with the **independently reviewed** digest. A successful command binds the entire batch atomically to the enrolled provider connection. Future windows can be approved together. Identical resubmission preserves the existing grants. An altered duplicate rejects the whole batch. If an earlier development build accepted a grant without a liveness authority, keep its spending records, reconcile its reservation, and use a fresh launch reference for the new approval. Workers cannot issue grants or change the budget over the socket.

```sh
"$broker" approve "$reviewed_plan_sha" < plan.json
```

Start the prepared workers through their usual isolated launch path. Each authorized bearer can send one matching projection. The broker holds the entire worst-case amount durably before accessing the key. It sends the reconstructed, reviewed body in one TLS request to the pinned IP, with hostname verification for `api.openai.com`. It returns validated response fields to the worker. A replay, conflicting project/launch credential, unsupported task, exhausted budget or expired grant cannot authorize another paid dispatch. A key mismatch or locked Keychain stops before network dispatch. A provider-side revocation may first be observed as an upstream rejection. The reservation stays held on every uncertain outcome. After the worker stops, release the corresponding guest credential with `"${relay[@]}" retire "${request_args[@]}"`.

After reading the verified controller's complete request, the broker sends empty interim HTTP responses while it checks authorization and waits for the provider. The worker receives the final output after validation. The request has a three-minute limit starting before authorization. An earlier grant expiry ends the exchange. A timeout retains any committed reservation.

## Cancel a funded launch

Approve the broker grant before submitting the corresponding managed worker launch. Cancel a broker-backed launch through the factory's normal cancellation path. The controller asks the broker to record permanent revocation of that exact launch in its independent checkpoint and requests worker cleanup. Revocation is scoped to the original controller UID. Replaying an older worker journal, restarting either process or resubmitting the approval cannot reopen revoked spending.

The two outcomes are tracked separately. A successful revocation prevents new reservations. A reservation already committed can still complete, and its charge stays held. An unreachable broker or a lost reply leaves revocation unconfirmed. The controller retries on the next observation. Once the controller records the broker's acknowledgement, it can finish worker cleanup across a restart even if the broker goes offline. The broker operator can also revoke the exact approved reference directly. Revoking a started launch requires an existing grant for that controller.

If you cancel before a worker starts, the factory first closes local launch admission. The broker then records closure for that controller and launch, including when no grant has been issued. A plan arriving after an acknowledged cancellation cannot fund the same reference. A cancellation before funding does not consume a paid grant slot. Use a fresh launch reference for later work.

The broker retains up to 96 cancellations before funding per controller UID in the guard's `closed-launches` directory. The main checkpoint records the expected digest for the enrolled controller’s file. Repeating a recorded closure uses the existing slot. At capacity, a new unfunded cancellation that needs another slot remains unconfirmed. Previously funded grants can still be revoked. Back up the entire guard, including this directory and its file metadata, when retaining the spending ledger and review records.

If the workflow cannot read its managed plan, or you suspect the controller has been compromised, use the broker operator command to confirm revocation directly. It works from the separately retained reviewed request and verifies the broker's own records independently of anything the controller reports. Extract the reference, independently verify the SHA-256 of that reference file, and run the following as the broker operator. Repeating the exact revocation is safe. Restore the managed plan and resume worker cleanup if its stop was unconfirmed.

```sh
umask 077
jq -e '.ref' "$worker_request" > "$launch_ref"
"$broker" revoke "$reviewed_ref_sha" < "$launch_ref"
```

The operator revocation reads the independent broker policy records without
opening either Keychain vault. If the vault-mode marker is missing or damaged,
new funding remains unavailable, but an already approved launch can still be
revoked from its verified reference.

## Stop, reconcile and recover

Before moving state, replacing a binary, rotating the key, or uninstalling,
stop accepting new work, drain or reconcile funded launches, stop the relay,
and retire its launch credentials. Stop the service for the mode you
installed and verify it has stopped. Preserve all uncertain reservations.

- Preserve the complete fixed state directory and its file metadata, including lock files, approvals, configuration and reservations. Preserve the separate guard at `/private/var/db/nw-agentic-factory-broker` independently of ordinary worker and state backups. It pins the installation, approvals and ledger. Restoring older state in the original directory, losing the guard, or interrupting an update can leave the two records inconsistent. Dispatch then stops. Keep both records for reconciliation. Restoring the entire Mac, including that guard, to an older time also requires reconciliation with the provider before starting the service. Reconcile held amounts against the independent provider record before explicitly funding a successor installation. The alpha retains at most 96 grants and 96 reservations and has no automatic refund or pool-reset command.
### Login Keychain recovery

In the broker account, stop its LaunchAgent and confirm the job is absent
before working on its state:

```sh
launchctl bootout "gui/$(id -u)/org.nwagentic.software-factory.credential-broker"
```

To rotate, revoke the old key at the provider. Remove only the
`openai-api-key` generic password for service
`org.nwagentic.software-factory.credential-broker` from the broker account's
login Keychain. Run `"$broker" enroll` for the replacement and start the
LaunchAgent again. To uninstall, remove the LaunchAgent link and the
administrator-installed broker executable after shutdown. Keep the state
and independent guard. Revoke and remove the login Keychain item when
retiring the connection.

An existing item with empty, oversized or invalid key content is a rotation
conflict. Enrollment leaves it in place; remove it only after reviewing the
provider-side key and the broker's retained state.

### System Keychain recovery

Use the `system` launchd domain as a macOS administrator. Disable automatic
starts while the service or its state is under maintenance:

```sh
job=system/org.nwagentic.software-factory.credential-broker
sudo launchctl disable "$job"
sudo launchctl bootout "$job"
sudo launchctl print "$job"
```

Confirm that the last command reports the service is absent and that its
broker process has stopped before moving state. If you cannot confirm
shutdown, keep the state and guard in place and reconcile the service.

To rotate, revoke the old key at the provider. In Keychain Access, select
**System** and remove only the `openai-api-key` generic password for service
`org.nwagentic.software-factory.credential-broker`. From the enrolled
controller's desktop, use the installed native prompt to save the replacement
with macOS administrator approval. Resume using the independently verified
service definition:

```sh
sudo launchctl enable "$job"
sudo launchctl bootstrap system "/Library/LaunchDaemons/org.nwagentic.software-factory.credential-broker.plist"
```

Verify local credential readiness under the enrolled controller before
approving work. Existing grants remain bound to the old connection. Review
fresh launches against the remaining cap. A rebuilt ad hoc broker can
require Keychain reenrollment when its executable identity changes.

To uninstall, leave the service disabled and remove its definition from
`/Library/LaunchDaemons`. Remove the administrator-installed
`factory-credential-broker` and `factory-openai-connect` executables from the
Broker directory. Keep the complete state directory and independent guard
with their original metadata for audit and recovery. If you are retiring the
connection, revoke its provider key and remove the same item from System
Keychain. Reconcile and retire any legacy credentials separately.

## Verify without provider spend

On macOS run `bash internal/brokervault/testdata/check_keychain.sh` to verify two unattended uses, oversized stored-item detection, refusal of a different signed executable and locked-store handling with a disposable Keychain. Run `go test -race ./cmd/factory-credential-broker ./internal/broker... ./internal/spend` for the spending, transport, native response and listener tests. Synthetic tests use a local TLS peer. No credentials from the user's login Keychain are required.

Run the combined Settings and Keychain fixture on macOS with cgo enabled:

```sh
go test -race -tags integration -count=1 -run '^TestSettingsDeliveryThroughDisposableKeychain$' ./internal/brokertransport
```

It saves and restores Settings for two repository scopes and sends synthetic
worker requests over a Unix socket authenticated with the macOS peer UID. The
broker reads the credential from a signed, disposable Keychain fixture and
sends it to a local TLS provider. The test covers repeated use, restarts, a
locked vault, rotation, and reservations after a failed or uncertain dispatch.
Afterwards it scans the original and restored Settings, the worker journals,
the broker's spending state, and the disposable Keychain file for both
synthetic key values. The fixture runs as the current macOS account with a
host-side worker journal, so the dedicated broker account and the Lima guest
still need a combined installation trial.

To include the pinned Lima guest, create a new disposable worker lab on macOS
arm64 with Lima 2.2.1 and point the same test at its state directory:

```sh
lab="$(mktemp -d /private/tmp/nwaf-custody-vm.XXXXXX)"
bash scripts/worker-lab.sh "$lab/lima"
FACTORY_TEST_LIMA_CUSTODY_HOME="$lab/lima" \
  go test -race -tags integration -count=1 -run '^TestSettingsDeliveryThroughDisposableKeychain$' ./internal/brokertransport
LIMA_HOME="$lab/lima" limactl stop factory-f03
LIMA_HOME="$lab/lima" limactl delete factory-f03
```

The guest run uses the production SSH relay with a temporary host socket. The
relay pins the disposable guest's SSH identity and boot, verifies that `/run`
is tmpfs and swap is off, and retires its lease and socket afterwards. A
client in the guest sends the synthetic requests over the relay, and the test
checks that the unprivileged worker account cannot read the relay socket
directly. This covers the wire and custody path with a host-side worker
journal. The dedicated broker account and a complete installed worker launch
remain for the installation trial.
