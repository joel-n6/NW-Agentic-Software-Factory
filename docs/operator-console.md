# Factory operator console

The optional browser console shows the factory's run state across local repository enrollments. The overview surfaces active runs, candidates awaiting review, completed handoffs and unresolved work. Choose a repository in Overview, Runs, or Review queue to carry that scope across all three views. Runs can also filter by status or search by task and run ID. The review queue shows candidates waiting for a decision. Open a run to see the controller's permitted next actions and copy exact candidate revisions and evidence digests when available.

## Try the console

From a source checkout, build the current CLI and run the synthetic demo:

```sh
mkdir -p bin
go build -o ./bin/factory ./cmd/factory
./bin/factory gui --demo
```

Open the loopback URL printed in the terminal and paste the separate access code into the console. Keep the process running while you use the console. The demo works without Temporal, provider credentials or repositories.

## Inspect your factory

Start the repository pollers with their enrolled owner sockets as described in the [operator runbook](operator.md). Pass one or more of those socket paths when starting the console:

```sh
./bin/factory gui --socket "$first_operator_socket" --socket "$second_operator_socket"
```

Each connection is shown under its actual project and repository. The console reads up to 32 submissions per socket at first and sorts the loaded records by submission time. In **Runs**, use **Load more** for a repository to read its next batch in submission-ID order. Search, filters, and the review queue use the loaded records. The browser checks the enrollment on each batch and keeps up to 256 records per repository. Use [the paginated CLI](operator.md#list-enrolled-work) beyond that limit.

Refresh on demand or enable visible-tab auto-refresh in **Settings**. Auto-refresh pauses after you load additional history. A successful manual refresh returns to the first batch and resumes auto-refresh if enabled. Review and cancellation actions still use the [owner commands](operator.md), with the original manifest and exact child run ID. Store the OpenAI key with **Connect OpenAI** in Settings once the [macOS credential broker](credential-broker.md) is installed with System Keychain. The settings screen shows socket readback and refresh preferences. It can also edit and read named connections through the same store as the CLI.

The console binds to an ephemeral IPv4 loopback port. The terminal prints a separate random access code. The console clears the code field after submission and keeps the authenticated bearer in page memory for authorization headers. Enter the code again after reloading the page. Keep the terminal output private. Stop the process with Ctrl+C to end access. The private work API serves the existing read-only operator view. When launched with an owner settings directory, the same-origin Settings API can save provider metadata against the current revision.

## Inspect a startup hold

In a prepared [startup notice test installation](operator.md#startup-notice-delivery-under-development),
start the console as the enrolled operator with `factory gui --startup-notices`.
You can add existing `--socket` and `--settings` arguments. Demo mode cannot
connect to this service. The notice channel is independent of the run list.

**Unattended startup** shows the affected repository, settings revision prefix,
time and reason. Choose **Acknowledge notice** to record delivery. The console
sends the full revision and notice ID. No run has been admitted by this hold
and no execution permission changes. A stale or unavailable read leaves the
last notice visible and disables acknowledgment until a successful refresh.
When the service cannot match the saved settings, the historical notice stays
read-only. The service retains the original hold across restarts.

## Track pending decisions

**Review queue** shows one card per pending run in the loaded history. The first batch contains up to 32 runs per connection in submission ID order. Use **Load more** in Review queue or Runs to check the next batch. Both views share the loaded records. Refreshing or reconnecting returns to the first batch. A decision outside that batch can still be pending. At the 256-run browser limit, inspect additional runs with the CLI. Look at the enrollment identifier to distinguish separate enrollments of the same repository. Duplicate connections to one enrollment share a card. Conflicting records block inspection from that card until the connections agree. When two reads report the same spending for the same builder launch, a later observation time alone does not create a conflict. The detail view keeps the original observation time. A changed reservation, ceiling or remaining balance withdraws action guidance until you reopen the current record.

Each delivery card shows the build number and the reservation for that launch. A missing or mismatched broker observation leaves the reservation unknown. A reservation is not a confirmed charge. A second build gets its own alert even when both launch plans share the same request and neither has a candidate yet. Updated spending observations do not repeat an alert.

The console rebuilds the queue from operator records on reconnect. A screen reader announces newly observed decisions while connected. Repeated refreshes and repository filters do not repeat the alert. The initial list loads silently. At each refresh the queue labels expired or unconfirmed deadlines and keeps those records available for inspection without announcing a new decision. If history is incomplete, load additional runs to check older decisions. The console keeps alert identities only in memory for the current session. It sends no external notifications and cannot authorize work by displaying a card.

If **Load more** fails, the console keeps the records already on screen and withdraws decision guidance for that connection. Select **Refresh** to check the enrollment again, then reopen the decision. Other connections remain available.

A queued or running task stays out of the review queue. Its open detail view withdraws the Cancel suggestion if the cancellation deadline passes or the latest read no longer confirms the same run and permissions. An open decision loses its action list when its deadline expires or a refresh can no longer confirm the same enrollment, run and evidence. You can still inspect the earlier record. Refresh and reopen the current run to see its actions. The console never extends a deadline or resumes work automatically.

## Read candidate evidence

Open **Review queue**, choose a candidate, and select **Load report**. The report uses the same ranked checks as the [CLI reviewer report](operator.md#read-the-reviewer-report). Each result explains what the factory could confirm. External CI and individual test results are shown as unavailable when the local record lacks that detail. Load the report again to refresh the evidence.

Expand **Evidence digest** beside a check to compare its SHA-256 reference with the CLI report. For example, the owner decision and the verifier result have separate references. A reference identifies the record and does not change the result. Checks without a recorded digest have no disclosure control.

The report lists confirmed owner actions for this attempt below the ranked
checks. Expand the corresponding clarification or owner decision to inspect
its digest. A clarification leaves the handoff decision open. The CLI marks
the same checks with `owner_action` after it verifies the retained evidence.
A missing receipt leaves the action unconfirmed. These records cannot count
password prompts, manual retries or work outside the console. The total
number of human interventions remains unknown.

If the candidate, review evidence or retained handoff changes, refresh the run list and reopen the candidate. For **Open original run**, the redacted export supplies the retained artifact and bundle digests. The console matches both, then uses the report’s review digest to request the diff. It checks the attempt, decision and bundle again before displaying source.

Select **View verified diff** to request the source for the exact candidate and review digest. The factory checks that access is still open or that the handoff evidence is still retained. The browser displays the diff as private text. Use the owner CLI for decisions and handoff.

Earlier daemons can still verify the Git source for an open review. The console holds the report and marks the current owner decision and retained verifier evidence as unconfirmed until a daemon can check those records.

The sample report and diff are available in demo mode. For live work, pass the original candidate manifest when starting the console. Repeat `--evidence-manifest` for up to 32 tasks across the supplied sockets. `--review-manifest` is an alias.

```sh
./bin/factory gui --socket "$operator_socket" --evidence-manifest "$manifest"
```

The console reads these manifests at startup and matches the request digest to the selected child run through its enrolled socket. The browser receives the reviewer report and only requests source on demand. It never receives the manifest or its path.

For a successful run with a supplied manifest, open the run and select **Download redacted evidence**. The owner socket verifies retained evidence before returning the same JSON record as [`factory operator export`](operator.md#export-redacted-evidence). The download contains scope and run identifiers, the base revision and the evidence digest. Delivery records include the candidate revision and recorded verification and bundle digests. Check that the identifiers are appropriate before sharing. In demo mode, open **Verify checkpoint recovery** to download a sample.

For a corrective run after draft feedback, select **Open original run** to
inspect the earlier handoff. The owner socket verifies that handoff using the
same manifest and its original child run ID. You can then load its reviewer
report and download its redacted evidence. **Back to corrective run** returns
to the current candidate. If original evidence is unavailable, the console
keeps the corrective run open and reports the failed readback.

## Preview an admitted delivery

Open a run in **Runs** and select **Load preview**. The view shows the enrolled
harness, model and route, available one-call quote, local checks, permitted
writes and next owner decision. The browser labels preview-only estimates
and reviewed quotes separately. The displayed quote window ends at the
earliest recorded quote, spending terms, or launch deadline.
The preview records when it was checked and leaves spend balance, spending
authorization, and dispatch readiness unconfirmed. Make launch and
spending decisions through the owner CLI.

Pass a private JSON file with `--delivery-preview` to enable this view for an
exact manifest. Use absolute local paths and the same inputs as
[`factory delivery pre-run`](delivery-fixture.md). Repeat the flag for up to
32 tasks across the selected sockets.

```json
{
  "schema_version": 1,
  "manifest": "/private/lab/manifest.json",
  "evidence": {
    "enrollment": "/private/lab/enrollment.json",
    "delivery_config": "/private/lab/delivery.json"
  }
}
```

The `evidence` object can also supply `prepared_attempt`, or the reviewed
pair `spend_enrollment` and `spend_enrollment_sha256`. The console checks
those records through the same pre-run path as the CLI and displays the
quote when supported. Its browser response contains the bounded preview,
including the manifest and run identities. It omits the private input paths.
In demo mode, use **Document operator setup** to try the sample.

## Manage provider settings

Choose a private directory on persistent storage and reuse the same absolute path each time you launch the console. On macOS, an installation can keep it under Application Support:

```sh
settings_dir="$HOME/Library/Application Support/NW Agentic Software Factory/settings"
mkdir -p -m 700 "$settings_dir"
./bin/factory settings show --settings "$settings_dir"
./bin/factory gui --settings "$settings_dir"
```

This opens Settings without starting a repository poller. Add the enrolled `--socket` flags to see and review work from those repositories. Use the same settings directory after signing out or rebooting to reopen saved connections. Enter the new console access code printed at startup. A saved OpenAI connection reuses its System Keychain entry when the broker can read it. Keep the settings directory with your installation backups. The settings file holds a broker reference.

To store an OpenAI API key, select **Connect OpenAI**. The console opens the installed macOS prompt. Paste the key there and approve the administrator request, and the broker saves it in System Keychain. When the broker reports the item readable, Settings drafts an enabled OpenAI connection. Select **Save settings** to keep that connection. **Replace OpenAI key** saves a new key in place of the saved one, and **Remove OpenAI key** removes it. Both use the same prompt and administrator approval, and neither changes the spending ledger or approved grants. The key never passes through the browser, the console server or the settings file. The button appears only on Apple Silicon. The console must run with `--settings`, under the controller login of a broker installed with System Keychain. [Store the key from the console](credential-broker.md#store-the-key-from-the-console)

In the console, use **Add connection** to name a route, or edit a saved connection. Repository selectors show their owner-configured allowlists. Review the selections and use **Save settings** to record the revision. Define repository allowlists through the CLI.

Use `factory settings validate --input settings.json` to check a prospective document and `factory settings save --settings "$settings_dir" --input settings.json --revision "$expected_revision"` to save it. Use the revision from `show` and omit `--revision` for the first save. The input is the `config` object emitted by `show`. A stale revision is rejected. The `factory providers` and `gui --provider-settings` spellings also work.

Each connection accepts a factory-defined route and only its recognized credential reference. Provision keys with **Connect OpenAI** or the broker's login-Keychain enrollment, never in a connection field. For a reviewed public-file delivery configuration, opt in with `provider_settings_root` set to the private settings directory. Preparation requires an enabled connection for the exact repository and binds the settings revision in the launch request. Changing the selection or disabling the connection blocks new worker reservations for older plans. Changes scoped to another repository leave that repository’s plan valid.

The OpenAI connection matches only the pinned, broker-backed Codex/Luna profile and the initial funded public-file attempt. The broker grant and managed launch grant still require separate approvals for the exact request. Disabling a connection blocks fresh worker reservations. To close spending and request cleanup for an existing worker reservation, use [broker revocation and cancellation](credential-broker.md#cancel-a-funded-launch). A dispatch already committed by the broker can still complete. The synthetic Settings-to-broker exercise and disposable Keychain test passed separately. Qualification in one installed run that includes the macOS broker account, its actual socket, and the isolated guest remains open under [F31](implementation-plan.md#provider-connections-in-settings).

Settings checks enabled, saved OpenAI connections when you open the page. Use **Check saved connection** or `factory settings check --settings "$settings_dir" --connection "$connection_id" --revision "$saved_revision"` to repeat the check. The result records the exact revision and timestamp and reports whether the local broker can read its Keychain item. The check runs through the authenticated controller socket without making a provider request or holding a spending reservation.

### Funding & budget

In **Settings → Funding & budget**, start with the suggested USD limits. They are editable and confer no spending authority.

| Setting | Initial suggestion |
| --- | --- |
| Installation monthly ceiling | $100 |
| Daily ceiling | $15 |
| Per task | $3 |
| Repair attempts | 1 |
| Warning threshold | 75% |
| Automatic increases | Off, fixed |
| Hard stop | On, fixed |

1. Set the installation ceiling. Choose a provider or an enrolled project / repository / source and select **Add limit**. A new row copies the current installation values. The strictest applicable limit wins. A zero dollar ceiling pauses paid work at that scope. Removing a row restores the broader limits.
2. **Save settings** stores a draft. If a saved budget differs from the broker or cannot be verified, new Settings-managed paid launches wait. Existing grants and direct requests are still governed by the last applied policy. Other settings can be saved without adopting the initial suggestions.
3. With a compatible, funded broker running, select **Save & apply limits**. This replaces the secondary policy for that installation. Confirm **Applied**. Reload after a conflict or uncertain response before deciding whether to retry. Use one private Settings store for the installation. The [broker lifetime cap](credential-broker.md#fund-the-broker) and separate grant approvals always apply. Changing a limit cannot replenish the pool.
4. Reload to refresh usage. The meters compare worst-case reservations against UTC calendar days and months. They show warnings at the configured percentage. Reservations remain counted even when a provider result is uncertain. The display is a snapshot, independent of a provider invoice.

The OpenAI API broker currently meters all its connections together. Anthropic, Google, xAI and Cursor limits can be saved for planning. Subscription activity and unconnected routes are outside these meters. Task accounting groups launches by repository scope and workflow run. Settings-managed repairs also obey the workflow attempt limit. The funded route still permits only its first build. Reducing a limit never cancels an already dispatched request.

A saved budget requires a compatible console and an applied budget requires a compatible broker. Older versions may reject the additional fields. Preserve Settings and both spending records during upgrades. Never erase a checkpoint to regain access.

### Sign in to provider subscriptions

**Settings → Subscription sign-in** lists Claude, ChatGPT and Gemini with the harness each vendor supports for its subscription. The section appears when the console starts with a settings directory.

| Subscription | Harness | What the button does | Token store |
| --- | --- | --- | --- |
| Claude | Claude Code | Runs `claude auth login --claudeai` on macOS only | Claude Code's credential store (macOS Keychain) |
| ChatGPT | Codex | Runs `codex login` with `cli_auth_credentials_store="keyring"` | Codex keyring store (macOS Keychain, or the system keyring on Linux) |
| Gemini | Antigravity | Opens the Antigravity application | Antigravity |

Choose **Sign in** and finish in the browser window or application the harness opens. The console then repeats the harness's own status command and reports one of: signed in with a subscription, signed out, signed in with a different credential such as an API key, unreadable, or not installed. Antigravity offers no sign-in or status command, so the console only opens it and cannot confirm its state. If no browser opens for Claude or ChatGPT, let the console attempt finish and run the harness sign-in command from the table in your terminal. Return to Settings, or to the console's browser tab while Settings is shown, and the subscription status is read again without discarding unsaved edits. The server reads the harness status again immediately before it starts a sign-in. Unless that readback shows the harness signed out, including when it cannot be read, the sign-in asks for a second selection within two minutes first, carrying a single-use confirmation for that provider and the state it warned about, because a vendor harness can discard its current sign-in before the new one completes. In a live trial on the development host, an unfinished Claude Code sign-in left the harness signed out. When a harness exits with an error and cannot report its status, for example because its own configuration does not load, the console says so and names the status command to run in a terminal. It does not relay harness output. Codex reads one credential store at a time. The console signs in to and reads its keyring store, so a ChatGPT sign-in made in Codex's default file store is reported as signed in from the harness's own store, and a console sign-in is used only by Codex runs configured with `cli_auth_credentials_store="keyring"`. A live trial confirmed the keyring sign-in in a separate Codex profile left no `auth.json`. Signing in from the console over an existing file-store sign-in is untested and needs the same second selection. If both stores read signed out but the Codex profile still holds `auth.json`, for example because Codex itself is configured for the keyring, the console reports a credential file it does not read and asks for the same second selection, because a keyring sign-in deletes that file. If the keyring store reads signed in, or holds a different credential such as an API key, while the profile also holds `auth.json`, the warning names both the keyring credential and the file, and the second selection is accepted only if the file is still present or absent as it was when you were warned. It checks only that the file exists, never its contents.

The browser sends no credential, account name or parameter, and the console returns none. Each request needs the session bearer and the exact console origin. The harness runs as the operator with fixed arguments and only the listed environment variables, never the console's full environment, so exported provider keys or tokens are withheld. On Linux, sign-in and status both receive the session-bus variables the harness needs to reach the session keyring, and only sign-in receives the display variables used to open a browser. The factory does not read, copy or store the resulting tokens, and the settings file gains no entry. On macOS and Linux, one CLI sign-in per vendor profile can be open at a time, across every `factory gui` process run by your account: the console takes an exclusive lock on the profile directory (`CLAUDE_CONFIG_DIR` or `~/.claude`, `CODEX_HOME` or `~/.codex`, created owner-only if missing) before it reads the status, and holds it until the sign-in ends. A second request, from this console or another, is refused before the status is read. The console accepts only the exact status lines Codex prints, each with its own exit status, so an error message that contains a status phrase reads as unreadable. Status output longer than 64 KiB is cut off and also reads as unreadable. The console stops the vendor CLI process group after five minutes or when the console shuts down, including when its terminal closes. A sign-in stays open while any process the vendor launcher started is still running, including after the launcher itself exits. Concurrent status requests share one harness readback, except that a request made after a sign-in ends waits for a readback started after it, so the row does not show the credential that sign-in replaced. Each harness runs in a process group led by a separate guardian process, so the group ID cannot be reused while the console may still signal it. The server reads the status again on the second selection and warns again if the state changed; a selection abandoned while that readback runs starts nothing. Each provider shows its own warning beside its button. The warning stays when another provider finishes and the list is redrawn, and is withdrawn when its confirmation expires. Only a button that displays the warning sends its confirmation; a button drawn before the warning arrived asks the server again. If a sign-in request fails before its reply arrives, Settings reads the status again, along with any file check the server left. If the console cannot confirm that a harness stopped, during a sign-in or a status readback, it keeps that provider unavailable until the console restarts. Shutdown waits for status readbacks, including the one a sign-in runs before it starts. The sign-in starts from the status the server read and you confirmed; it does not read the status again first. Neither vendor's status tells a new sign-in from an earlier one, so the console confirms a sign-in only when the harness was signed out before it: a new sign-in stays open, up to the five-minute limit, until the harness reports a subscription. Another credential the harness reports meanwhile is the earlier state and does not end it. The console does not stop the harness early when its launcher exits, because a child process may still be signing in, so a sign-in you abandon shows as pending until it times out. A launcher that exits with an error is supervised the same way until its processes exit, since the error does not show a child stopped signing in. A sign-in waits for status readbacks already in flight before it launches, checks again that no earlier harness is unconfirmed stopped, and starts nothing if your request ended meanwhile. A new sign-in whose launcher exits with an error is still confirmed if, once all its processes have exited, the harness reports a subscription. If a harness cannot be confirmed stopped, during a sign-in, the status check before one, or a status refresh still running when a sign-in ends, the console keeps that profile locked until it exits, so another console cannot start a sign-in beside it. A sign-in that replaces an existing or unreadable credential is never reported as confirmed: it ends as not confirmed once every process in its group has exited, not merely once the launcher's tracking descriptor closes, or expires at the time limit; check the harness yourself afterwards. Until then the provider stays reserved and shutdown can still stop the group. After the vendor harness confirms a sign-in, the console stops supervising it and leaves any browser the harness opened running. A confirmed Claude sign-in is reported only once every process in its group has exited and the harness, read again afterwards, still reports a subscription, so **I checked** cannot be selected while Claude Code could still write its credential file; a process still running at the time limit is stopped, and that sign-in ends as not confirmed. A sign-in that times out stops everything in its process group; on Linux that can include a browser the desktop opener started in the group. Sign-ins for different providers can run at the same time, and Settings follows each one, including after Settings is saved or reloaded. Each provider's progress and outcome appear on its own row, so one provider finishing does not hide another's outcome. A page that did not start the latest sign-in, for example after a browser reload, reads that attempt from the console with the session bearer: it follows one still open to its outcome, and shows the outcome of one that ended as the last sign-in from this console. That record replaces an older outcome or a message written when the console could not be reached, and a refused start, which names the console's attempt at the time, stays shown until a later attempt. When that attempt caused the refusal because it was still open, for example in another tab, and the page had not seen it end, its progress is shown after the refusal, and once it ends the refusal is reported as an earlier one, followed by the attempt's outcome. A refusal with another cause, such as another console holding the vendor profile, is shown alone. A failed status refresh leaves the rows and their messages in place. A failed status read newer than the status drawn is reported at once, even while a later read is still running, and only a newer read that succeeds clears it. A Settings view rebuilt by a save or reload draws the last status read, with a note saying so, while its first status read runs and after that read fails, so the sign-in messages and the Claude file reminder stay visible; the reminder cannot be acknowledged until the console again reports that its sign-in ended. The outcome stays on the row even if the harness has since been removed. A relative `CODEX_HOME` or `CLAUDE_CONFIG_DIR` is resolved against the directory `factory gui` was started from. Outside macOS, Claude Code can keep its OAuth tokens in a plaintext file, so the console reads its status but does not start its sign-in. Sign in with Claude Code directly there. On macOS, Claude Code can still fall back to a plaintext `.credentials.json` if a Keychain write fails, and the console cannot prevent that. This is an accepted exception recorded in [ADR-0022](adr/0022-local-operator-console.md). After a console Claude sign-in, check that `~/.claude/.credentials.json` (or the file under `CLAUDE_CONFIG_DIR`) does not exist. The Claude row says this before you sign in. Once the console has started a Claude sign-in, it keeps a check for the file in its own state, so the reminder on the row survives a page reload or a lost reply, whatever the outcome, until you select **I checked**, even if Claude Code has since been removed. The row reads that check again when a Claude sign-in starts, is followed or ends, so the reminder and **I checked** do not wait on a status refresh that is slow or failing. A recheck asked for while a read runs is made once that read ends, and **I checked** acknowledges only the sign-in it was selected for, even if the row shows a newer one by the time the console replies. **I checked** stays disabled while its acknowledgement is in flight, even if a status refresh redraws the row. Each file-check read and acknowledgement gives up after 10 seconds and the row reads the check again, so a stalled request cannot hide the reminder or leave **I checked** disabled. A sign-in found already ended, for example one another tab ran, has its file check read at once. `tests/console_file_check.mjs` replays these reply orders under Node. That becomes available only once the sign-in has ended; a sign-in whose harness could not be confirmed stopped, including one found by a status refresh still running when the sign-in ended, has not ended, so its reminder stays until the console restarts. Antigravity completes sign-in in its own macOS application.

A subscription sign-in is a local observation. It adds no route, grants no dispatch authority, and is not yet usable for factory runs. Qualify each subscription route for its exact harness, model, transport and authentication mode before making it selectable, as [F31](implementation-plan.md#provider-connections-in-settings) requires. Synthetic harness fixtures cover status classification, fixed arguments, the withheld environment and the browser boundary. On the development host, the status readback was observed for all three accounts. A complete live sign-in through the console has not been exercised.

## Plan releases and reviews

Under **Settings → Releases & reviews → Release testing**, select **Enable Git SHA-256 compatibility trials** and save to opt in for this installation. The [release trial runner](alpha-2.md#delivery-repeatability-13) reads this preference with `--settings`. By default all four trials use Git SHA-1. Enabling it changes only the second pair of disposable repositories. Existing repositories and artifact checksums are unchanged.

Use the same version of the CLI and console. Before downgrading to Alpha 2.1, clear the checkbox and save with the newer console. This removes the optional field so the older settings reader can load the file.

In **Settings → Releases & reviews**, enable release preferences for a repository scope. Select the integration branch and merge strategy. Choose manual preview cuts or enter a first cutoff, time zone, and interval of one to four weeks. Enter the number of release opportunities for the pilot, or enter zero to disable it. Review the cutoff summary and save. The console and CLI record the same `repositories[].release` object in the installation owner's settings file.

In a two-repository console rehearsal, one repository saved its preview
cadence, pilot windows, independent reviewer, and policy editor. A later
unsigned policy edit was refused. The same edit succeeded with the saved
editor's signature. Both repositories showed their exact saved policies
after restarting the console.

For a saved schedule, the console shows the latest and next cutoff as of load or reload. The cutoff keeps its local weekday and time across daylight saving changes. If a clock change skips the chosen time, the cutoff moves to the first valid instant after the gap. If the time repeats, the later occurrence counts. The pilot counts scheduled opportunities from the first cutoff, including windows the operator chooses to skip.

```sh
factory release window --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id"
```

The command returns the same calculation with the repository scope and saved settings revision. Use it to see when to inspect the protected branch for the next preview.

### Require a signature for policy edits

In **Releases & reviews**, use **Assign a policy editor** under **Policy changes**. Enter the principal and standard Base64 encoding of their Ed25519 public key. The CLI uses the equivalent `release.policy_editor` object. Once set, the previous editor must sign any release policy change, including replacement or removal of their own key. The settings store permits one release policy per pinned GitHub repository.

In the console, edit the proposal in **Releases & reviews**, then select **Preview policy approvals**. The preview lists changed release fields by repository, identifies the previous policy editor and shows the exact bytes to sign as Base64. Editing a governed policy, including service controls on **Human involvement**, clears the preview and its signature inputs. The next preview restores a signature only for the same repository scope and byte-for-byte identical signing message. Decode the message, sign it outside the factory with the editor's Ed25519 key, and paste the Base64 signature for that scope. Review the draft again if it changes before saving. Other repositories and provider-only edits can save without that signature.

The equivalent CLI preview is `factory settings plan --settings "$settings_dir" --revision "$saved_revision" --input settings.json`. Each preview shows `message_base64` and the previous editor. Save with `factory settings save` and the same arguments plus `--policy-approvals approvals.json`. The approvals file is a JSON array with one `scope` and Base64 `signature` per changed governed repository. [Signing with Ed25519](github-draft-observation.md#sign-both-local-review-dispositions)

### Propose a release source

Under **GitHub source**, enable **Pin a public GitHub repository** for the exact scope and enter the reviewed owner, name, and numeric repository ID. The CLI uses the equivalent `release.github` object with a decimal string `id`. For a scheduled proposal, use the settings revision and `latest.number` reported by `release window`:

```sh
factory release propose --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --window "$latest_window"
```

The command reports `proposed_for_review` when GitHub associates the protected default tip with a single merged PR and that merge was recorded by the requested cutoff. It reads the PR separately, checks the active PR rule permits the configured strategy, and rechecks the tip, settings revision, and window before reporting. A later merge holds that window because the [candidate workflow](release-candidate-attestations.md) builds the current protected tip. The timestamp is the actual observation time. The command performs public GitHub reads and is suitable for invoking from a scheduler. [GitHub commit association API](https://docs.github.com/en/rest/commits/commits?apiVersion=2026-03-10#list-pull-requests-associated-with-a-commit)

On December 21, 2026, the CLI built from protected `main` checked two
disposable schedules against the same tip. GitHub recorded the merge of
[PR #106](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/106)
at 00:42:19 UTC. The 00:42 UTC cutoff returned
`hold` with `protected_tip_merged_after_cutoff`. The 03:48 UTC cutoff
returned `proposed_for_review` for
[`6841684`](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/684168446a55a958b86613ebcb11dce03f1c99b6).
Both checks were read-only. Selection, build and publication still require
their own decisions.

The earlier December 6 trial used the
[archived factory’s PR #101](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/pull/101).
It proposed `1a805fb92ef6ef10cab832eec8da4a99bdca598a8299d8a374d6b0917ccc87f8`
at the 19:29 UTC cutoff after the 13:45:46 UTC merge.

### Watch saved release windows

```sh
factory release watch --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id"
```

The foreground watcher wakes for the next cutoff or after 15 minutes, whichever comes first. It checks the latest window each time it runs. Start it separately for each repository you want to watch, or use `--once` from an existing scheduler. It saves the first proposal for each repository scope and cutoff in the private settings directory. Restarting or running two watchers preserves that first proposal. Use **Reload** in Settings to see the retained source and its associated PR. If settings changed since the proposal was recorded, the console labels the older proposal and the watcher holds it. Keep the settings directory to preserve the proposal records.

### Read the proposed source's reviews

Set `release.reviews.code` and `release.reviews.security` in the reviewed repository settings JSON. Each entry has an exact check `name` and a decimal string `app_id` for the dedicated producer. Set these pins before starting the watcher for the applicable window. For the retained source, use **Check pull request reviews** in Settings or run:

```sh
factory release saved-reviews --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision"
```

The report links the separate code and security results to the original PR head, along with the result, producer, and completion time. The proposed integration commit has its own revision. A review completed after the merge cannot satisfy the historical readback. Findings are available through the individual check links. Operators confirm the proposed revision, protected-branch requirements and review evidence before dispatching a build.

The factory repository requires successful Codex code review and Codex Security review on the exact PR head in addition to GitHub's required checks. [The structured GitHub check adapter](github-draft-observation.md#inspect-two-review-checks-for-one-pr) supports only dedicated check producers. The CLI can also [inspect local Codex code and security review artifacts](github-draft-observation.md#inspect-local-codex-code-and-security-reviews), verify [signed operator dispositions](github-draft-observation.md#sign-both-local-review-dispositions), and [check the open PR before merge](github-draft-observation.md#check-the-open-pr-before-merge). Use `factory release retain-disposition` with the same flags as `verify-disposition` to save the verified statement for readback. In **Releases & reviews**, reload the saved proposal to see separate local decisions for its exact PR head. The console checks the signature and labels decisions recorded after the merge or under earlier settings. Merge and publication authority remain tracked in the [release settings issue](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/8).

Use **Pin code and security review checks** to save each exact check name and App ID. If using signed local dispositions, **Assign a local review signer** pins the signer's principal and public key. After a signer change, a disposition from the new key may replace a retained one that the new key cannot verify; the factory keeps the earlier record beside it for audit. Saving these identities configures factory evidence checks. Manage the corresponding required checks and human review rules in GitHub.

To require an independent approval for preview selection, use **Pin the
independent reviewer** and enter the reviewed GitHub login and numeric account
ID. This is the `release.independent_reviewer` setting. The factory checks
that account's approval on the exact PR head before merge during candidate
selection and build dispatch. The check applies to every preview selection
for that repository. The factory uses the signed-in GitHub CLI to confirm
the merge identity if the public response omits it. The saved reviewer also
supplies the default for the self-development preflight and merge readback.
Check the approval before merging with the [open PR preflight](github-draft-observation.md#check-the-open-pr-before-merge).

### Select a scheduled candidate

With the repository and both review producers configured, use **Assign a candidate selector** in **Settings → Releases & reviews**. Enter the principal and its raw Ed25519 public key in standard Base64. The equivalent JSON field is `release.candidate_selector`. If a policy editor is configured, changes to the selector require that editor's signature.

```sh
factory release plan-candidate-selection --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision"
```

The command verifies that the retained proposal still matches the protected default tip and that both pinned checks passed for the original PR head by the time it merged. It shows the candidate, window, check IDs, signer, and `message_base64`. Decode that message and sign the bytes outside the factory with the selector's Ed25519 key. Save the signature as a JSON string containing standard Base64. Repeat the same command with `select-candidate` and add `--signature signature.json`. [Signing with Ed25519](github-draft-observation.md#sign-both-local-review-dispositions)

The selection command re-reads GitHub and verifies the current settings, retained proposal, and window before recording the signed selection. A different check, moved tip, changed settings, or expired window holds the selection. Reload Settings to see who selected the retained candidate. Build dispatch and release publication require separate decisions.

### Dispatch the selected build

The factory can dispatch a selected candidate through a dedicated GitHub App on the public build repository. The App requires repository **Actions: write** and **Metadata: read**, with the installation scoped to selected repositories. Supply the reviewed `schema_version`, `app_id`, `installation_id`, and `account_id` in a JSON file. The three numeric IDs are decimal strings. The protected `main` branch must contain the candidate workflow that accepts `release_intent`.

```sh
factory release plan-build --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --installation "$app_installation_json"
```

Review the displayed plan and retain its SHA-256 and intent. Repeat those arguments with `dispatch-build` and add `--plan-sha256 "$approved_plan_sha256"`. Pipe the App JWT from your authorized signer to standard input. The dispatcher rechecks the selection, the two review results and protected tip, reserves one attempt for the repository and cutoff, and submits the exact revision to the candidate workflow. It revokes the installation token after the attempt.

An acknowledged dispatch returns the run ID. If the response is lost, find the run in GitHub Actions by its exact `nwaf-build-…` intent, then inspect that run and attempt. The reservation remains active after a restart. Repeating the command cannot dispatch a second run for the same repository and cutoff. Keep the receipt in the private settings directory when restoring the installation. [GitHub workflow dispatch API](https://docs.github.com/en/rest/actions/workflows#create-a-workflow-dispatch-event)

### Inspect the selected build

After dispatching the protected macOS candidate workflow, enter the GitHub Actions run ID and attempt in the selected candidate’s **Candidate build** panel. The equivalent CLI is:

```sh
factory release build-status --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --run-id "$run_id" --attempt "$attempt"
```

The readback requires the current signed selection and a workflow run created after it was recorded. It matches the public repository, workflow, branch, revision, successful attempt, and one unexpired artifact. If the factory reserved a dispatch for that window, the run title must also match the retained intent. An older selection record that has no recording time cannot attribute a build. The reported artifact digest covers GitHub's outer ZIP file. Use `factory release verify-build` with the same scope, revision and run arguments and add `--download-dir "$candidate_dir" --gh-binary "$gh_binary" --gh-sha256 "$gh_sha256"` to verify the archive and SBOM from that artifact. [Verify the candidate attestations](release-candidate-attestations.md#verify-a-selected-build-with-the-factory-cli) · [GitHub workflow attempt API](https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run-attempt) · [GitHub artifact API](https://docs.github.com/en/rest/actions/artifacts#list-workflow-run-artifacts)

### Solo maintainer

The default Solo route also applies to high-risk changes. To require a hold on your own PRs, select **Hold my PRs on high-risk paths** in the review profile. The CLI field is `release.solo_hold_paths`. For example, use `[".github/workflows", "go.mod"]` to cover a directory tree and one file. Omit the field to keep the default. Use 1–64 distinct, case-sensitive repository paths of up to 240 bytes each, without wildcards or trailing slashes.

The live Solo route checks both rename paths. It stops on a match, incomplete or unsupported file lists, more than 100 files, or a changed PR. A hold cannot be resolved through the maintainer's own approval. Other authors still require the pinned human's current approval. This setting does not grant delegated service access or change the seven checks, F27, or GitHub rules. Apply policy changes through the previous editor and use a fresh reviewed head after changing policy. Previously published GitHub checks cannot be withdrawn by a local settings edit.

In **Settings → Releases & reviews → GitHub source**, enable **Solo maintainer**. Pin the human maintainer by login and account ID, the local owner signer, and two distinct review names from one dedicated Review App. The saved field is `release.reviews.solo_maintainer`. Saving settings never edits GitHub.

Require strict checks for **Codex code review**, **Codex Security** and **Factory Review Policy** pinned to the Review App. Preserve all existing CI pins, PRs, stale dismissal, thread resolution, force-push and deletion protections and empty bypass lists. Solo uses zero universal GitHub approvals and no universal last-push approval. For other profiles the original approval preflight remains in effect.

For a ready PR, select **Check pull request reviews** in **Releases & reviews**.
When the saved Solo reviewers and GitHub rules match the seven factory checks,
the report includes the four CI results on the same head. Failures and skipped
checks appear first. Follow **View check on GitHub** for the underlying run.
A missing, ambiguous or incomplete inventory cannot count as a pass. If the
PR changes during lookup, refresh before relying on any result. The snapshot
does not authorize a merge. The controller checks protection again at merge time.

1. For a factory or other contributor's PR, the pinned maintainer reviews the exact head in GitHub. Never push to a candidate you review. Use the publisher for revisions. Fork PRs remain outside this release path.
2. For the maintainer's own PR, capture an extra clean, read-only Codex review in a fresh session. Store the exact opening criteria in `criteria.txt` without a trailing newline. Begin the user prompt with those bytes and a newline. Review the criteria and report independently. In the [disposition input](github-draft-observation.md) add an `acceptance` object with the second capture's `version`, `provenance_sha256`, `completion_sha256`, `criteria_sha256` and `disposition` (outcome and private notes digest). Supply `--acceptance-artifacts` pointing to that private capture alongside the original code and security evidence for preparation, verification, planning, publication and merge. Stop for any unresolved finding.
3. Review and sign the exact disposition. Inspect the three entries from `release plan-review-checks`. Use each approved role once with `release publish-review-check` for `code`, `security` and `policy`. Confirm all required CI jobs separately. Run `release merge-review-gate` again immediately before merge. If the PR or evidence changes, hold and obtain new evidence. After revocation use a fresh commit. The three check runs must share one decision digest.
4. Keep independent human approval for self-development and release qualification. An accepted personal PR does not qualify the factory as its own developer.

### Check merge protection before self-development

In **Settings → Releases & reviews**, choose **Check saved merge protection** for a repository with a pinned public GitHub identity. This reads the active rules at the saved integration branch and checks the approval count, last-push approval, stale approval dismissal, conversation resolution, strict checks, branch controls, merge method, and the configured code and security check producers.

```sh
factory release merge-protection-status --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision"
```

The report shows which requirements need attention. To check bypass permissions, rerun the CLI command with `--verify-bypass` while signed into GitHub CLI with access to the active rulesets. The factory reads each ruleset twice using GET requests and requires an explicit empty bypass list. It holds the check when a bypass actor exists, access is missing, or the inventory changes. GitHub returns bypass details only to callers with write access to the ruleset. The browser uses public data and leaves this check to the owner CLI. Before the trial, repeat the command with `--reviewer "$reviewer_login" --contributor "$contributor_login"` to check that the named GitHub user has write access and a different numeric account ID from the planned contributor. Confirm that an independent person controls the reviewer account and is available for the trial. Keep the preflight results with the self-development qualification record, then capture the reviewer’s actual approval on the trial PR head. [GitHub collaborator permissions](https://docs.github.com/en/rest/collaborators/collaborators#get-repository-permissions-for-a-user) [GitHub active rules API](https://docs.github.com/en/rest/repos/rules#get-rules-for-a-branch) · [GitHub ruleset details](https://docs.github.com/en/rest/repos/rules#get-a-repository-ruleset)

On December 21, 2026, the active factory’s `main` required seven checks.
GitHub Actions (App 15368) supplied `check`, `Dependency review`,
`Go checks` and `Model gateway fixture`. The separate review App (6204424)
supplied `Codex code review`, `Codex Security` and `Factory Review Policy`.
GitHub’s blanket approval count was zero. Under [Solo](#solo-maintainer),
the policy check requires an independent human approval on the current
head of a factory-authored PR. Retain that approval for F27. Recheck the
actual rules and producers for each candidate.

The December 7 readback at `5c0e68a` covered the archived factory with
four required Actions checks and an empty bypass list. The owner approved
a local review fallback for [archived PR #102](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/pull/102)
during the connector outage. That decision applied only to that revision.
See [Preview public review checks](github-draft-observation.md#preview-public-review-checks).

### Record independent approval on a merged PR

After the self-development trial PR merges, use the repository scope and numeric reviewer ID from the preflight. Pin the exact candidate and integration commits independently.

```sh
factory release human-merge-status --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --pull "$pull_number" --pull-id "$pull_id" \
  --candidate "$candidate_sha" --merge "$merge_sha" --reviewer-id "$reviewer_id"
```

The report binds the repository and PR IDs, saved scope and settings revision, review ID, candidate and merge commits, and submission and merge times. It requires the named reviewer to differ from the PR author and to have a current approval for the exact candidate that was submitted before the recorded merge. The report holds when review and merge ordering is ambiguous. Some public GitHub responses omit the merge commit. For those PRs, add `--verify-merge-identity` while signed into GitHub CLI to read the merge field from the legacy API. The lookup must match the public PR head, repository, and merge time. Keep it beside the branch-policy observation, the two AI review results and the local `factory release verify-merge` proof for the reviewed Git bundle. [GitHub review inventory](https://docs.github.com/en/rest/pulls/reviews#list-reviews-for-a-pull-request) · [GitHub pull request details](https://docs.github.com/en/rest/pulls/pulls#get-a-pull-request)

### Collect the self-development merge evidence

While the reviewed merge is the protected tip, collect the merge evidence in one read-only command. Sign in to GitHub CLI so the factory can verify bypass lists, reviewer access, and the merge identity.

```sh
factory release self-development-evidence --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --pull "$pull_number" --pull-id "$pull_id" \
  --reviewer "$reviewer_login" --contributor "$pr_author_login" \
  --checkout "$trusted_checkout" --bundle "$reviewed_bundle" --bundle-sha256 "$bundle_sha256" \
  --base "$reviewed_base" --candidate "$candidate_sha" --merge "$merge_sha"
```

Use `--read-gh` and `--read-gh-sha256` together to route public reads
through a reviewed, pinned GitHub CLI. Keep the signed Solo decision in
the original settings directory. GitHub can return an empty PR list for
a check after merge. In that case the factory verifies the owner signature,
settings revision, repository, PR, base and head. All three checks from
the pinned review App must carry the same signed decision digest under
their respective roles. The factory confirms the merge identity before
and after reading the checks. A missing field, conflicting PR, or late
result holds the report. This procedure applies only to self-development
evidence and still requires independent human approval.

The report ties current protection, the named reviewer’s pre-merge approval, and both successful AI checks to the same pull request and candidate. It verifies the bundle against the integration commit and rereads protection and reviewer access before reporting a match. The merge-commit strategy checks both parents and the tree. The squash strategy checks the enrolled base parent and exact reviewed tree while using GitHub’s pull request record to establish which candidate was squashed.

Keep this report with the pre-merge protection record, live factory run, and qualification review. The build, artifact provenance, activation, rollback, and post-activation smoke require their own evidence before the self-development gate passes.

### Plan activation from the reviewed build

When the reviewed build is available, prepare executable pins for the exact generation you intend to replace.

```sh
factory release plan-activation --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --merge "$merge_sha" \
  --run-id "$run_id" --attempt "$attempt" --download-dir "$candidate_dir" --gh-binary "$gh_binary" --gh-sha256 "$gh_sha256" \
  --root "$installation" --expect-generation "$current_generation"
```

The command verifies the selected archive and SBOM attestations again. It reads the two executable hashes from a private snapshot of the verified archive, checks the archived revision and checksums, and confirms that the installation selection and signed build selection stayed current. It prints the two hashes and observed installation generation for review.

To activate the verified bytes, follow the existing [generation switch procedure](fixture.md#switch-the-installed-release). Use the plan’s two executable hashes and observed generation. The switch independently checks the staged executables and expected generation. Keep the plan and resulting generation with the merge, build, and post-activation checks.

### Authorize preview publication

After assigning a candidate selector, enable **Assign a release publisher** in **Settings → Releases & reviews**. Enter the publisher principal and raw Ed25519 public key in standard Base64. The equivalent JSON field is `release.release_publisher`. The previous policy editor approves the change when that authority is configured. Keep the private signing key with the publisher.

```sh
factory release plan-publication --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --run-id "$run_id" --attempt "$attempt" \
  --download-dir "$candidate_dir" --gh-binary "$gh_binary" --gh-sha256 "$gh_sha256" --tag "$preview_tag" --notes "$release_notes"
```

Use a prerelease tag such as `v0.1.0-alpha.1`. Review the notes and the displayed tag, selected commit, and archive and SBOM hashes. Decode and sign `message_base64` outside the factory. Save the signature as a JSON string in standard Base64. Repeat the same arguments with `authorize-publication` and add `--signature signature.json`. Both commands verify the build, attestations and original review checks. A change to the notes, tag, build attempt, archive or SBOM needs a fresh signature. [Signing with Ed25519](github-draft-observation.md#sign-both-local-review-dispositions)

The factory retains the first signed approval for the repository and window. Keep the settings directory, reviewed notes and candidate files together for audit and recovery. Reload Settings to see the authorized tag and publisher.

### Stage a draft preview

An authorized operator creates the approved tag on the verified commit using the repository's normal tag rules. Use a dedicated GitHub App with **Contents: write** and **Metadata: read**, installed for selected repositories. Use its reviewed installation JSON and numeric bot account ID.

```sh
factory release plan-preview-draft --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --installation "$app_installation_json" \
  --bot-id "$app_bot_id" --notes "$release_notes"
```

Review the plan and retain its SHA-256. Repeat the arguments with `stage-preview` and add `--plan-sha256 "$approved_plan_sha256"`. Pipe the App JWT from your authorized signer to standard input. The factory checks the existing tag and creates an unpublished prerelease using the signed notes. It reserves one attempt per repository and tag. A repeat after a lost response reads back a matching App-authored draft under that reservation. Keep the reservation with the settings backup. [GitHub release creation API](https://docs.github.com/en/rest/releases/releases#create-a-release)

The command reports and retains the draft ID. Upload each approved file separately before making the release public.

### Upload a preview asset

Run the preview with the retained draft ID, the directory used for verification, and one of `archive`, `checksum`, or `sbom`:

```sh
factory release plan-preview-asset --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --release-id "$draft_id" \
  --download-dir "$candidate_dir" --asset archive
```

Review the plan and repeat the arguments with `upload-preview-asset` and `--plan-sha256 "$approved_plan_sha256"`. Pipe the same dedicated App's JWT to standard input. The factory rechecks that the draft, tag and file digest match the signed approval, then uploads a private snapshot of the approved bytes. Review and run the other two asset plans the same way.

The upload record allows one attempt per asset name and staged release. If the response is lost, repeating that exact plan checks GitHub for an asset with the approved digest and matching App attribution. The settings store retains each verified asset ID. An incompatible asset or unknown outcome holds the request. Repeat a previously verified upload to retain its ID if you used an older build. [GitHub release asset API](https://docs.github.com/en/rest/releases/assets#upload-a-release-asset)

### Promote a staged preview

Prepare a promotion plan after the factory has retained all three asset IDs. Review the draft ID, tag, selected revision, notes digest, and each asset ID and digest.

```sh
factory release plan-preview-promotion --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --release-id "$draft_id"
```

Arrange exclusive control of writes to the draft, tag, and assets for the duration of the command. GitHub does not provide an atomic condition spanning those resources. With that window in place, repeat the arguments using `promote-preview --plan-sha256 "$approved_plan_sha256" --exclusive-write-window` and pipe the staging App's JWT to standard input. The factory checks the signed draft and retained uploads immediately before publishing it as a prerelease. It checks the public release and the same asset IDs afterward. [GitHub release update API](https://docs.github.com/en/rest/releases/releases#update-a-release) · [GitHub conditional request guidance](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests-if-appropriate)

A durable reservation allows one publication request per repository and release ID. If the response is lost or GitHub has yet to show the release publicly, repeat the same approved command while the release window is current. The reserved attempt reads public state without using App credentials. Preserve the reservation on any unresolved outcome.

### Check the public preview

After publication, select **Check published release** beside the authorized tag or run:

```sh
factory release publication-status --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision"
```

The check reads the public GitHub Release by the approved tag. It requires the tag to resolve to the selected commit, the release to be a prerelease published after the approval was recorded, and the notes to match the signed digest. It compares GitHub's reported digests and file names for the archive, checksum and SPDX inventory. A missing, extra or changed file holds verification. Older undated approval records still display in Settings and cannot establish publication order. The readback reports whether GitHub marked the release immutable. [GitHub release API](https://docs.github.com/en/rest/releases/releases#get-a-release-by-tag-name) · [GitHub asset API](https://docs.github.com/en/rest/releases/assets#list-release-assets)

## Verify locally

The Go tests exercise browser session authorization, bounds and enrollment changes. Broker tests read the synthetic credential through the broker boundary, verify that a rotated credential cannot satisfy an older grant, and inspect the resulting broker state, worker journals and restored Settings metadata for the fixture key values. The integration fixture starts the real CLI console and reads two disposable factory enrollments with colliding local task IDs.

```sh
go test -race ./internal/dashboard
go test -tags integration -run '^TestOperatorWorkView$' -count=1 -v ./test/integration
```

## Human involvement preview

Open **Settings → Human involvement** in a console with an owner settings directory. Choose **Installation defaults** first. Apply a preset or adjust each decision. Select a configured repository to narrow those defaults. **Reset** removes overrides for the selected scope. Read the effective value on the right, including the previous choice and source for changed rows.

For example, select **Scoped unattended** at installation level and **Review before merge** for one repository. That repository now previews an owner decision at merge. A second repository inherits the installation preference. Setting installation push to **Block** stops both in the model. **Automatic** is unavailable for release, deployment and rollback.

The console matches the selected project, repository and source before
displaying the sample. If the response has no unique match, the console
clears the sample and asks you to reload Settings.

Choose **First attempt passes** or **One repair after a failed check**.
Both previews follow a low-risk metered change through attestation. Each
assumes you accept every prompt and stops at the first block. In the repair
scenario, a rejected first build reaches the repair decision before a second
reservation. If spending requires approval, expect two funding prompts unless
an earlier block stops the task. Switching scenarios changes only the preview.

The row totals include all stages, even those the sample never reaches.
The CLI returns `sample_pauses` and `sample_stop` for the first attempt and
`repair_pauses` and `repair_stop` for the repair scenario. A second `spend`
entry means a new reservation. Neither preview reserves money.

The sample uses the metered OpenAI route. The CLI field `sample_budget`
shows the lowest draft task, daily or monthly ceiling across the installation,
OpenAI and the selected repository. A zero ceiling stops the sample at funding.
A zero repair allowance stops the repair scenario before its second reservation.
Without a budget policy the simulation uses stage preferences alone.
The console separately shows the broker’s unreserved lifetime amount when
Settings loaded, if known. Reload to refresh it. A task still needs a quote,
current scoped usage and an authorized reservation.

`sample_writes` and `repair_writes` list the GitHub steps reached in order
before the first block. Check the corresponding stage rows for the effective
choice and its source. These lists describe a simulation and grant no writes.

The sample separates **Mark ready** (`ready`), **Request Codex reviews**
(`request_reviews`) and **Record review decisions** (`review`). A draft can
be ready without the publisher posting review requests. Blocking requests
stops the sample before check publication or merge. Existing installations
without a request preference default to **Ask** for that step. Repository
overrides can narrow the installation choice. The simulation leaves the
signed service grant and GitHub review triggers unchanged. Older builds
reject the new preference key. Test with a separate settings directory and
keep a compatible settings backup for rollback.

A preference edit appears even if an installation limit keeps
the effective choice unchanged. The saved override can take effect later
if the installation limit changes.

**Save preferences** saves the entire Settings draft and advances its revision. Review other edits first. Existing revision-bound decisions may need renewal. An older editor must reload. The preview is a hypothetical eligible task. It neither authorizes work nor changes the live Solo requirements. Opening this panel does not send a provider request.

The equivalent read-only command takes the config object used by settings validation and the revision from settings show. Omit the revision for an empty store.

```sh
factory settings involvement --settings "$settings" --revision "$revision" --input "$draft"
```

The optional `involvement_preview` object on the installation or an individual repository maps stage IDs to `ask`, `automatic` or `block`. Omitted repository entries inherit. Run previews against the same revision to compare results. Use a disposable settings directory for experiments because older binaries may reject the new optional field.

### Inspect saved preferences

Run `factory settings history --settings "$settings"` to read the ten most
recent saves, newest first. Each entry shows installation and repository
preferences before and after the save. It identifies the previous policy
editor where configured. A policy approval digest refers only to the
authorized policy edit. Saving preview preferences alone grants no permission
and requires no additional signature.

Back up the entire private settings directory. Each save adds an owner-only
`settings-history-<revision>.json` file before publishing `providers.json`.
History follows links from the current revision, so interrupted saves cannot
appear as committed edits. Records include policy and configuration digests
and omit connection details, credentials and raw signatures. Keep them
private. The history supports local inspection and cannot prove integrity
against an owner who replaces the entire store.

An `older_revision` indicates more retained records beyond the display limit.
An `unavailable_revision` marks a gap, including saves by older versions.
A damaged record stops inspection. History never grants authority or restores
settings automatically.

### Enrolled service controls

For a repository already enrolled under [ADR-0032](adr/0032-unattended-operation.md), **Settings → Human involvement** also shows the signed service policy separately from the simulation. The console must be editing the service settings store. Selecting a preset never grants service authority.

**Service review** must be Automatic to sign a machine decision. **Merge eligibility** must also be Automatic to publish any of the three checks or report an eligible merge. Ask leaves the decision to a person through the supervised process. Block stops that service operation. No setting lets the service merge or remove required checks.

Review changes under **Releases & reviews → Preview policy approvals**. The previous policy editor authorizes enrollment and policy changes. The review service never uses the editor's key. See the [pilot record and remaining qualification](unattended-factory-operation.md#delegated-review-pilot--2026-12-16).

### Control an active publication

For the [disposable trial](operator.md#control-an-active-delegated-publication),
use `factory gui --startup-notices --run-controls` under the operator account.
Startup notices alone cannot control a run. Check the repository, pull number
and head revision in **Review and merge**. Pause blocks the next write. Resume
requests continuation under the existing grant. Stop and deny are final and
need confirmation in the panel. A pending write can finish after a stop.

If a response is lost, refresh to read the recorded state. A disconnected
panel cannot establish whether a write completed. After the controller exits,
consult the retained evidence before taking further action.


After an interrupted controlled trial, refresh **Publication held**. The
owner can expand **Retained evidence** for the base, the PR head when known
and the available record, policy and review digests. The time is the original
admission time. The count covers operator commands in this trial journal only.
If a write is uncertain, compare GitHub with the private receipts before
authorizing new work. Acknowledging the notice records delivery only. A
stopped process cannot resume or replay a consumed issue.

### One alert per decision

All connected consoles can display the same pending item. When a visible tab
first displays it, the service records one announcement claim under the pinned
installation and decision ID. A second tab or a restarted service will still
show the item without repeating the alert. A hidden tab waits for a visible
refresh. The claim can only suppress a transient alert. If a connection drops
after the service records the claim, the alert may be missed. The pending
item remains available. Only **Acknowledge notice** records owner receipt.
Neither action changes the grant or resumes work.

### Inspect publication evidence

For new controlled trials that reached a signed review decision, expand
**Retained evidence** on a hold or open the completed entry under **Runs**.
The report links to the public issue, comparison between the recorded base and
head, both hosted review comments and the individual GitHub check runs.
Unconfirmed results appear before successful checks. The four CI links come
from the same authenticated observation as the review proof. Each subsequent
check needs the review App's receipt for that exact head. The merge link
requires all seven results and a matching recorded merge revision.

Links open GitHub only when selected. The console stores identifiers and
digests without copying review bodies, test output or source patches into
the report. The report describes the original trial. It cannot authorize a
write or replace a new GitHub check. Older records and holds before the
signed decision may lack these references. A changed receipt makes the
report unavailable. Keep the private journal for reconciliation.

If the trial ends while its last complete check observation shows failures
or skips, the report puts those results first. Only unique checks from the
required producer on the exact head get links. Other results remain
unconfirmed. This diagnostic cannot supply a passing review or start a retry.
