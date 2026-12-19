# Run the OpenAI credential broker on macOS

The broker holds a project-scoped OpenAI API key for the factory. It runs under a dedicated macOS account. You approve a batch of exact launches against one spending cap. The sandboxed workers then run those launches without a Keychain prompt and without a person approving each HTTP callback. This source-built alpha supports the reviewed, tools-disabled OpenAI Responses profiles on Apple Silicon. The ordinary signed CLI archive and the earlier live two-guest trial have separate qualification records. [F22 gateway decision](adr/0011-gateway-first-live-qualification.md) · [Broker decision](adr/0018-unattended-provider-broker.md)

The broker trusts OpenAI, the issuer of the key, to protect the Authorization header at its authenticated API endpoint and to bill at the approved tariff. The broker sends the header only to that endpoint. The worker receives selected response fields. The response filter catches accidental verbatim reflection of the key, including JSON escapes and joined text deltas. An upstream that deliberately encodes the credential in generated output can still disclose it. Choose a dedicated project key for this connection. If the endpoint or key is compromised, revoke the key at the provider. The local cap governs only requests sent through this broker.

## Choose where the key is stored

| | System Keychain | Login Keychain |
| --- | --- | --- |
| How you store the key | **Connect OpenAI**, **Replace OpenAI key** and **Remove OpenAI key** in the console's Settings, or the installed macOS prompt | `factory-credential-broker enroll` at a hidden prompt in the broker account's terminal |
| How the broker runs | A boot service (LaunchDaemon) under the dedicated account, with no one signed in to that account | A LaunchAgent, or a foreground `serve`, in a signed-in broker session with an unlocked login Keychain |
| Qualification | Preview. A fresh installed reboot trial is still open ([record it](#record-the-boot-trial)) | Earlier fixtures. The dedicated-account installed trial is still open |

Use System Keychain to store the key from the console. The key goes only into the native macOS prompt. The browser page, the console server and the settings file never receive it. The console's request to open the prompt carries no body and no query, and the server refuses one that does. The installer selects the vault once, on a fresh installation. The two modes do not fall back to each other.

Both modes need the following:

- A standard macOS login named `nwfactorybroker` with its own login Keychain.
- One separate, non-root Mac account that runs the factory controller, the console and Lima. This is the **controller login**. It can supervise multiple isolated workers across multiple repositories.

Give only trusted operators access to the broker login.

## Developer ID transition

[ADR-0031](adr/0031-broker-identity.md) proposes an opt-in transition for
existing System Keychain installations. The default ad hoc build stays
available. A team build trusts future Developer ID Application signatures
from the same Apple team for the dedicated broker identifier. Review who
can sign with that identity before proceeding.

**Check the installed launch definition first.** Identity migration
requires both installed plists to use `serve-system` and remain unchanged.
If they use `serve`, first complete an ordinary `--upgrade-system` with
a continuity-compatible broker that supports `serve-system`. Verify the
connection and funding records after reboot, then use that installation
as the rollback baseline. If no compatible build exists, leave the service
running and stop here. Do not edit the installed plists by hand.

Build a clean reviewed revision with an explicit signing certificate
fingerprint. Independently verify the signature, designated requirement,
team, artifact hashes and separate Keychain service. Retain the original
broker. Rehearse both directions and reboot with synthetic data first.

```sh
FACTORY_BROKER_SIGN_IDENTITY="$certificate_fingerprint" \
  bash scripts/build-credential-broker.sh --developer-id "$incoming_broker"
/usr/bin/python3 -I -S scripts/install-credential-broker.py \
  --check-identity adopt "$team_id" "$incoming_broker"
```

The standard continuity check must reject the initial transition.
Follow the offline upgrade steps below, substituting the identity check
above and replacing `--upgrade-system` with `--migrate-identity adopt "$team_id"`.
Keep the same three incoming and four incumbent digest arguments and the
controller login. Supply the unchanged prompt and launch definition.
Do not combine this with a remount. Resume an interruption only with the
original direction, team and verified inputs.

After adoption, enroll a separate item through **Connect OpenAI**.
The Developer ID build uses the original service name with a
`.developer-id` suffix. Never export the old item. Verify readiness,
the funding records and a reboot before new work. Future upgrades under
that identity use ordinary continuity checks.

For rollback, repeat the same offline procedure with `rollback` in both
identity commands. Pin the current installation as incumbent and the
retained original as incoming. Keep the current ledger and guard. Verify
the original item after restarting and after reboot. Removing one item
does not retire the other. Reconcile both when retiring the connection.

## Install the broker with System Keychain

1. **Build** the reviewed source as the build user, with the pinned Go toolchain and the Apple command-line tools. Build the broker, the native enrollment prompt and the matching controller CLI from the same revision. Use new absolute output paths inside a directory that only you or the administrator can modify. The build refuses directories with extended allow ACLs and directories writable by other accounts.

   ```sh
   bash scripts/build-credential-broker.sh "$PWD/factory-credential-broker"
   bash scripts/build-credential-broker.sh --connect "$PWD/factory-openai-connect"
   go build -trimpath -o "$PWD/factory-preview" ./cmd/factory
   ```

   The alpha's Keychain tests use the default hardened ad hoc signature, which binds access to the exact executable. An organization evaluating `FACTORY_BROKER_SIGN_IDENTITY` must also verify which other builds its signing identity would allow to read the item. Do that before enrolling a real key.

2. **Verify and install.** Have the administrator independently verify the SHA-256 of each of these files:
   - the [installer](../scripts/install-credential-broker.py)
   - the hardened broker
   - the [boot service definition](../deploy/local/org.nwagentic.software-factory.credential-broker.system.plist)
   - the enrollment prompt

   Supply those approved digests in order, then the controller login's short name. The shell streams the four files without privileges. System Python checks the exact installer bytes before running them.

   ```sh
   set -o pipefail
   installer="$PWD/scripts/install-credential-broker.py"
   artifact="$PWD/factory-credential-broker"
   agent="$PWD/deploy/local/org.nwagentic.software-factory.credential-broker.system.plist"
   helper="$PWD/factory-openai-connect"
   {
     for source in "$installer" "$artifact" "$agent" "$helper"; do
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
   ' "$approved_installer_sha" --system-keychain "$approved_binary_sha" "$approved_plist_sha" "$approved_helper_sha" "$controller_login"
   ```

   The installer verifies both hardened binaries and the service definition in root-only staging. It checks their native signatures and the exact service properties. It also does the following:
   - Records the controller login's numeric UID in the root-owned `controller.uid` file.
   - Records the selected vault in the protected `keychain.mode` marker.
   - Publishes the guard and installation with no-replace renames.
   - Publishes the service under `/Library/LaunchDaemons`.

   It refuses to overwrite a broker, guard or service, so use a fresh installation. Treat an interrupted install as occupied until the administrator has confirmed which directories were published.

   The System service runs `serve-system`. It refuses to start if its protected vault marker is missing. Broker operator commands, including grant approval, also refuse to fall back to the login vault while the System service is installed. Once System mode is validated, the unprivileged broker does not need to read the administrator-owned LaunchDaemon directory to start or to approve grants.

3. **Start the service.** As a macOS administrator, independently verify the installed service definition, then run:

   ```sh
   sudo launchctl enable system/org.nwagentic.software-factory.credential-broker
   sudo launchctl bootstrap system "/Library/LaunchDaemons/org.nwagentic.software-factory.credential-broker.plist"
   ```

   The service runs under the dedicated broker account. Before you fund it, it can report local credential readiness, but gateway requests and spending controls stay closed.

## Upgrade an older System broker

Run `factory credential-status` from the enrolled controller. A successful status
response on the authenticated legacy control socket when the readiness socket
is absent gives `broker-upgrade-required`. A stopped service or an ambiguous
busy or unavailable response on the control socket gives `broker-unreachable`.
Check the installed service definition before deciding to upgrade. With a current service, `probe-busy` means retry
shortly and `keychain-unavailable` means the selected item could not be
read. Checking does not change Settings or authorize spending.

The ordinary `--upgrade-system` procedure below targets the earlier System Keychain service
with `serve` and installations that already use `serve-system`. It does not convert login Keychain installations. Keep login
installations on their own [recovery path](#login-keychain-recovery).

**Check compatibility while the current service is still running.** A CLI
upgrade can keep an independently pinned, compatible broker. Do not rebuild
or replace the broker just to update the console. For a broker replacement,
verify the incoming artifact against the approved digest first. As the
controller, run this read-only check with the absolute incoming binary path.

```sh
/usr/bin/python3 -I -S scripts/install-credential-broker.py --check-continuity "$incoming_broker"
```

A matching identifier alone is insufficient. Ad hoc signatures normally bind
the designated requirement to one build. A changed requirement stops both
the normal upgrade and legacy remount procedure. Keep the existing broker
and Keychain item. Obtain a compatible build or stop for a separately reviewed
migration. If the service is already down, preserve the ledger and guard and
leave it stopped until recovery is approved. Do not delete the credential.

The installer repeats this comparison on the pinned staged executable before
creating a new upgrade marker. Resume existing interrupted operations with
their original verified installer and artifacts. Matching requirements do
not prove Keychain readability. Record a readable connection before stopping
a working service and repeat the check after startup and reboot. Keep the
previous build available and verify rollback on a disposable Mac.

1. Stop submissions, drain workers and reconcile all grants and uncertain
   reservations. Preserve the original ledger, guard, controller UID and
   vault marker together. Never initialize another budget. Follow
   [System recovery](#system-keychain-recovery) to disable and unload launchd
   and confirm all broker processes stopped. Keep exclusive administrator
   control of the installation until the checks finish.
2. Independently verify the incumbent signed broker, installed plist, native
   prompt and LaunchDaemon against retained SHA-256 values. The two plists
   must be identical and match a reviewed System definition. Prepare the new
   signed pair and `serve-system` plist as for a fresh System install.
3. Use the same verified installer stream above. Replace only the argument
   list **after** `"$approved_installer_sha"` with the following arguments,
   preserving this order. The final login must resolve to the original UID.

   ```sh
   --upgrade-system "$approved_binary_sha" "$approved_plist_sha" "$approved_helper_sha" \
     "$old_binary_sha" "$old_installed_plist_sha" "$old_helper_sha" "$old_daemon_sha" "$controller_login"
   ```

4. The installer runs the signed staged binary under the broker UID to
   verify the funding records without accessing Keychain. For a funded
   device-based installation, it binds the original pool, cap and directory
   pins to APFS identities, controller, broker, paths and vault. It records
   the proof in `upgrade.pending` and publishes a root-owned, read-only
   `broker-directories.json` beside the broker. Keep this file with the
   installation backup. New APFS pools use stable pins directly.

   **Upgrade before rebooting a funded legacy Mac.** If its device number
   has already changed, stop and reconcile the original records. Never
   substitute an inode, guess a device number or initialize a second pool.
   Missing or inconsistent pins and unsupported volumes block spending.

   With the upgrade marker in place the installer removes the old
   executable, installs the helper and both launch definitions, then puts
   the new broker in place and clears the marker. After interruption leave
   launchd disabled. Recheck the original plan and rerun that exact stream.
   An unexpected artifact, controller change or different plan requires
   reconciliation. Never remove the marker to force startup.
5. Verify the four installed files, absent marker, unchanged UID, ledger,
   guard and reservations before enabling and bootstrapping the service.
   Check readiness from the controller. A changed designated signing
   requirement can prevent the new broker from reading the old Keychain
   item. Re-enroll through the native prompt only after confirming the
   correct service and vault. Reconcile old grants before any new approval.
6. On a disposable Mac use a synthetic credential and run the
   [reboot comparison](#record-the-boot-trial) with only the controller
   signed in. Repeat for a fresh install. Check login mode separately
   with the broker account signed in. Keep receipts for each path.

### Controller upgrade rehearsal

On December 13, 2026, an offline Tart 2.43.0 clone running macOS 26.6.2
arm64 (25G83) used the funded [Alpha 2 guest](alpha-2.md) with its synthetic
System Keychain item. The controller went from the published Alpha 2.1 CLI
to a local build of [8e0ef83](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/8e0ef836045ef19fb662b12dca7d51ee3b491c13)
and back. The compatibility check accepted the retained broker and refused a
different ad hoc build with the same identifier before service interruption.

| Artifact | SHA-256 |
| --- | --- |
| Alpha 2.1 CLI | `695427c7e476d7712a0cbc07ec2eb8e6fc6e535718c96062cde2c09e6b19d0f4` |
| Preview CLI | `baf29437534b3e8420b3d6c3004feeb0455597494b53687d7185249b132994d2` |
| Retained broker | `b5b488452c0be136816fed1f698698407fa254f1b0c948ae1afe075424fee7b6` |
| Refused broker | `d20647c9d6fb16f3ed61bfd5562af6bcb5774f9ad219ab2c6b82382222e729c8` |

The baseline, preview, cold boot and rollback all reported
`keychain-readable` without re-entry. The paired boot verifier confirmed
distinct boot sessions, one broker launch and no broker desktop login.
Settings, reservations, approvals and the guard checkpoint matched after
rollback. No provider call was made. This qualifies the retained-broker
CLI path for those artifacts only. Replacing a signing identity and the
signed Alpha 3 candidate still need separate evidence.

## Reconcile a confirmed legacy remount

Use this exceptional path only for a funded System installation on the
original Mac when the normal upgrade refuses a changed device number.
Complete steps 1 and 2 above. Preserve both directories and verify continuity
of the original volume, pool, controller, spend and independent checkpoint.
Require independent records from before the reboot identifying the original
device. Stop if a restore, clone, relocation, outstanding effect or volume
identity is uncertain. Never search for a working number.

Use the verified installer stream from step 3 twice. Replace only the
`--upgrade-system` flag, keeping the same seven file hashes and login.

1. Use `--plan-remount "$previous_device"`. The stopped-service inspector
   checks the three legacy directory pins, current APFS identities, policy,
   approvals and ledger. It returns a digest without publishing a mapping.
2. Review the records and retain that digest. Use
   `--apply-remount "$previous_device" "$approved_plan_sha256"`. A different
   checkpoint or mapping refuses the operation. An interrupted application
   requires the identical apply command with its original inputs.

Complete step 5 above. Neither command initializes funding or renews a grant.
Keep the protected mapping with the installation. A normal start never tries
to reconstruct it. [Recovery decision](adr/0029-legacy-broker-remount.md)

## Store the key from the console

Sign in to the Mac as the controller login and start the console with a settings directory:

```sh
settings_dir="$HOME/Library/Application Support/NW Agentic Software Factory/settings"
mkdir -p -m 700 "$settings_dir"
"$PWD/factory-preview" gui --settings "$settings_dir"
```

Open the printed address, enter the access code and go to **Settings**. **Connect OpenAI** appears next to **Add connection** only when all of these hold:

- The console runs on Apple Silicon.
- The console was started with `--settings`.
- The console runs as the controller login recorded at installation.
- The installation selected System Keychain.

If the button is missing, check those four conditions first.

1. Select **Connect OpenAI**. The console verifies the installed prompt's location, ownership, access controls and code signature, then opens it with no input from the browser. The page says **Finish in the macOS prompt.**
2. In the **Connect OpenAI** window, select **Paste API key** or type the key, then select **Save in Keychain**.
3. Approve the macOS administrator request. The prompt sends the key over an authenticated local socket to the broker, which writes it to System Keychain under its own access policy.
4. Back in Settings, read the result:

   | Message | Meaning |
   | --- | --- |
   | Keychain credential readable. Save settings to add the connection. | The broker can read the saved item. Settings has drafted an enabled `openai` connection with route `openai-codex-funded-broker` and reference `macos-broker:openai`. Select **Save settings** to keep it. |
   | Keychain credential readable. | The same, for a settings file that already has an OpenAI connection. |
   | Saved in Keychain. Broker access is unconfirmed. | The prompt finished, but the broker did not report the item readable. Check the broker service and readiness, then retry. |
   | Connection canceled. | You closed the prompt. Nothing was saved. |
   | OpenAI key was not saved. | The prompt failed. It shows its own reason. |
   | The macOS prompt is still open. | Settings stopped following after four minutes. Finish or close the prompt, then use **Check saved connection**. |
   | The macOS prompt is already open. | Only one prompt can be open at a time. |
   | Could not open the macOS prompt. | The installed prompt failed verification or could not start. |

   The prompt itself can report the following:
   - **Save unconfirmed. Retry the same key to verify it.** The Keychain write ran in a child process with an eight-second deadline and may already have been committed. Retry **the same key** so the broker can reconcile it as an exact match.
   - **A different OpenAI key is already saved.** Use [**Replace OpenAI key**](#replace-or-remove-the-key) instead.
   - **The saved key has an incompatible Keychain access policy.** This is a confirmed rejection. Use **Replace OpenAI key**, which removes the old item first. An ACL inspection that fails is instead reported as unconfirmed and calls for an exact-match retry.

   A readable but malformed existing key is a confirmed conflict. Repeating the same enrollment cannot replace it, so use **Replace OpenAI key**.

Readiness alone can refer to an older key. After a rotation, confirm that the prompt saved the new key, not only that an item is readable.

Settings checks enabled, saved OpenAI connections when the page opens. **Check saved connection** repeats the check. These checks report only whether the broker can read its Keychain item. They make no provider request and hold no spending reservation. [Provider settings](operator-console.md#manage-provider-settings)

Without the console, start the same prompt from the controller login's desktop and check readiness from that account:

```sh
"/Library/Application Support/NW Agentic Software Factory/Broker/factory-openai-connect"
"$PWD/factory-preview" credential-status
```

`credential-status` prints `keychain-readable`, `keychain-unavailable`, `probe-busy` (retry) or `broker-unreachable`. It exposes no key material. Check it before funding and after rotation. The broker reports only credential readiness, on its separate readiness endpoint.

### Replace or remove the key

Both buttons sit next to **Connect OpenAI** and open the same installed prompt in a different mode. The console passes the mode as a fixed argument chosen by the button; the page sends nothing else. Each change needs macOS administrator approval.

- **Replace OpenAI key** asks for the new key. The broker removes its saved item, then saves the new key with the same access policy. Settings reports **Keychain credential readable** once the broker reads the new key. If the replacement fails after the removal, the vault holds no key: the prompt says the old key may already be removed, and you can replace again.
- **Remove OpenAI key** asks you to confirm, then removes the broker's item. Settings reports the removal only once the broker reports no readable key. If no key was saved, removal still succeeds. Saved Settings connections stay; they report the key unavailable until you connect one.

Neither button changes the spending ledger or approved grants. Grants remain bound to the key they were approved with, so launches approved before a replacement cannot use the new key. Approve fresh launches for it. A dispatch already committed with the old key can still complete. After replacing a key, revoke the old key at OpenAI. The broker never contacts OpenAI to do that for you.

Removing the item directly in Keychain Access, as in [System Keychain recovery](#system-keychain-recovery), still works.

## Fund the broker

Independently approve a lifetime cap in integer micro-USD. Use the amount still available after existing commitments. Then initialize the System-mode ledger as the dedicated broker account and restart the already bootstrapped service:

```sh
broker='/Library/Application Support/NW Agentic Software Factory/Broker/factory-credential-broker'
sudo -u nwfactorybroker "$broker" init "$approved_remaining_micro_usd"
sudo launchctl kickstart -k system/org.nwagentic.software-factory.credential-broker
"$PWD/factory-preview" credential-status
```

Initialization is exclusive. It fails on an occupied or interrupted state directory. Gateway requests and spending controls stay closed until the ledger is initialized and the service restarts. When migrating an active budget, do these steps before initializing:

1. Drain and disable the previous writer.
2. Reconcile retained and uncertain reservations.
3. Assign only the independently verified remainder.

Keep existing broker state and spending records for a separately reviewed migration. Do not run the login-Keychain `enroll` command or install the LaunchAgent in System mode.

### Record the boot trial

The trial shows three things:
- launchd starts the System-mode broker at boot, under its dedicated account.
- It does so with no one signed in to that account.
- The broker can then read the saved Keychain item.

It makes no provider request and needs no funding.

On a disposable Mac arm64, install the exact reviewed broker, enrollment prompt and boot service definition as above. Use [**Connect OpenAI**](#store-the-key-from-the-console) to enroll a synthetic key. Save the drafted connection, then confirm that **Check saved connection** reports the Keychain item readable. Leave the dedicated broker account signed out.

From the controller login, record a baseline in a persistent, private directory. Supply independently reviewed SHA-256 pins for the controller CLI, the broker, the enrollment prompt and the service definition. Also supply the absolute path of the persistent Settings directory:

```bash
umask 077
verify_boot=(python3 -I scripts/check-broker-boot.py
  --factory "$factory" --settings "$settings_dir" --connection openai
  --factory-sha256 "$approved_factory_sha" --broker-sha256 "$approved_binary_sha"
  --helper-sha256 "$approved_helper_sha" --daemon-sha256 "$approved_plist_sha")
```

For the combined Alpha 3 trial ([#38](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/38)
and [#39](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/39)),
include a previously approved delivery from each project. Use the same
[recovery inputs](postgres-recovery.md#inspect-a-completed-delivery-after-restart)
on both boots. Check that the pinned controller can restore each handoff
before upgrading. Keep the checkpoints with the original private records.
Start the recovered Temporal server before observation and leave the
pollers stopped. For a broker-only diagnostic, omit the following additions.

```bash
verify_boot+=(--review-handoff "$enrollment_a" "$receipt_a" "$manifest_a" "$checkpoint_a" "$candidate_root_a")
verify_boot+=(--review-handoff "$enrollment_b" "$receipt_b" "$manifest_b" "$checkpoint_b" "$candidate_root_b")
```

Capture the pre-reboot receipt with the signed candidate installed.

```bash
"${verify_boot[@]}" > "$trial_dir/before.json"
```

The check is read-only. It requires all of the following:
- protected, signed installed artifacts that match the pins
- the System Keychain marker and the enrolled controller
- a service definition that starts the broker at load under the dedicated account
- a running system broker whose process belongs to that account
- no GUI session for that account
- an authenticated `keychain-readable` result for the exact saved Settings revision

Reboot and sign in only as the controller login. Let launchd start the broker. Do not start, restart or kick it manually. Run the same command with the retained baseline:

```bash
"${verify_boot[@]}" --before "$trial_dir/before.json" > "$trial_dir/after.json"
```

The comparison additionally requires the following:
- a new boot session
- the same pinned artifacts, accounts, connection and Settings revision
- a broker on its first launch since boot

For the combined trial, confirm that `review_handoffs.count` matches the
selected distinct runs, `review_handoffs.projects` is two, and the same `review_handoffs.sha256` appears in both
receipts. Each invocation runs the pinned CLI's `restore-check` to verify
the exact workflow, final approval, findings, required clarification and
restored Git bundle. The receipt contains only the counts and a digest of
the verified set. Changing the set or dropping it on one side fails the
comparison. A broker-only pair cannot qualify review retention. Separately
compare spending limits, reservations and the guard checkpoint. This
check does not inspect the protected ledger or prove that every historical
record was selected.

Keep both receipts with the reviewed digests. Record that the trial used no manual start. A failure prints only its reason and exits with status 1. This procedure only records the trial. See the [funded System trials](alpha-2.md#funded-system-broker-reboot) for the tested build and limits.

## Install the broker with login Keychain

This earlier mode keeps the key in the broker account's login Keychain. The console cannot store a key for it.

1. Build only the broker as in [step 1](#install-the-broker-with-system-keychain).
2. Verify and install it as in step 2, with these changes:
   - Set `agent` to the [LaunchAgent](../deploy/local/org.nwagentic.software-factory.credential-broker.plist).
   - Stream only the installer, broker and LaunchAgent.
   - Pass `"$approved_installer_sha" "$approved_binary_sha" "$approved_plist_sha" "$controller_login"`.
3. Sign in to the **broker account** and unlock its login Keychain. Initialize the cap, enter the project-scoped key at the hidden prompt, and load the LaunchAgent:

   ```sh
   base='/Library/Application Support/NW Agentic Software Factory/Broker'
   broker="$base/factory-credential-broker"
   "$broker" init "$approved_remaining_micro_usd"
   "$broker" enroll
   mkdir -p "$HOME/Library/LaunchAgents"
   ln -s "$base/org.nwagentic.software-factory.credential-broker.plist" "$HOME/Library/LaunchAgents/"
   launchctl bootstrap "gui/$(id -u)" "$base/org.nwagentic.software-factory.credential-broker.plist"
   ```

   For a foreground session, use `"$broker" serve` in place of the LaunchAgent.

Signing out after a reboot, a locked Keychain and a new binary identity all need operator attention. Repeated runs under the enrolled identity use the stored key without prompting.

Do not replace a funded login-mode binary that uses device-based pins with
the APFS-only broker. No login-mode migration is qualified. Preserve the
original binary, guard and ledger until the installation is reconciled. Before replacing an earlier development installation:
1. Stop the old broker.
2. Have an administrator retire its shared sockets and writable runtime directory. Startup refuses legacy endpoints.
3. Retain and reconcile the original ledger and guard before bringing up the isolated installation.

Stop the agent and reconcile held reservations before separately reviewing any change to the installed binary or signing identity.

## How the broker serves the controller

In either mode, the broker checks its installed path, account and access controls. It listens on these sockets under `$base/run/<controller-uid>/`:
- `gateway.sock`
- `control.sock`
- `readiness.sock`

The broker-owned directory admits only the enrolled controller, through a macOS search ACL. The broker checks the kernel-reported UID again before processing any request. Credential reads disable Keychain interaction and validate the item's application-specific ACL.

## Connect the worker journal

Use a dedicated worker journal for each enrolled worker configuration. The controller owns the journal, observes the isolated worker, and reports whether it is running. Before funding, decide whether you trust that controller account to report worker state accurately. Each funded grant must name its controller UID and explicitly select `"worker_liveness_authority": "controller-journal"`. An omitted or unsupported choice is refused.

The broker takes the worker step's existing lock, checks the controller's recent observation for the exact launch, and records the spending reservation. The broker independently enforces the approved request, bearer, spending limit and revocation. If the trusted controller is compromised and obtains the one-use bearer, it can falsely report a running worker and consume that exact funded request. Deployments that require independent proof of guest execution need a separate source of attestation. Only approve controllers whose observation you can rely on.

The worker asks for its dispatch as soon as it has verified its mounted files, which can be before the controller's first observation confirms them. For broker launches, the controller therefore keeps the step lock and observes again for up to two seconds after the start. The broker allows four seconds to obtain the lock and reserve funds, so it can wait and then read the confirmed state. If the state is still unconfirmed, the receipt records `unknown` and the broker refuses the dispatch without reserving funds. Builds at or before `65e52a3` released the lock after the first observation and could refuse an approved launch with HTTP 403.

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

The broker accepts up to 1 MiB of provider event data per successful HTTP
response. Each token can carry its own event metadata. The broker validates
the entire response before returning up to 64 KiB of reconstructed events
to the worker. The generated file remains limited to 8,192 bytes. A
`response_size` failure means the provider stream exceeded the input limit.
Reconcile the reservation before authorizing a new request.

For a completed file, the broker converts CRLF line endings to LF and
adds a missing final LF before sending the same file in both output events.
It preserves indentation, trailing spaces and extra blank lines. The worker
still checks the resulting file. The broker reports the first applicable
failure without logging generated text.

| Reason | What stopped delivery |
| --- | --- |
| `output_size` | The original file or the file with its final LF exceeds 8,192 bytes. |
| `output_fence` | The file contains a triple-backtick fence. |
| `output_control` | A bare carriage return or another unsupported control character remains. |
| `output_empty` | The file is empty or contains only whitespace. |

Older brokers report these cases and missing final LF as `output_text`.
That historical label alone cannot identify the cause.

Start the prepared workers through their usual isolated launch path. Each authorized bearer can send one matching projection. The broker holds the entire worst-case amount durably before accessing the key. It sends the reconstructed, reviewed body in one TLS request to the pinned IP, with hostname verification for `api.openai.com`. It returns validated response fields to the worker. A replay, conflicting project/launch credential, unsupported task, exhausted budget or expired grant cannot authorize another paid dispatch. A key mismatch or locked Keychain stops before network dispatch. A provider-side revocation may first be observed as an upstream rejection. The reservation stays held on every uncertain outcome. After the worker stops, release the corresponding guest credential with `"${relay[@]}" retire "${request_args[@]}"`.

After reading the verified controller's complete request, the broker sends empty interim HTTP responses while it checks authorization and waits for the provider. The worker receives the final output after validation. The request has a three-minute limit starting before authorization. An earlier grant expiry ends the exchange. A timeout retains any committed reservation.

### Find out why a dispatch failed

The worker sees only a general HTTP error. For each dispatch that fails after its funds are reserved, the broker writes one record to the macOS system log. Read it from an administrator account:

```sh
/usr/bin/log show --last 1h --style compact --predicate \
  'subsystem == "org.nwagentic.software-factory.credential-broker" AND category == "provider"'
```

A record holds the dispatch ID, a fixed reason, the HTTP status, and any known error code, type, parameter, event or model snapshot that OpenAI returned. The broker sends the same dispatch ID to OpenAI as `X-Client-Request-Id`. For example, `reason=http_status status=429 code=insufficient_quota` means the OpenAI project has no available quota. `reason=model_mismatch` names a returned model that differs from the approved `observed_model`.

The broker never logs provider messages, generated text, request content or the key. Any other value that OpenAI returns in those fields is recorded only as `unrecognized`, including a model that is not the requested one or a dated snapshot of it. Records are diagnostic. They do not release a reservation or show what OpenAI billed. macOS decides how long to keep them, so copy a record you need as evidence.

A refusal before reservation returns HTTP 403 to the worker and writes no record. A cancelled or expired exchange might also leave no record.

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

To rotate while the service runs, use **Replace OpenAI key** in Settings, as in
[Replace or remove the key](#replace-or-remove-the-key), then revoke the old
key at the provider. During maintenance, revoke the old key at the provider.
In Keychain Access, select **System** and remove only the `openai-api-key`
generic password for service
`org.nwagentic.software-factory.credential-broker`. From the enrolled
controller's desktop, save the replacement with **Connect OpenAI** and macOS
administrator approval. Resume using the independently verified service
definition:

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

## First live broker result

On December 11, 2026, the signed macOS arm64 archive for protected revision
`bbb5363` completed one funded public coding task through this broker. The
broker was built from the same revision, installed in System Keychain mode,
and read a key saved through the console. Codex CLI 0.173.0 ran in a Lima
guest with tools and network access disabled. [Candidate verification](release-candidate-attestations.md)

| Observation | Result |
| --- | --- |
| Public task | Print the magnitude of one signed decimal integer in `signed_magnitude.py`. The model changed `print(value)` to `print(abs(value))`. |
| Dispatch | One approved request to `gpt-6-luna` through OpenAI Responses. The returned model ID was also `gpt-6-luna`. |
| Usage and spend | 92 input and 47 output tokens, including 27 reasoning tokens and no cached input. The list-price estimate is $0.00006. The $0.577923 worst-case hold remains reserved. Billed cost is unknown. |
| Candidate | `40ebe9a658cb5cc097a66ccb1ffb1df64097ec26ce382e4f7a1f45f5bdbb9752`, with the single parent `ff44d086754a30eb8a963289a9dca7a069cd8660154e840dbd56bc617fa8af07`. The isolated behavioral verifier passed. |
| Handoff | The owner reviewed the diff and accepted that exact candidate through the owner socket. A cold restore check reproduced the handoff. The 1,239-byte Git bundle has SHA-256 `5da718060997e44b6c3e56d48a5843f69c93035c7768b69c3edac2d49e2f64cd`. |

Three earlier funded attempts on the same day ended without a candidate:

| Factory revision | Outcome |
| --- | --- |
| `65e52a3` | The broker refused the launch with HTTP 403 before any provider request. The worker dispatched before the controller had confirmed it was running. [PR 120](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/120) fixed the ordering. |
| `f0e69ad` | The provider exchange failed and the worker received HTTP 502. That broker recorded no reason. [PR 121](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/121) added the failure record. |
| `bbb5363` | OpenAI returned HTTP 401 with `invalid_api_key`. The operator saved a working key, and the next run succeeded. |

The second and third attempts each had an approved $0.577923 plan and reached
the provider exchange, so the cap should still hold both amounts. The ledger
was not read back.

One synthetic delivery from the same archive also failed before three passes.
The worker exited during its Codex profile check, about one second after it
started and before any gateway request. The check discards the underlying
error, so the cause is unknown.

This result covers one file, one request and one model with tools disabled. It
does not cover tool traffic, other models or concurrent funded launches.

On December 11, 2026, the project owner, Joel Nelson, accepted this run as the
qualified live route for the F11 alpha. The acceptance covers small,
single-file public tasks with tools disabled, using `gpt-6-luna` through OpenAI
Responses with one request per task, on a macOS arm64 host with a Lima Linux
guest. It rests on one successful task. The fresh reboot trial, other models
and other providers keep their own qualifications.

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
