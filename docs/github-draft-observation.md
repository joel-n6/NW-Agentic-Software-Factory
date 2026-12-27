# Publish and observe a disposable public GitHub draft

`factory draft-observe` reads one existing same-repository draft and observes
one expected check. It is a read-only part of [F09](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/4).
The installed `branch-create` command can publish the exact reviewed commit.
The separately approved `draft-create` command opens a draft from that branch
or from an operator-staged candidate on the disposable profile. The local Git bundle
path continues to work without a GitHub installation.

Anonymous GitHub REST reads share a rate limit by source IP. Branch creation,
draft creation and repair feedback each have their own bounded read stage. The
combined sequence can exhaust GitHub's 60-request hourly quota on one IP.
Allow the quota to reset between stages as needed, and use a current approval
for each write. [GitHub REST API rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api)

Use the repository enrollment and a separate operator-reviewed target file.
Pin the numeric repository, draft and App IDs from independently reviewed
GitHub metadata. Pin the precise base ref and SHA, the head ref and SHA, and
the expected check name. Use the `enrollment_digest` from the enrollment
receipt as `enrollment_sha256`. Decimal strings retain the exact IDs in
JSON tooling. Keep the target file under operator control.

```json
{
  "schema_version": 1,
  "scope": {"project_id": "demo", "repository_id": "repo-a", "source_id": "fixture"},
  "enrollment_sha256": "<enrollment digest>",
  "owner": "example-owner",
  "repository": "example-repository",
  "repository_id": "123456",
  "draft_number": "14",
  "draft_id": "345678",
  "base_branch": "main",
  "base_sha": "<exact enrolled base SHA>",
  "head_repository_id": "123456",
  "head_branch": "factory/example",
  "head_sha": "<exact candidate SHA>",
  "check_name": "build",
  "check_app_id": "456789",
  "deadline": "2026-12-02T21:00:00Z"
}
```

```sh
factory draft-observe --enrollment "$enrollment" --target "$reviewed_target"
```

The observer checks the public repository's numeric ID, the open draft and
both repository IDs. It reads actual base and head refs and then rereads the
draft after listing the checks. A check must match the exact configured name,
producer App and head SHA and cite the same pull request and ref identities.
Each response is a bounded point-in-time observation. An open pull request
that is ready for review reports `pull_request_open_not_draft`. Closed and
merged pull requests report `pull_request_closed` and `pull_request_merged`
respectively, after binding the same stable pull request and repository IDs.
Incomplete disposition fields leave the state unconfirmed.
Forks, checks without exact PR attribution, and legacy commit statuses
have separate qualification needs.
[GitHub pull request API](https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#get-a-pull-request)
· [Git ref API](https://docs.github.com/en/rest/git/refs?apiVersion=2026-03-10#get-a-reference)
· [Check runs API](https://docs.github.com/en/rest/checks/runs?apiVersion=2026-03-10#list-check-runs-for-a-git-reference)

GitHub Actions uses a generated merge commit for `GITHUB_SHA` on the
`pull_request` event. The PR's head commit is available separately. The
Checks API associates a run with a commit through `head_sha` and identifies
related pull requests through `pull_requests`. This observer matches both
API fields. A merge-only check can be absent from the head lookup, and a
run bearing another SHA stays unconfirmed even with an exact PR association.
These fields do not prove the commit that a workflow actually checked out or
the event that produced the check.
[GitHub Actions pull request events](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#pull_request)

The receipt distinguishes success, failure, inconclusive completion, missing,
pending, ambiguity, unconfirmed readback, and elapsed deadlines. A check
recorded as completed by the deadline retains its observed conclusion on
readback. The command returns a structured receipt for blocked and unconfirmed
states as well as success. Read its `state` to interpret the observation.
GitHub's `action_required` conclusion is reported separately. A waiting
check does not identify an approval requirement. Access errors, malformed
data, changing pagination and incomplete attribution leave the state
unconfirmed. Multiple runs from the pinned producer with the same check name
are ambiguous, including reruns.

Requests are anonymous HTTPS GETs to `api.github.com` using API version
`2026-03-10`. The observer follows no redirects, ignores environment proxies,
and has a 15-second total window, a 2 MiB response limit, up to four pages of
50 check runs and at most ten GETs. It refuses the commit-level check list
when the suite count reaches GitHub's 1,000-suite boundary. Pagination links
indicate continuation. The observer constructs the next request itself.
[GitHub pagination](https://docs.github.com/en/rest/using-the-rest-api/using-pagination-in-the-rest-api)

The output records the expected identities, actual matched check status and
observed completion time when confirmed. It contains no evidence about push
or pull-request execution safety, required approvals, or publisher authority.
See the [two-repository publication trial](#live-two-repository-publication-trial)
for the separate GitHub workflow and review evidence.


## Inspect check feedback after a verified handoff

Use `draft-feedback` when the open draft is supposed to contain a candidate
from a completed factory delivery. Supply the saved successful status and
managed snapshot from [restore-check](postgres-recovery.md#inspect-a-completed-delivery-after-restart).
The command verifies the retained parent and child result, final approval and
Git bundle before reading GitHub. The reviewed draft target must name that
same candidate SHA as its head.

```sh
factory draft-feedback --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" \
  --candidate-root "$candidate_root" --target "$reviewed_target"
```

The receipt identifies the completed child and its handoff evidence digest.
Read `state` and `next_action` for the operator's next inspection. A missing
check or reported startup failure calls for checking configuration. A failed
check calls for inspecting the failure and its origin. A stale check needs a
freshness check. A moved base or head needs renewed target reconciliation.

GitHub's `waiting` status reports a deployment protection rule. A required
review, wait timer, or custom protection rule can account for it. The
separate `action_required` conclusion calls for inspecting the requested
action. Use GitHub to confirm any actual pending approval. [Check statuses](https://docs.github.com/en/pull-requests/reference/status-checks) · [Deployment protection rules](https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments)

These observations leave the successful handoff and its evidence intact.
The observer returns evidence for inspection. An owner who wants a correction
can use the separate [draft repair command](operator.md#repair-a-published-draft).
Rerunning checks and publishing a revised commit each need their own authority.

For CI-driven repair, the controller matches a failure annotation to the
selected check and file. The selected check must belong to that draft alone.
An unselected check with one complete association to a different pull request
does not compete for the draft, even when both pull requests share a commit.
A final full annotation page needs corroboration from the selected run's
reported annotation count. The controller rejects incomplete inventories.
[GitHub check run annotations](https://docs.github.com/en/rest/checks/runs#list-check-run-annotations)

### Recover feedback after a lost draft response

Use the original intent and its independently retained file digest. The command
checks the local handoff and repair parent first, then looks for one matching
pull request. It verifies the bot, marker and refs before reading checks.
For signed-in public reads, supply both pins for the reviewed native GitHub CLI.
Omit both reader flags for anonymous public reads.

```sh
factory draft-feedback --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" \
  --candidate-root "$candidate_root" --reviews --target "$reviewed_target" \
  --intent "$reviewed_intent" --intent-sha256 "$intent_sha256" \
  --read-gh "$reviewed_gh" --read-gh-sha256 "$gh_sha256"
```

Read `reconciliation` first. If the exact open draft cannot be confirmed,
`feedback` is absent and `next_action` stays at `reconcile_original_intent`.
Do not resend a write on the strength of an empty lookup. When confirmed,
`feedback.observation` contains the subsequent check and review readback.
Its state can change after reconciliation. Inspect both records.

The `correction` section separates the handoff's build limit from current
feedback. A second local build or a published correction consumes the last
build. A funded single-dispatch task has no correction. For an installed
first-build public task, `verify_remaining_slot_with_controller` means
another child may already have claimed the slot. Check the original run
before preparing a [draft repair](operator.md#repair-a-published-draft).

Inspect an exact change request against the current draft. A failed check
alone cannot authorize changes. The controller must confirm the dedicated
code check and matching file annotation or revalidate the selected review.
A successor identifies the original run, candidate and handoff digest.
Verify and review the new child independently. Use a fresh branch and
separate branch and draft approvals. GitHub can mark an ancestor merged
without a review of the successor.

Prepare the reviewed target from the original intent's target. Set a separate
UTC deadline for observing checks. Leave both PR IDs unset to discover the
draft, or supply both the exact PR number and numeric ID to skip discovery.
Only those IDs and the observation deadline may differ from the intent.
Without a target, a confirmed lookup returns `supply_observation_target`
and stops before reading checks or reviews. An expired dispatch window
does not prevent readback. A new observation deadline cannot renew approval.
This path cannot establish push token revocation, grant a repair, or prove
merge eligibility. Check those separately.

### Read the draft's review feedback

Add `--reviews` to `draft-feedback` to include `observation.reviews` when the
draft and both branch tips still match the reviewed target after the read.
The observer reads
the public review list twice within the same 15-second window. Each list can
span four pages of 50 reviews, and the feedback phase makes at most 18
GETs. Intent recovery and signed-in repository confirmation use additional reads. Unavailable, changing, or incomplete review data returns
`unconfirmed` with no exact review entries. CI and review remain independent
observations. A full page without a recognized continuation also leaves the
inventory unconfirmed.

`exact` gives the GitHub review ID, reviewer account ID, state, submission
time, and reviewed commit for each reported exact comment or disposition.
Exact change requests also carry `body_sha256` when GitHub supplies the body.
It identifies the reviewed prose version without including the text.
The observer excludes pending reviews and GitHub Bot accounts. For each
GitHub User account, the newest submitted approval, changes request, or
dismissal replaces its earlier dispositions. A dismissal suppresses earlier
dispositions. A comment does not supersede them. Tied latest timestamps
from the same account leave the review state unconfirmed. A disposition for a
different commit contributes no exact approval or changes request, even when
the pull request number is the same. The receipt omits review text and links
supplied by the response.

An exact changes request points to `inspect_review_changes` when the check
passes. Exact approvals and requests from different accounts together point
to `inspect_conflicting_reviews`. An observed approval is a record from the
public list. Reviewer eligibility, code-owner or team requirements, resolved
conversations, and effective protected merge status require a separate
inspection in GitHub. GitHub account type does not prove human control.
[List reviews for a pull request](https://docs.github.com/en/rest/pulls/reviews#list-reviews-for-a-pull-request)
· [Required reviews on protected branches](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches#require-pull-request-reviews-before-merging)

## Inspect two review checks for one PR

Use `factory release review-status --enrollment enrollment.json --target review-target.json` to read independent code and security results from dedicated GitHub Apps for an exact open public PR. The target contains `schema_version`, a `pull` object using the [observer target identity](#inspect-check-feedback-after-a-verified-handoff) with `check_name` and `check_app_id` omitted, and two objects named `code` and `security`. Each review object has a trusted `name` and a decimal string `app_id`. The two check identities must differ. Choose the producer identities from an independently reviewed repository policy.

The report records each check's identity, commit, outcome and evidence URL independently. Inspect `state` for `reviews_passed` or `hold`. A successful command reports the observation. A stale head, unattributed, duplicate, skipped or failed review holds the gate. The observer rechecks the PR after reading both results and discards both if the target changed. Findings stay with the review producer. The report supplies neither a GitHub merge check nor merge permission.

This adapter consumes structured Checks API results from dedicated review producers. GitHub Actions, CodeQL, PR comments, and reactions cannot supply evidence through this adapter. On factory PR #101 the Codex connector posted error comments and its two review results were absent from the head's Checks inventory. Official local review evidence and any future Codex producer integration require their own verified intake. [GitHub Checks API](https://docs.github.com/en/rest/checks/runs?apiVersion=2026-03-10#list-check-runs-for-a-git-reference)

### Compare saved reviews with GitHub enforcement

In Settings, save the public repository and its two review producers, then
enter a ready PR number and select **Check pull request reviews**. The CLI
equivalent is `factory release review-status` with the same two pins and
exact target above. Compare the head, each App ID, name, outcome and link.
`code_required` and `security_required` reflect active branch rules returned
by GitHub. Missing or conflicting App bindings, unavailable rules, a branch
that need not be current or missing thread resolution hold this review gate.
A repository relying only on classic branch protection needs separate
verification and stays on hold when the rules endpoint cannot prove these
requirements. This observation does not establish bypass permissions or
independent human approval.

For a local disposition publisher, use two distinct contexts such as
`Codex code review` and `Codex Security`, pinned to the verified numeric ID
of the dedicated review App. These are example names. Do not assume an App
or rule is installed. Preserve every existing CI and human requirement.
Resolve blocking findings before signing an acceptance. Use
`changes_required` for unresolved findings. During an outage hold the merge,
retain the private evidence and reconcile uncertain writes. After recovery
verify the live head and both results again. Never post a substitute success.

For a disposable trial, capture the current effective rules, then add both
required checks without granting bypass. Record each exact head, public check
link, producer and merge state. With all other requirements met, show a hold
with either result absent and success with both present. Push a new commit
to the same PR and confirm ordinary merge is blocked again. Collect fresh
reviews, CI and any required human approval before confirming eligibility.
Retain only redacted observations in public evidence.

## Inspect local Codex code and security reviews

The factory's local Codex CLI capture uses four private files. The `provenance.json` receipt records the original base, head, CLI version, model, clean checkout status, and read-only sandbox settings. The `verify-after.json` receipt records the unchanged revisions, clean checkout status, and transcript hash. The `status` file records the CLI exit code and `review.log` contains the transcript. Inspect the capture with independently retained receipt digests:

```sh
factory release inspect-code --artifacts "$private_code_review_dir" \
  --base "$reviewed_base" --head "$reviewed_head" --producer-version "$cli_version" \
  --provenance-sha256 "$starting_receipt_digest" --completion-sha256 "$completion_receipt_digest"
```

The command checks the receipts, clean checkout before and after, a zero CLI exit, and the transcript hash and CLI header. It reports the matching session and digests. The reviewer evaluates the transcript and dispositions separately from CLI completion. [Codex CLI review command](https://learn.chatgpt.com/docs/developer-commands?surface=cli#codex-review)

The existing PR #101 capture matched CLI version `0.174.0-alpha.17`, base `3512935f`, head `f36abf8e`, and transcript SHA-256 `d8f1865982793f539406e6cd662401135ea5de479137b7b1dcf9517dcc796a92`. The inspection reused the existing capture without making a model request. [Factory PR #101](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/pull/101)

### Codex Security plugin artifacts

Keep the official Codex Security plugin's completed branch-diff artifacts in a private directory. Use the recorded base and head revisions, pinned plugin version, and independently retained manifest digest:

```sh
factory release inspect-security --artifacts "$private_scan_dir" \
  --base "$reviewed_base" --head "$reviewed_head" \
  --producer-version "$plugin_version" --manifest-sha256 "$manifest_digest"
```

The command checks the plugin's version 1.0 manifest, the completed scan's exact base and head, and the sealed findings digest and scan ID. Its output contains counts and identifiers, so the full findings and scope details stay in the private directory. An `evidence_matched` result means the bytes match the supplied pins. The operator still verifies provenance, assesses limitations and exclusions, resolves findings, and reviews the exact commit before making a merge decision. [Codex Security plugin review artifacts](https://learn.chatgpt.com/docs/security/plugin/code-changes)

The local PR #101 artifact inspection matched plugin version `0.1.95`, base `3512935f`, head `f36abf8e`, manifest SHA-256 `a5094b32a59a947806108f5799d4ddaa3b9af559829e239a6806e32d66a6fba5`, and findings SHA-256 `85d0186a89ff023c8f50bd1e0537703e9943b79a60fbeebd38a4228d9abca694`. It reported zero findings and five scope limitations. This inspection used the existing scan files and made no model request. [Factory PR #101](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/pull/101)

### Hosted security evidence

For a ready public PR, inspect the current hosted result using the same settings revision and exact pull identity used by the signing workflow.

```sh
factory release inspect-hosted-security --settings "$settings_dir" \
  --revision "$settings_revision" --pull "$reviewed_pull"
```

By default the factory reads the public GitHub API anonymously over HTTPS. It checks the PR before and after reading the timeline. Both the summary and the explicit no-issues receipt must come from GitHub App 1144995 and bot 199175422. It resolves the receipt abbreviation through GitHub and compares the full commit to the summary and current head. The scope is limited to a single page of fewer than 100 events, linear commits from the pinned base, no retargeting or force pushes, and one unedited matching receipt within a minute of summary completion. An unsupported format, changed revision, positive finding flag, ambiguous result or failed read stops verification. A null finding count carries no decision on its own.

The v1 security heading may carry the exact suffix “· _Automatically triggered_”. Both forms require the same explicit clean result, report link and pinned footer. A separate code receipt never supplies a security decision. The original pinned code template remains compatible with supervised security verification. Other v1 code receipts require a matching commit abbreviation and completed code state on the full head with both findings flags explicitly false. The verifier checks the receipt structure and ignores the wording of its message and help text. The signed local code capture is still required.

After a linear push, an earlier code receipt counts only as history. Its abbreviation must identify exactly one commit already present in the authenticated PR timeline when the comment appeared. The verifier then requires a new code receipt, clean structured code state and the separate security result for the current head. Unknown, edited, ambiguous and duplicate current code receipts block the decision. [PR #84](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/84) illustrates this ordering.

Marking a draft ready can rerun reviews and update the same summary minutes after the original receipt. If that gap exceeds 60 seconds, use [signed-in review reads](#signed-in-review-reads) throughout the decision. The factory checks up to 32 edits of that exact summary. The first transition from running to completed must occur within 60 seconds of the receipt. All revisions must come from the Connector bot, match the same PR and head, and report no conflicting findings. The latest revision must match the current completed summary. GitHub may timestamp a completed update and the following restart in the same second. The verifier permits that pair only strictly after the first proven completion and before the final update. Both edits must pass the same identity and content checks. Missing, truncated or inconsistent history stops verification.

The decision binds the original completion time, the digest of the edit history and both current comment digests. A changed history requires a fresh decision. No raw edit bodies are stored in the signed record.

A single authenticated, unedited Connector notice asking for an environment can precede a retry. The adapter recognizes the exact setup text only when a later, independently verified receipt covers the current head. A notice by itself, a changed or repeated notice, a later setup failure or an unknown Connector message keeps the decision on hold.

To opt in, replace `--security-artifacts "$private_scan_dir"` with `--hosted-security` on preparation, verification, retention, check planning, publication and the merge gate. Supply only `disposition` under `security` in the preparation input. Keep the local code-review pins, notes and operator signature. The CLI fills the hosted component from GitHub. Check the two evidence links and exact revisions before signing. The signed record contains timestamps, identities and body digests. Private report URLs and comment text stay out of the output.

Keep the signed record privately. Each verification fetches the current records again. If they no longer match, stop and reconcile before signing another decision. Previous check reservations still apply. This source reports the provider's stated outcome without local coverage or exclusion data. Use the local path when those details are necessary. See [ADR-0026](adr/0026-hosted-review-evidence.md).

### Signed-in review reads

For an enrolled public repository, add both flags below to `review-status`, `saved-reviews`, `inspect-hosted-security`, the disposition commands, `plan-review-checks`, `publish-review-check` or `merge-review-gate` to use the signed-in GitHub CLI for public reads.

```sh
factory release inspect-hosted-security --settings "$settings_dir" \
  --revision "$settings_revision" --pull "$reviewed_pull" \
  --read-gh "$reviewed_native_gh" --read-gh-sha256 "$reviewed_gh_digest"
```

Use the absolute path to the reviewed executable and an independently verified SHA-256. The factory stages the binary privately for this invocation. The CLI must already be signed in to github.com under the operator's default home configuration. Use a trusted account and OS credential store. The read path excludes shell credentials, custom configuration overrides and interactive login. A failed read stops the command. Omit both flags for anonymous public reads.

Repository REST reads use GET, including the public repository lookup inside the review App preflight. The summary history lookup uses one fixed read-only GraphQL query over POST. Signed-in mode stops if that lookup fails. It never retries anonymously. App installation verification, token operations and check writes remain on the dedicated App connection. The dedicated App still publishes checks. Recheck the plan digest after switching transports and stop if it differs. If a write response was lost, preserve the reservation and follow the [publication recovery instructions](#publish-one-approved-review-check). See [ADR-0027](adr/0027-signed-in-review-reads.md).

### Sign both local review dispositions

The installation owner can opt in by pinning the public repository identity in `release.github` and a review principal and Ed25519 public key in `release.local_reviews`. Set `principal` to the authorized operator ID and `public_key` to the standard Base64 encoding of the raw public key bytes. Keep the private signing key separate from the factory and its workers.

Prepare an independently verified PR identity file with `scope`, decimal strings `pull_id` and `pull_number`, and exact `base_sha` and `head_sha`. The disposition input JSON has three fields:

| Field | Contents |
| --- | --- |
| `pull` | The same reviewed PR identity object |
| `code` | `version`, `provenance_sha256`, `completion_sha256` and `disposition` |
| `security` | `version`, `manifest_sha256` and `disposition` |

For each `disposition`, record `outcome` as `accepted` or `changes_required` and `notes_sha256` as the digest of the operator's private notes. The notes record how findings, coverage limits, and any exclusions were resolved. Retain the notes with the original artifacts.

```sh
umask 077
factory release prepare-disposition --settings "$settings_dir" --revision "$settings_revision" \
  --pull "$reviewed_pull" --input "$reviewed_input" \
  --code-artifacts "$code_capture" --security-artifacts "$security_capture" > "$private_decision_dir/disposition.json"

# Inspect the statement before signing. Use your separately held Ed25519 key.
openssl pkeyutl -sign -rawin -inkey "$signing_key" \
  -in "$private_decision_dir/disposition.json" -out "$private_decision_dir/disposition.sig"

factory release verify-disposition --settings "$settings_dir" --revision "$settings_revision" \
  --pull "$reviewed_pull" --decision-dir "$private_decision_dir" \
  --code-artifacts "$code_capture" --security-artifacts "$security_capture"
```

The signature covers the exact file bytes. Verification checks the configured signer, repository, PR, base, head and settings revision, then rechecks both artifacts. It reports `both_reviews_accepted` or `hold`. The statement is the authorized operator's record of the two local results. GitHub's protected merge checks and release authorization run separately.

To display the record beside a release proposal, run `retain-disposition` with the same flags as `verify-disposition`. It rechecks the artifacts and retains the latest verified signed statement for that scope and PR head. The console displays the signer, time, and separate outcomes. Keep the original signed statements, notes, and artifacts for audit. The console's saved view checks the signature each time it loads, and the merge gate independently rechecks the underlying artifacts.

### Check the open PR before merge

Use `factory release merge-review-gate` with the same flags as `verify-disposition` for an open, ready PR from a branch in the same public repository. It rechecks the known GitHub repository, active PR rule, protected base tip, PR identity and head ref before and after verifying both local review dispositions. A refusal, unavailable readback, changed settings, stale commit or either signed hold exits nonzero. A positive result covers the two review decisions at the observed revisions. GitHub still checks branch protection, required CI and permissions when an authorized operator merges. The command writes no GitHub status or merge. [GitHub pull request REST API](https://docs.github.com/en/rest/pulls/pulls)

The merge command additionally requires both GitHub results from the
saved App and contexts, with external IDs bound to the same signed
statement. A local signature alone cannot pass the command. Inspect the
read-only status first to identify a missing rule or check. Publish the
checks through the separately authorized flow below.

When the repository has a saved independent reviewer, this command also
requires that account's current approval on the exact PR head. It refuses
self-review, dismissed approval, a later request for changes from that
reviewer, and approval on an earlier commit. A passing result includes the
independent approval receipt. Run the preflight on each PR where this policy
applies. Preview selection checks the PR at the protected tip.

### Preview public review checks

Use `factory release plan-review-checks` with the same flags as `verify-disposition`. Configure two different check names under `release.reviews` for the same dedicated GitHub App. The plan uses the same live PR recheck as the merge review gate. It previews both accepted and held dispositions, and reports which contexts the active branch rules require from that App.

The proposed check bodies contain the check name, exact head, outcome, and a stable reference derived from the signed statement. They omit transcripts, findings, notes, and signer metadata. A successful preview means the plan was computed, so inspect each outcome and rule binding. [GitHub Checks API](https://docs.github.com/en/rest/checks/runs?apiVersion=2026-03-10#create-a-check-run) · [GitHub active branch rules](https://docs.github.com/en/rest/repos/rules?apiVersion=2026-03-10#get-rules-for-a-branch)

### Publish one approved review check

`factory release publish-review-check` takes the same local-evidence flags as `verify-disposition`, plus `--plan-sha256` from the independently reviewed preview, `--role code` or `--role security`, and `--installation` pointing to the reviewed App installation JSON. That JSON pins the numeric App, installation and account IDs. Supply the short-lived, signed App JWT on standard input. Enroll a dedicated App on selected repositories with Checks write and Metadata read. The command downscopes each token to one repository, verifies the granted permissions, and revokes the token afterward.

The command rechecks the open PR and durably reserves a single write for that repository, App, head and check name before sending. Inspect the returned `state` and App cleanup status. An exact independent GitHub readback produces `observed`. A lost response with no matching check yet leaves `unconfirmed`. Repeating that approved command can recover the matching check through readback. It cannot send a second request for the reserved context. Preserve the settings directory with its reservations during recovery.

Local TLS fixtures cover commit-bound visibility, lost responses, blocked extra App permissions and single-attempt recovery. A live trial on disposable repositories and activation as required checks are still separate gates.

## Preflight before creating a branch or draft

Use the same independently reviewed target, omitting `draft_number` and
`draft_id` until a draft exists.

```sh
factory draft-preflight --enrollment "$enrollment" --target "$reviewed_target"
```

The anonymous reader verifies the active public repository’s numeric identity
and enrolled base ref. It checks the candidate branch prefix via the Git refs
API. An existing branch at the intended candidate returns `reconcile`. A
different branch tip, descendant ref, or changed base blocks a fresh attempt.
An empty matching-ref response reports only that the exact ref had no match
in that inventory. It does not establish ruleset, ancestor ref, or write
eligibility.

Before querying Actions settings, the command reads active rulesets for the
enrolled base branch. `base_rulesets` reports whether a pull-request rule was
listed, the highest numeric approval count across those rules, and whether a
status-check rule requires both the enrolled check name and its exact GitHub
App ID. A count of zero means a pull-request rule specified zero. An absent
count with `pull_request_rule: false` means no such rule was listed. An
incomplete or inaccessible inventory reports `unavailable` and omits all three
facts. The Actions inspection continues.

These observations apply to a branch name at read time. Classic protection,
code-owner and team requirements, actor-specific bypass, and the identity of
an eventual reviewer need separate evidence. For the factory's first change
to itself, verify the publisher has no bypass and independently confirm a
human reviewed the exact candidate before observing its protected merge.

If GitHub exposes repository policy, the command records the Actions setting,
default token permissions, review permissions and visible runner inventory.
Disabled Actions, write-capable defaults or a visible self-hosted runner
return `unconfirmed` with the observed reason. The expected check may come
from another app, and individual jobs can select different permissions and
runners. An unreadable policy also leaves the result unconfirmed. Qualifying
the effective workflow requires its actual push and pull request definitions.

Every receipt is observational. Before enabling a publisher, qualify the
actual candidate and base event definitions and their transitive execution,
including reusable workflows, actions, secrets, token overrides, environments,
required-check producers and runner assignments. Confirm those facts through
trusted effective repository and organization access on two disposable targets.
Separate branch and draft writes must use exact durable reconciliation. This
command issues at most eight anonymous GETs within the observer’s existing
transport bounds and cannot authorize either write.

[Active rulesets for a branch](https://docs.github.com/en/rest/repos/rules#get-rules-for-a-branch)
· [GitHub Actions permissions and default tokens](https://docs.github.com/en/rest/actions/permissions)
· [Repository runner inventory](https://docs.github.com/en/rest/actions/self-hosted-runners#list-self-hosted-runners-for-a-repository)
· [Organization runner groups](https://docs.github.com/en/rest/actions/self-hosted-runner-groups)
· [Git references](https://docs.github.com/en/rest/git/refs#list-matching-references)

## Prepare the two disposable Actions targets

The [fixture workflow](../examples/github-draft-fixture/factory-fixture.yml)
is for two independently enrolled disposable public repositories. In each
repository, use the reviewed file as the sole `.github/workflows/factory-fixture.yml`
entry on the protected `main` branch before enrolling the base. Under the
fixture, pushes to `factory-fixture/**` produce `Factory fixture push`, and
open, synchronize and reopen events for pull requests to `main` produce
`Factory fixture draft`. The single job selects its name from the event type,
so a branch push cannot supply the PR check. When the owner marks the same
revision ready for review, the existing PR check remains the event signal.
Its conclusion shows that a workflow ran. The revised fixed step also prints
GitHub's event name, action, run ID, attempt, numeric repository ID and ref
to the hosted job log. Read that log for the exact run and attempt while the
draft is open: `opened` is distinct from `synchronize` and `reopened`. This
metadata does not prove candidate correctness, which comes from the
independent verifier and owner review. The factory's `draft-workflow` receipt
verifies run, job and check identity but does not parse the log action. Retain
the exact job attempt's metadata line beside its workflow receipt before the
hosted log expires; a receipt alone cannot prove the opening action.

The workflow runs a fixed command on the standard `ubuntu-24.04` GitHub-hosted
runner. It requests no token permissions and does not check out a repository,
call an action or a reusable workflow, read secrets, access an environment,
or use candidate-controlled input in the shell. The publisher pins the exact
new workflow digest; an older signed writer rejects these bytes. Before a new
live trial, stop dispatches and drain old publishers. Reconcile every pending
write, and finish or explicitly retire every open draft and repair lineage
while the old base is current. This includes drafts awaiting review, running
corrective builds and verified successors awaiting publication. Quarantine
alone does not resolve an in-flight GitHub write. If work remains active or
uncertain, keep that target and installation on the old base and generation;
use a separately authorized disposable target and installation for the new
trial.

Before advancing either target's base, compare all prior branch and draft
publication journals with independently retained checkpoints from the first
publisher installation. Reconcile every gap while the old base is current.
Matching journal and witness digests alone do not establish continuity after
a coherent restore. If continuity cannot be established, leave that target
unchanged unless the maintainer authorizes and verifies a
[separate disposable trial](#retire-a-disposable-trial-and-reuse-its-repositories).

For this qualification, verify a newly signed build and create a separate
clean installation with its publication journal and witness. Confirm the
installed release identity and journal readiness before moving either target
base; do not switch an existing installation for this trial. After old work
is finished, update protected `main` through its normal review path. Retain
the old enrollment and evidence. Use independent fresh clones with distinct
Git common directories and scopes in the new installation, authorize fresh
enrollments against the new bases, and independently verify new candidates on
fresh branches. Before choosing each name, compare the numeric repository ID
and full branch name against all prior branch and draft publication journals
for that target. Never reuse a reserved name even if its remote ref was
deleted. An old checkpoint cannot cross the base change. No fixture workflow
runs on the factory repository. [Workflow syntax and permissions](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax)
· [Actions event behavior](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows)

### Retire a disposable trial and reuse its repositories

The maintainer may authorize a separate trial under [ADR-0020](adr/0020-retire-disposable-publication-trial.md).
It cannot recover an old reservation or make an old write eligible for a retry.

1. Record both numeric repository IDs, protected base SHAs, complete candidate
   ref and PR inventories, and observed earlier effects. Retain available
   journals, witnesses, and approvals separately. List missing evidence
   explicitly. Stop old publishers, verify their approval windows and any
   potentially issued App tokens have expired or been revoked, and reconcile
   active or uncertain writes and repairs before continuing.
2. For both repositories, choose a new unused prefix under
   `factory-fixture/`. Add an active creation restriction covering the old
   candidate namespace and excluding only the new prefix. Preserve active
   candidate update and deletion restrictions. Record effective rules for
   both an old ref name and a proposed new ref name. Require that creation
   of a retired name is blocked, creation in the new prefix is permitted,
   and the publisher has no bypass. Keep existing refs and PRs intact.
3. Verify the isolated installation, empty journal, and witness. Update
   the fixture workflow through an independently approved PR to protected
   `main`. Recheck the rules, retained refs, workflow bytes, and scoped App
   permissions. Enroll the new exact bases and approve fresh effects with
   new branch names under the trial prefix.
4. Store branch and draft receipts, Actions run and job identities, and
   the exact event and action from the hosted logs. Qualify the new trial
   on its own evidence. If a prerequisite cannot be verified, stop before
   publication and retain the local handoffs.

### Verify the local handoff before either write

Use the operator-reviewed factory checkout for the inspection script and
template. Start with an exact, successful delivery checkout checkpoint and
the previously enrolled target. Compare `base` and `head` in this receipt
with the reviewed `base_sha` and `head_sha` in the same repository's
`draft-preflight` target. That preflight also checks its current remote
base and candidate branch. Use a fresh private directory for each repository.

```sh
(
  set -eu
  state=$(mktemp -d)
  factory restore-check --enrollment "$enrollment" --receipt "$receipt" \
    --manifest "$manifest" --checkpoint "$checkpoint" \
    --candidate-root "$candidate_root" > "$state/handoff.json"

  review='.delivery.receipt.review_input'
  base=$(jq -er "$review.base_revision" "$state/handoff.json")
  head=$(jq -er "$review.candidate_revision" "$state/handoff.json")
  bundle_path=$(jq -er "$review.bundle.relative_path" "$state/handoff.json")
  digest=$(jq -er "$review.bundle.sha256" "$state/handoff.json")
  cp "$candidate_root/$bundle_path" "$state/candidate.bundle"
  hash_line=$(shasum -a 256 "$state/candidate.bundle")
  test "${hash_line%% *}" = "$digest"
  git clone --quiet --bare --template= -- "$state/candidate.bundle" "$state/objects.git"
  python3 -I scripts/check-github-draft-workflow.py --repository "$state/objects.git" \
    --base "$base" --head "$head"
)
```

The offline check reads both exact commit trees, including the directory modes
and the only workflow's path, mode and bytes. It refuses changed, added,
absent, aliased or nonregular workflow entries. It returns `fixture_workflow_bytes_match`,
the base and candidate tree IDs, and the approved file digest. It never calls
GitHub and supplies neither effective configuration evidence nor write authority.
Both repositories may use the same supported Git object format. The
[fixture tests](../tests/test_github_draft_workflow.py) use both SHA-1 and
SHA-256 bundles for coverage. They also exercise changed runner, permissions,
secret, checkout and trigger settings, and invalid tree layouts.
The [installed public-file delivery fixture](delivery-fixture.md#deliver-an-enrolled-public-python-file-through-the-synthetic-route)
can also exercise verified bundle handoff and independent restore in SHA-1
before a GitHub publication trial.

Check both targets' effective settings and inheritance with the repository
owner before dispatch. Confirm Actions is enabled, defaults are read-only,
Actions cannot approve PRs, no self-hosted runner or runner group is eligible,
and no added or centrally imposed automation, service hook or deployment can
execute candidate code or receive disposable writes. Review repository,
organization and inherited secret and environment access. Confirm the
publisher's scoped App permissions, absent bypass, and an independently
protected base. Keep any setting that cannot be independently confirmed
unqualified. On the protected branch, pin the PR check name to the observed
GitHub Actions App ID, keep it unique across workflows, and retain the
separate human approval rule. A similarly named check or a matching App ID
alone cannot establish a specific workflow or event. [Protected checks and expected sources](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches)

## Publish the reviewed candidate branch

Use `factory branch-create` after the verified local handoff and the target
policy review. Choose a fresh name under `factory-fixture/`. GitHub must allow
creation and restrict updates and deletion for that name, with the publisher
outside the bypass list. Keep control of both refs during the operation.

Before preparing a push approval, run the read-only preflight from the installed CLI with the proposed intent and its independently reviewed digest:

```sh
factory branch-preflight --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" --candidate-root "$candidate_root" \
  --intent "$reviewed_intent" --intent-sha256 "$intent_sha256" --installation "$app_installation"
```

The preflight restores the exact handoff and reports its evidence digest, object format and proposed target. It checks the current public base, workflow, candidate namespace and protective rules using the same verifier as branch creation. The App fields identify the reviewed installation. Verify effective permissions and bypass separately before approving a write.

After a factory push, inspect the original approval and the file saved
from `branch-create`. Use their independently retained digests. This mode
performs public reads and checks the installed journal. It never asks the
App for a token, reserves an attempt or sends a write.

```sh
factory branch-preflight --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" --candidate-root "$candidate_root" \
  --intent "$reviewed_intent" --intent-sha256 "$intent_sha256" --installation "$app_installation" \
  --staged-by factory --push-approval "$push_approval" --push-approval-sha256 "$push_approval_sha256" \
  --push-receipt branch-creation.json --push-receipt-sha256 "$push_receipt_sha256" \
  --read-gh "$reviewed_gh" --read-gh-sha256 "$gh_sha256"
```

For a branch staged independently by the operator, use `--staged-by operator`
and omit all four push file options. This path refuses a recorded factory
push. Either mode refuses an existing draft reservation. Use
`draft-feedback` with the original draft intent to recover a prior attempt.
Both preflight modes support the reviewed GitHub CLI for signed-in reads.
Omitting both reader flags uses the anonymous quota.

Inspect the exact base and head in `branch` and the separate `push_token`
status. If the revocation reply was lost, wait for the recorded token
expiry and rerun the inspection. An expired approval alone says nothing
about token cleanup. A lost Git acknowledgment still requires reconciliation
even if the public ref matches. The checks rely on the independently
retained receipt and installation journal. They cannot establish external
custody of the ref.

Only `review_fresh_draft_approval` directs the operator to consider a new
draft approval. Review the current rules and App permissions again. Use
a new draft deadline and separate approval. Inspection leaves the original
deadline unchanged and grants no authority.

Check the anonymous GitHub REST quota before issuing a short write approval.
From the publication host, use an unauthenticated `GET /rate_limit` and
inspect `resources.core.remaining` and `resources.core.reset`. The publisher
uses anonymous reads for independent public target verification even when
the write uses an App installation token. Leave time and quota for the
publisher's checks and the workflow receipt. If a read limit interrupts
publication, the branch command includes GitHub's reset time when the API
provides a usable value. Inspect the durable journal and reconcile the exact
branch before deciding whether a fresh approval is needed.

The pinned `5c0e68a` publisher used the following anonymous request counts
in successful local TLS fixtures. Extra pagination, incomplete observations
and other clients sharing the host's quota can increase the budget.

| Operation | Anonymous requests per repository |
| --- | ---: |
| Create the candidate branch, including public ref readback | 27 |
| Reconcile a matching branch in a separate command | 4 |
| Read the push workflow receipt | 5 |
| Create the draft, including public PR readback | 26 |
| Read the PR workflow receipt | 5 for a check on the candidate head, 7 for a check on a generated merge commit |

With a shared 60-request window, two branch creations and both push
workflow receipts need at least 64 requests in this rehearsal. Two draft
creations and both PR workflow receipts need at least 62. Schedule
publication and receipt collection across quota windows, check the quota
before asking for write approval, and keep the draft PRs open until both PR
receipts are captured. A successful branch creation already includes
independent public ref readback. Reconcile separately when the effect or
token cleanup is uncertain.

App scope checks, public readback and post-mint checks retain the latest usable retry time even when a later response omits the deadline. A rate-limited post-mint recheck produces a structured receipt on stdout and a nonzero exit. Check the revocation status separately. If stdout is closed, stderr reports the lost receipt. Use the deadline for read-only reconciliation. Never replay the write automatically.

Prepare the same intent and approval fields described in the [draft
procedure below](#create-one-draft-from-an-operator-staged-candidate). For the
branch approval add `"effect": "push"` before reviewing and pinning its exact
bytes. Use a short-lived App JWT. The factory requests a token limited to
Contents write on the selected repository.

```sh
sign_app_jwt | factory branch-create --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" --candidate-root "$candidate_root" \
  --intent "$reviewed_intent" --approval "$push_approval" --approval-sha256 "$push_approval_sha256" \
  --app-jwt-stdin > branch-creation.json
```

The CLI restores the reviewed Git bundle into a temporary bare repository.
It checks that the candidate directly descends from the enrolled base and
changes only the reviewed regular file. It verifies the public base workflow,
checks the Git object format against GitHub, and checks that the branch has
never been used for a PR. It reserves the push and sends the exact commit to
one ref with a Git lease requiring that ref to be absent. The receipt records
the Git acknowledgment, App token revocation and independent public ref
observation. [Git push leases](https://git-scm.com/docs/git-push)

On a lost response, retain the original approval, intent and journal. Repeat
the same command without the signer and `--app-jwt-stdin` to inspect the
refs while the enrollment is current. If it has expired or the local handoff
store is unavailable, use the standalone public observer with the original
enrollment, intent, approval and approval digest.

```sh
factory branch-reconcile --enrollment "$enrollment" --intent "$reviewed_intent" \
  --approval "$push_approval" --approval-sha256 "$push_approval_sha256"
```

The readback never resends the push.
A matching head can be observed even if Git's response was lost or another
actor created the same ref. Verify the original token's revocation or expiry
and reconcile the branch before approving the draft. Use a separate draft
approval file with `"effect": "draft"`. An older approval without an effect
field is valid only for the draft step.

The push and draft have separate approval windows of at most five minutes.
After reconciling the push, prepare a draft intent with the same enrollment,
repository, base, and candidate refs and revisions. Set a current deadline
inside the enrollment and the new draft approval window, and use a fresh
marker. Review and pin the new intent bytes before any draft attempt is
reserved. Preserve the original push intent, approval and digests for branch
readback and the separate draft files for draft readback.

## Create one draft from an operator-staged candidate

Use `factory draft-create` in a fresh installation made with a release that
includes the draft publisher. The installer creates the publication journal
and its witness. An earlier installation can still run ordinary local
delivery after upgrading. Its existing state lacks the publication journal
needed to dispatch a draft. Use the [branch publisher](#publish-the-reviewed-candidate-branch)
or stage the exact reviewed candidate in the same public repository under
`factory-fixture/**`. Follow the
[local handoff and target checks above](#verify-the-local-handoff-before-either-write)
before staging it. Keep the protected base on `main`, with an approval
requirement and an up-to-date `Factory fixture draft` check from GitHub
Actions. Use the exact reporter App ID `15368` for this profile.

The operator reviews the effective push and pull request policy, any
inherited automation, credentials, runner eligibility and required checks.
Require active rules that prevent updates and deletion of the staged head,
including fetch-and-merge updates. Confirm the rulesets give the publisher no
bypass. The owner is responsible for ensuring no other actor can move or
delete either ref, remove the rules or use a bypass from approval through
readback. GitHub's create endpoint takes branch names. If the target cannot
provide those controls, keep the verified bundle for local handoff.
[Active branch rules](https://docs.github.com/en/rest/repos/rules#get-rules-for-a-branch)
· [Create a GitHub pull request](https://docs.github.com/en/rest/pulls/pulls#create-a-pull-request)

Prepare the [draft intent](#read-back-a-previously-requested-draft) and an
independent approval file. The intent pins the branch names, candidate and
base SHAs, repository ID, expected check, App bot ID and marker. The approval
pins the precise handoff, App installation and original intent bytes. Record
these values from the installed enrollment receipt and the output from
`restore-check` above.

| Approval field | Source |
| --- | --- |
| `schema_version` | `1` |
| `installation_id`, `namespace_id` | The enrollment receipt |
| `enrollment_run` | An object with the receipt's `workflow_id` and `run_id` |
| `run`, `handoff_evidence_sha256` | The confirmed admission's `run` and `artifact.sha256` |
| `intent_sha256` | SHA-256 of the exact intent file |
| `app_installation` | The reviewed App ID, installation ID and account ID, using the [scope check file shape](github-app-setup.md#record-the-exact-identities) |
| `approved_at`, `expires_at` | UTC timestamps with a window of at most five minutes, covering the intent target deadline |
| `effective_actions_reviewed`, `no_publisher_bypass`, `exclusive_ref_custody` | Set each to `true` only after checking the corresponding condition |

Record the SHA-256 of the reviewed approval file through the operator's
approval process. Keep both files under owner control. Pipe a short-lived
signed App JWT from the trusted signer described in the
[App setup runbook](github-app-setup.md#run-the-credential-scope-check).
Use the reviewed value of `approval_sha256` when you run the command.

```sh
sign_app_jwt | factory draft-create --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" --candidate-root "$candidate_root" \
  --intent "$reviewed_intent" --approval "$reviewed_approval" \
  --approval-sha256 "$approval_sha256" --app-jwt-stdin > draft-creation.json
```

The factory rereads the exact handoff, then checks the current repository
identity, protected base, staged candidate and existing pull requests. It
reads the active base and head rules, including the head's update and
deletion restrictions. It reads both exact commit trees from GitHub and
compares the sole workflow with the reviewed bytes. It verifies the App and
its bot and refuses broader repository permissions on the installation.
It checks a token limited to one repository and Pull requests write, then
rereads the mutable target details before reserving the attempt. It records the attempt in the installation's
private publication journal before sending one draft creation request. It then
requests token revocation and reads the draft back from public GitHub.
The factory formats the title and body from the approved intent.

Read the command's `state`, `dispatch_status`, `app_scope` and
`reconciliation` together. `draft_observed` confirms the exact open draft
at readback. It is separate from Actions checks and human approval.
When GitHub's creation response supplies both IDs, the receipt also records
them as decimal strings in `response_draft`. These unverified lookup hints
are available even if public readback is inconclusive. Use
`reconciliation.observed_draft` for IDs confirmed by independent readback.
`reserved` or `attempted` means the original attempt now owns that
repository and head branch, including if the response was lost or the
request was refused. With the enrollment still active, the original command
without the signer pipe and `--app-jwt-stdin` can read back the reserved
attempt. Inspect its `reconciliation.state` for the observed draft. Use
`draft-reconcile` below when the enrollment has expired. When an issued
token's revocation stays unconfirmed, use the recorded expiration and the
credential recovery instructions before considering another publication.

The reservation key is the numeric repository ID and full head branch name.
Changing the marker, candidate, owner approval or enrollment does not free
that key. Retain the operator files and the installation's
`draft-publication.json` journal and `draft-publication.sha256` digest witness.
If both files were restored from an older backup, establish their continuity
against an independently retained checkpoint before enabling writes.
Retain these files if you switch back to an older factory release. [Recovery set](postgres-recovery.md#keep-a-complete-recovery-set)

Local TLS tests exercise draft creation and reconciliation with synthetic
credentials. The [live trial](#live-two-repository-publication-trial) exercised
App publication and the human review handoff on both disposable repositories.

## Read the two actual workflow receipts

After a push or PR has run, use `factory draft-workflow` to verify which
Actions run, attempt, job and check supplied the result. Read the workflow ID
from its GitHub Actions API record. Record the run ID and attempt for the event
you expect. Use the same enrollment and exact candidate branch and SHA you
reviewed for publication. For the PR event, include its numeric PR ID and
number, both repository IDs, base and head in the target.

Create a local workflow-run JSON file for each event. For example, a PR record
for the disposable fixture has the following shape. Replace the example IDs
with the values from your target repository.

```json
{
  "workflow_id": "123456",
  "workflow_path": ".github/workflows/factory-fixture.yml",
  "event": "pull_request",
  "run_id": "234567",
  "run_attempt": 1,
  "runner_label": "ubuntu-24.04"
}
```

In the push record set `event` to `push` and supply the branch run's ID and
attempt. In the two target files set `check_name` to `Factory fixture push`
and `Factory fixture draft` respectively. Pin the expected GitHub Actions App
ID in both. Run the two observations separately.

```sh
factory draft-workflow --enrollment "$enrollment" --target "$push_target" \
  --workflow-run "$push_run" > push-receipt.json
factory draft-workflow --enrollment "$enrollment" --target "$draft_target" \
  --workflow-run "$pr_run" > pr-receipt.json
```

For one report while the disposable PR is still a draft, combine the
two reviewed workflow inputs. Keep the original draft intent and use a
target carrying both retained PR IDs and the current observation deadline.

```sh
jq -n --slurpfile push "$push_run" --slurpfile pr "$pr_run" \
  '{push: $push[0], pull_request: $pr[0]}' > workflow-pair.json
```

Review the event, run ID, attempt, workflow and runner for each entry. Pin
the reviewed bytes independently before reading the report.

```sh
factory draft-feedback --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" --candidate-root "$candidate_root" \
  --intent "$reviewed_intent" --intent-sha256 "$intent_sha256" --target "$draft_target" \
  --workflow-pair workflow-pair.json --workflow-pair-sha256 "$pair_sha256" \
  --read-gh "$reviewed_gh" --read-gh-sha256 "$gh_sha256"
```

This option includes reviews. After the original draft is confirmed,
compare `workflows.push.run.head_sha` with
`workflows.pull_request.run.head_sha`. GitHub can test a generated merge
commit for the PR. The observer verifies the tested revision against the
open PR before and after reading current checks. Reviews remain tied to
the candidate. A cancelled or stale check does not erase a confirmed
change request. A historical workflow receipt never substitutes for a current check.
Missing or changed evidence requires inspection, even if both earlier runs
passed.

When a workflow was pending, check the latest draft observation before
waiting. A failed, stale or cancelled check, a deployment hold, or a review
that needs attention can change the next step. A first check can still appear
while the PR workflow is pending and the deadline is open. Inspect a
missing PR check if it disappeared, only the push is pending, or the
deadline has elapsed. These instructions never authorize a retry or a merge.

`workflows.base_rulesets` reports visible approval and check requirements.
It cannot establish classic protection, bypass rights or which approvals
GitHub counts. Confirm remaining requirements in GitHub before any separate
merge. Neither observation nor merge authorizes a release or task closure.

Check the `state` in each receipt. Only `success` means that the workflow,
the selected job and its check all succeeded. The command also returns receipts
for pending, failed and inconclusive observations. The factory reads the
run from the public GitHub API, selects the uniquely named job in the specified
attempt, verifies its check and producer, and confirms the run again. A PR event
needs an exact association in the run and check. The factory also reads the PR
directly before and after the job and check queries. It requires the PR to stay
open at the reviewed base and head. A check attributed to a generated merge
commit must also match the merge SHA reported by that PR.
Missing evidence, a superseded attempt or a different check producer prevents
success. A skipped job is inconclusive even when the overall workflow passed.
If GitHub rate-limits the read, the receipt stays unconfirmed. It includes
`retry_at` when GitHub reports a usable reset or retry time. Retry only the read for the same run, attempt and candidate after that deadline.

For the two-repository qualification, capture both successful receipts for
each candidate while its draft is open, before handing it to a human to mark
ready and merge. Keep the exact observation inputs with the receipts so the
reviewer can trace each check to the event and attempt that produced it.

These receipts record GitHub's reported event, job and runner metadata at
readback. Use `draft-observe` to check the current draft and refs. Keep the
separate base-and-candidate workflow inspection, runner eligibility review,
independent candidate verification and protected human approval.

On December 7, 2026 UTC, the observer matched an existing public pull request,
workflow attempt 1, hosted job and check in seven anonymous reads after the
quota reset. The observation exercised live receipt parsing and PR readback.
The factory App's branch and draft write evidence is recorded below.
[GitHub CLI PR](https://github.com/cli/cli/pull/15276) ·
[Observed job](https://github.com/cli/cli/actions/runs/47705010384/job/146257430617)

[Workflow runs](https://docs.github.com/en/rest/actions/workflow-runs)
· [Jobs in an exact run attempt](https://docs.github.com/en/rest/actions/workflow-jobs#list-jobs-for-a-workflow-run-attempt)
· [GitHub check runs](https://docs.github.com/en/rest/checks/runs)

## December 9 two-repository publication trial

The fresh macOS arm64 installation used the factory at
`5c68fdc896fc0a83d05cc57e9df893f4858afbaab1722cf9f7df3bdd404c0582`.
The operator verified its archive and attestations from the
[hosted build](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/48336686738).
The trial followed [ADR-0020](adr/0020-retire-disposable-publication-trial.md)
on the original two disposable repositories. The [public evidence record](evidence/2026-12-09-publication-trial.json)
retains the cutover ref snapshots, corroborated historical PR inventory,
effective rules, later historical approval and token expiry, and scoped App
permissions. The pre-cutover record proves per-repository issuer and token
scope for both targets. The complete pre-cutover installation inventory
remains unverified. The protected fixture-workflow updates went through
human review and merge before either candidate was enrolled. [Test-a setup PR](https://github.com/joel-n6/factory-publish-test-a/pull/3)
· [Test-b setup PR](https://github.com/joel-n6/factory-publish-test-b/pull/3)

| Target | Protected enrollment base | Verified candidate | Workflow evidence |
| --- | --- | --- | --- |
| [Test-a draft #4](https://github.com/joel-n6/factory-publish-test-a/pull/4) | `eedc6a4d5d98a85047798f276eb72fc647814eaa` | `8e81837592d5e9c5102025d4341fb8522d963390` | [Push](https://github.com/joel-n6/factory-publish-test-a/actions/runs/48422953842) · [PR opened](https://github.com/joel-n6/factory-publish-test-a/actions/runs/48428775490) |
| [Test-b draft #4](https://github.com/joel-n6/factory-publish-test-b/pull/4) | `9722b1d68e8e226b1d6ecd4dc6c6a4c7309a62b1` | `7fca02cba5c073c10438d85c475847dcb1233fcf` | [Push](https://github.com/joel-n6/factory-publish-test-b/actions/runs/48422980813) · [PR opened](https://github.com/joel-n6/factory-publish-test-b/actions/runs/48428804886) |

Both synthetic model runs passed eight isolated checks. The operator approved
the exact local handoffs and restored both from a separate copy of Temporal's
database before approving the GitHub writes. The scoped App created two
immutable candidate branches and two drafts. The factory independently read
back each effect, recorded token revocation, and retained the two push and
two draft reservations in the fresh journal with its digest witness.
The public evidence record includes the witness digest and a redacted
projection of the four reservation identities and observed effects.

All four workflow receipts returned success from `factory draft-workflow`
for the pinned run and attempt. Read-only retries after the public API
quota reset recovered the previously unconfirmed receipts. The evidence
record retains all four exact hosted event lines, job and check IDs, and run
attempts. The hosted PR job logs reported `pull_request: opened`. Authenticated GitHub readback
confirmed both PRs were open drafts before and after their checks, with no
readiness transitions in either timeline. Both protected bases stayed at the
setup merge commits. A later cold restore followed by `draft-feedback --reviews`
returned `check_succeeded` and `no_exact_review` on both drafts.

This record ends with both PRs in draft. The [subsequent protected reviews and merges](#live-two-repository-publication-trial) used the same heads. The [later correction trial](#live-corrective-publication) used a separate enrollment. Continuity of the original journal remains unverified.

## Live two-repository publication trial

On December 7, 2026, the dedicated trial App pushed the reviewed candidate and
opened draft PR #1 in each disposable repository. A GitHub API readback matched
each candidate to both successful Actions events and confirmed the trial App
was the actor and triggering actor for all four runs.

| Repository and PR | Exact candidate | Successful Actions runs |
| --- | --- | --- |
| [test-a #1](https://github.com/joel-n6/factory-publish-test-a/pull/1) | `febaf7fd42c8536266d09a29dc1852d614af3d5c` | [Push](https://github.com/joel-n6/factory-publish-test-a/actions/runs/47877338535), [PR](https://github.com/joel-n6/factory-publish-test-a/actions/runs/47895631533) |
| [test-b #1](https://github.com/joel-n6/factory-publish-test-b/pull/1) | `cd09ec1aea29f971eec235b7fdc89bb92ff632e5` | [Push](https://github.com/joel-n6/factory-publish-test-b/actions/runs/47883772806), [PR](https://github.com/joel-n6/factory-publish-test-b/actions/runs/47895792733) |

GitHub recorded the repository owner marking each draft ready, approving the
exact candidate commit, and merging it into `main`. The Factory at protected
revision `5c0e68a` also confirmed both push runs with `draft-workflow`. Each
receipt linked the candidate SHA, exact run attempt, hosted runner and
GitHub Actions check in five public API reads, using retrospective
observation inputs. The push receipts and input checksums were retained
locally. [test-a push job](https://github.com/joel-n6/factory-publish-test-a/actions/runs/47877338535/job/146832462047) ·
[test-b push job](https://github.com/joel-n6/factory-publish-test-b/actions/runs/47883772806/job/146855210115)

The PR workflow evidence comes from GitHub's historical records. Capture
the Factory's separate `pull_request` receipt while an eligible PR is open.
Both historical Actions run responses omitted their PR associations when
rechecked after merge. An exact head, App actor, and successful result
still require GitHub's explicit PR association for the Factory receipt.

On December 11, 2026, `draft-workflow` built from protected revision `65e52a3`
captured both receipts for draft PR #4 in each repository while the drafts were
open. All four receipts report `success` for attempt 1.

| Repository and draft | Exact candidate | Successful receipts |
| --- | --- | --- |
| [test-a #4](https://github.com/joel-n6/factory-publish-test-a/pull/4) | `8e81837592d5e9c5102025d4341fb8522d963390` | [Push](https://github.com/joel-n6/factory-publish-test-a/actions/runs/48422953842/job/148728872187), [PR](https://github.com/joel-n6/factory-publish-test-a/actions/runs/48428775490/job/148749404706) |
| [test-b #4](https://github.com/joel-n6/factory-publish-test-b/pull/4) | `7fca02cba5c073c10438d85c475847dcb1233fcf` | [Push](https://github.com/joel-n6/factory-publish-test-b/actions/runs/48422980813/job/148728970383), [PR](https://github.com/joel-n6/factory-publish-test-b/actions/runs/48428804886/job/148749509265) |

The observation inputs were created for this read because the original
publication enrollments were not located. The receipts and input checksums are
retained locally. The operator then reviewed and merged the same heads.
GitHub's timeline records the following transitions on December 12, 2026 UTC
(December 11 Pacific).

| PR | Ready UTC | Owner approval on the head above | Protected main at readback |
| --- | --- | --- | --- |
| test-a #4 | 05:34:57 | [05:40:13](https://github.com/joel-n6/factory-publish-test-a/pull/4#pullrequestreview-6311070999) | [05:40:39 · 216dd3a](https://github.com/joel-n6/factory-publish-test-a/commit/216dd3abdb40d6b3cf11d1ab0f5b62c03f068622) |
| test-b #4 | 05:34:59 | [05:43:38](https://github.com/joel-n6/factory-publish-test-b/pull/4#pullrequestreview-6311092508) | [05:43:46 · 72ce3c1](https://github.com/joel-n6/factory-publish-test-b/commit/72ce3c188d04ade9abf997b751883f9d1043bede) |

Both heads came from the trial App. The repository owner approved the exact
commits and merged both PRs. The observed rulesets (28679245 and 28679264)
required one approval, stale review dismissal, last-push approval, resolved
threads and an up-to-date `Factory fixture draft` check from App 15368.
This joins both event receipts to human review and merge for each #4. It
does not reconstruct missing historical enrollments or prove autonomous
merge authority.

Lost-response reconciliation remains covered by the local TLS fixture.

A local follow-up used the factory binaries from protected revision
`5c0e68a` to admit a prepared task at each disposable repository's
post-merge base. The runs entered `WAITING_PLAN` on separate queues.
The owner socket for each run refused the other repository's manifest and
run ID. Both runs were cancelled at that gate with zero upstream requests
and no candidate bundle or publication effect.

## Live corrective publication

On December 12, 2026 (Pacific), the installed macOS arm64 factory from
[build b143dcf](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/49007938686)
observed a [request for changes](https://github.com/joel-n6/factory-publish-test-a/pull/5#pullrequestreview-6316212527)
on test-a #5 at `7c3e216abc0bc07752b25f97b2415f8acf350108`.
The second and final build used a synthetic model response. An isolated
verifier passed the change to use a named minutes-per-hour constant.
The owner separately approved the local bundle, branch and draft.
An independent restore verified the commit chain and the one-file diff.

The draft publisher opened [test-a #6](https://github.com/joel-n6/factory-publish-test-a/pull/6) on a fresh branch at
`ddaf65fcb46166f75915c93aa8ce5dc065256dba`. The original branch was unchanged.
The factory recorded both successful GitHub Actions events on that commit
before the PR was marked ready.

| Evidence | Result |
| --- | --- |
| [Push](https://github.com/joel-n6/factory-publish-test-a/actions/runs/49046136129) | Attempt 1 passed |
| [Pull request](https://github.com/joel-n6/factory-publish-test-a/actions/runs/49046596471) | Attempt 1 passed |
| [Human review](https://github.com/joel-n6/factory-publish-test-a/pull/6#pullrequestreview-6316802898) | Approved the corrected commit |
| [Protected merge](https://github.com/joel-n6/factory-publish-test-a/commit/8a0ff929e3ea79293f0f9c0c422532d93963afa9) | Both parents and the reviewed tree matched |

GitHub also marked #5 merged because its commit was an ancestor of #6.
Only #6 received approval for the corrected change. This trial exercised
live GitHub publication and human review with a synthetic builder. The
lost-response case remains a local TLS test.

## Read back a previously requested draft

Use `factory draft-reconcile` when a draft outcome is uncertain. Use
[`branch-reconcile`](#publish-the-reviewed-candidate-branch) to read back
the original branch push.
Before any dispatch, retain the independently reviewed intent and record the
SHA-256 of its file bytes. The intent wraps the same `target` described above,
with both draft IDs omitted. It supplies `schema_version: 1`, the App bot's
numeric user ID as the decimal string `app_bot_id`, and a unique,
precommitted 64-character lowercase
hexadecimal `marker`. For a verified post-draft successor, the independently
approved branch and draft intents also carry `repair_parent_sha` from the
successor’s review. The draft preflight verifies the exact chain from
the enrolled base through the original published candidate to the successor
and checks the fixture workflow at all three commits.
GitHub's numeric App bot user ID is distinct from an
App's ID or installation ID. The draft body must have the exact marker once on
its own line in this form.

```text
<!-- factory-draft-intent: <precommitted-marker> -->
```

If the creation receipt has `response_draft`, use its `number` and `id` as
separate lookup arguments. Both commands below use the original draft intent
file and checksum for public readback only.
If the response is missing, omit the two lookup arguments. The reconciler
uses one bounded head-filtered inventory across all PR states and reads the
sole result by number. It checks the exact returned number and ID, repository
IDs, head and base refs and revisions, numeric bot identity and marker. It
checks both current Git refs and rereads the PR. Each result is a point-in-time
observation. A full or continued listing, no match, inaccessible data, or
conflicting evidence keeps the effect unresolved. A confirmed ready, closed
or merged pull request blocks draft continuation.

```sh
factory draft-reconcile --enrollment "$enrollment" --intent "$reviewed_intent" \
  --intent-sha256 "$reviewed_intent_sha256"

factory draft-reconcile --enrollment "$enrollment" --intent "$reviewed_intent" \
  --intent-sha256 "$reviewed_intent_sha256" \
  --draft-number "$returned_pr_number" --draft-id "$returned_pr_id"
```

Both paths return the same `intent_binding_sha256`. An exact open draft
reports `draft_observed`. The `observed_draft` field contains IDs read back
from GitHub after a complete match. An exact match takes five anonymous GETs
with retained IDs or six with head discovery. The output omits the remote
body and marker. Anonymous visibility limits the readback to public data,
including after the original deadline.

### When the branch is visible and the draft is uncertain

After a lost response, read `state` and `reason` first. A complete PR list
can return zero or multiple entries, or a numbered PR can return 404. In
those cases `branch_observation` reports the base and head independently.
The factory reads each exact ref and confirms the repository's numeric ID
and full name again before returning either observation.

| Ref state | What GitHub returned |
| --- | --- |
| `matches_intent` | The named branch pointed to the approved commit. The receipt includes its SHA. |
| `differs_from_intent` | The named branch pointed to a different commit. The receipt includes the observed SHA. |
| `not_observed` | The exact ref returned 404. Whether the branch ever existed remains unknown. |
| `unconfirmed` | Access, transport, or ref identity prevented a reliable reading. See the ref's `reason`. |

For example, `no_draft_observed` with a head that `matches_intent` means
the PR list was empty and a later ref read found the candidate on the branch.
Keep the original intent pending and inspect the publication records before
deciding what happened. Different refs can move between reads. If the final
repository check fails, the receipt reports the repository failure and omits
both ref observations. An incomplete PR inventory also leaves the branch
observations unset. The longest path uses seven GETs within the same
15-second window when a discovered PR disappears on the final read.

The bot author, editable body marker and current refs correlate the draft
as observed. The readback cannot establish the installation or credential,
recover the original body, or identify which attempt sent a request. It
cannot establish dispatch or clear an uncertain write for retry.
[GitHub list, get and update pull requests](https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10)

For a future live qualification, enroll two disposable targets and verify the
App installation on each. Independently verify the effective push and PR
workflows and runner, token, secret and required-check policies before either
write. Ordinary anonymous readback requires no App credential or organization
administration. [GitHub App setup and scope check](github-app-setup.md)
