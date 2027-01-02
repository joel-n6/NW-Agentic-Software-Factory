# Unattended Factory Operation

[GitHub milestone](https://github.com/joel-n6/NW-Agentic-Software-Factory/milestone/3) · Next engineering priority · Planned

An owner should be able to authorize a small class of work once, submit a qualifying issue, and come back to a merged PR and a readable account of what happened. A person who wants the final say should be able to choose exactly where the run pauses.

### Delivery order

1. **Establish the boundary.** [#63](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/63) records the interventions behind [PR #62](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/62) and specifies the policy. Count human work in chat, GitHub, the console, macOS and the terminal. Report missing observations as unknown. Decide delegated review authority before enabling automatic decisions.
2. **Build two parts in parallel.** [#64](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/64) adds the Settings editor and a read-only preview. [#65](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/65) proves the service can act after a reboot with no person present. Start with a synthetic credential and a disposable Mac. Keep all external writes off during preview.
3. **Connect the existing workflow.** [#66](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/66) takes a trusted issue to a reviewed PR. [#67](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/67) verifies evidence and performs protected merge. [#68](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/68) adds exception handling and the report. Develop these independently against recorded inputs, then run together on an existing disposable repository. Compare proposed decisions with supervised outcomes before granting any automatic write.
4. **Qualify on the factory.** [#69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69) first exercises faults on disposable fixtures. After explicit enablement, use one real, low-risk factory issue with objective acceptance criteria. Publish the evidence before expanding eligibility. Keep downstream adoption subject to F27.

### Settings → Human involvement

Extend the release and review settings in [#8](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/8). Select installation defaults or a repository override. Start with **Supervised**, **Review before merge**, or **Scoped unattended**, then edit individual rows. Every row shows the effective choice, its source, who can respond and why a stronger rule is locked. Provide **Ask**, **Automatic** and **Block**. Disable automatic wherever it cannot be honored.

| Stage | Example scoped unattended behavior | What interrupts the run |
| --- | --- | --- |
| Intake and plan | Accept work explicitly queued by a trusted actor for an enrolled repository | Missing criteria, changed issue, unknown risk or scope expansion |
| Model use and repair | Reserve within Funding & Budget and honor the attempt limit | Unknown cost, exhausted allowance or need for a broader grant |
| Verify and hand off | Run isolated tests and retain the exact candidate | Missing required evidence, disputed result or unexpected files |
| Push, open draft, request reviews and mark ready | Reconcile each authorized transition separately | Unexpected ref, destination or permissions |
| Decide reviews and merge | Require independently verified acceptance, both Codex reviews, policy and four CI checks | Findings, stale evidence, human requirement or changed target |
| Build and attest | Allow a separately enabled verified build | Untrusted workflow or identity change |
| Release, deploy and roll back | Block by default and retain separate authority | No implicit permission from merge or build |

For example, a maintainer can automate documentation edits in a designated directory, ask before merging source changes and block workflow edits. Check the actual changed files as well as the issue. Changes to authority, signing, credentials, CI or funding need separate owner review. A public issue, model output or repository file cannot authorize execution.

Before saving, preview a real or sample issue. Show expected pauses, remaining budget, maximum new spend, allowed writes and the exact rule behind each decision. Require an authorized change under the current policy and retain a revision history. A repository can narrow an installation grant. It cannot raise the ceiling. A running job cannot use new permissions without fresh admission.

#### Local handoff in the percentage trial

[ADR-0038](adr/0038-service-handoff.md) defines an optional `local_handoff`
field on both the signed trial repair policy and the delivery repair grant.
The two copies must match. Omitting the field keeps owner review. Version 1
accepts `original_only` or `original_and_corrected` for the exact
[percentage task](../internal/contracts/repair_trial.go) on the synthetic
route. Changing or removing the option requires the policy editor's approval
and a new enrollment for any changed grant.

**Automatic** permits evaluation up to that limit. **Ask** keeps the owner
decision and **Block** holds. A second build alone does not prove a
delegated correction. Each correction, GitHub write and review still has
its own requirements.

The [policy evaluator](../internal/providerconfig/repair_scope.go),
[decision contract](../internal/contracts/local_handoff.go) and
[private record](../internal/evidence/local_handoff.go) have offline tests.
The record binds the pending review to its original workflow deadline.
Restoring it after expiry verifies a past signature. It cannot extend the
decision window or establish that the workflow accepted the decision.

**Keep the field absent on installed systems.** The review service still
needs to verify the candidate independently, sign the decision and submit
it through the controller. A local decision grants no GitHub access.

The [disposable Temporal test](../test/integration/service_handoff_test.go)
runs the admission and delivery workflows in both SHA-1 and SHA-256 Git
repositories. It uses synthetic candidate receipts and a temporary signing
key. It exercises both decision orders. The first
valid decision wins. A retry of that decision returns the same result.
The test also replays cancellation during readback, a denied write and a
lost write reply. To repeat the test after [fixture setup](fixture.md), run
`go test -tags integration -race -count=3 -run '^TestServiceHandoff$' ./test/integration`.

The [installed worker](../internal/control/local_handoff.go) checks the
admitted child and the retained service record. Before writing fresh
evidence it verifies the bundle and rechecks the current policy under the
settings lock. After revocation the worker may recover an identical
existing record. A confirmed denial with no record fails the handoff.
An uncertain result stays pending reconciliation.

The workflow test uses a fixture worker. Settings, evidence recovery and
service attribution have separate tests. The installed worker still needs
a complete trial and a cold restore of both service-approved bundles.
The existing delegated repair drill uses the owner's approval for both.

### What happens when work stops

Retry transient failures within bounds using authenticated reads and durable workflow state. Reconcile a lost response before repeating a charge, push, check or merge. If a decision is necessary, notify once and show a single console item with the reason, evidence, permitted actions and cost. Keep it visible until resolved. An expired execution grant pauses execution. Silence never approves anything.

Pause or revoke automation from Settings. Stop new side effects, reconcile in-flight operations, restore supervised behavior and preserve prior evidence. Resuming requires a fresh check of authority, revisions, budget and review state. Never discard spent funds, erase prior decisions or undo a merge automatically.

### Qualification record

Record initial setup separately. Start the unattended measurement when an eligible issue enters the queue and end after verifying the protected merge and report. Record the issue revision, policy version, PR and merge identifiers, check sources and results, tests run or skipped, cost reserved and charged, elapsed time, retries and every human action. Lead the report with failures and omissions. Link to the complete diff and CI evidence.

A clean run needs **zero** approval clicks, personal signatures, password prompts, terminal commands, copied artifacts, manual retries or background operator assistance. A human rescue fails the trial even if the PR merges. Separately prove that missing reviews, altered scope, revoked authority and depleted funds stop the run. Restart during publication and confirm one PR, one set of checks and no duplicate spend. Restore supervised mode and verify the next run pauses as configured.

### Intervention baseline and first implementation

[PR #62](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/62) merged at `508ff85` after all seven required checks passed. The owner reported a GitHub approval, signing the decisions and allowing local prompts. That gives a lower bound of three interventions. The exact number of prompts, elapsed operator time and any other manual steps are unknown. This run fails the unattended criterion.

Count each required operator action once, even if the operator only restarts stalled automation. Record the actor category, stage, time, reason and revision. Exclude initial installation and the original trusted submission. Do not infer zero from missing observations. Count separate prompts individually.

The [Settings preview](operator-console.md#human-involvement-preview) models the installation and repository preference layers only. The offline transition tests also supply synthetic submitter, path, grant, risk, funding, evidence and host facts. Unknown or mismatched authority blocks the modeled action. A changed settings revision invalidates the modeled grant. Human requirements override automatic preferences. These tests do not establish that a live caller can verify those facts.

The delegated design was accepted under [ADR-0032](adr/0032-unattended-operation.md). Never convert a saved preview into a grant during upgrade. A live implementation needs an independently authorized enrollment, durable history, revocation before effects and separate service qualification. Existing Solo and F27 runs still require their current human decisions.

#### Where the time went

On [#107](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/107), the four required CI checks finished in eight minutes. The longest interval came **after** [independent approval](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/107#pullrequestreview-6434506083). GitHub recorded 19 hours, 53 minutes and 19 seconds between that approval and the [first review App check](https://github.com/joel-n6/NW-Agentic-Software-Factory/runs/157202813212). The PR merged 36 seconds after the [last check](https://github.com/joel-n6/NW-Agentic-Software-Factory/runs/157203396765). GitHub alone cannot separate those waits or measure active operator time.

For new runs, compare the controller’s UTC events in one trial journal. `review-ready` marks the first successful observation of usable evidence. `signed` records when the controller saved the validated decision. `dispatch-code`, `dispatch-security` and `dispatch-policy` mark local attempts before the final settings check and helper call. The private timing files bind readiness and dispatch to the same evidence digest. Only a confirmed receipt establishes publication. Treat missing or out-of-order times as unknown, including on older runs.

Each row splits PR opening through merge into consecutive intervals in hours, minutes and seconds. The review App columns use check completion times. Hosted review comments can appear earlier. A dash means the isolated trial had no human approval event.

| PR and reviewed head | Open to last CI | CI to approval | Approval or CI to first App check | First to last App check | Last check to merge | Total |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| [#62](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/62/checks) `b910ebf` | 0:08:37 | 0:15:58 | 0:06:51 | 0:01:02 | 0:00:25 | 0:32:53 |
| [#107](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/107/checks) `d663307` | 0:07:59 | 0:44:05 | 19:53:19 | 0:01:00 | 0:00:36 | 20:46:59 |
| [#80](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/80/checks) `984d4b5` | 0:07:07 | — | 0:01:47 | 0:00:59 | 0:00:57 | 0:10:50 |
| [#83](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/83/checks) `5588004` | 0:07:54 | — | 0:01:08 | 0:01:09 | 0:01:06 | 0:11:17 |

All four merged heads had seven successful checks from the expected Apps before merge. [#74](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/74/checks) and [#77](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/77/checks) closed unmerged with four CI passes and no review App checks. All 18 pull request workflow runs across the six PRs were first attempts.

**None establishes zero interventions.** The two main-branch changes required human approval. The isolated runs changed documentation, and #80 stopped during post-merge verification. The tasks differ, so these times cannot establish a speedup. Total interventions, subscription consumption and actual charges remain unknown. [#69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69) still needs equivalent tasks, coverage across all operators and a complete measurement from trusted submission through verified merge.

### Delegated review pilot · 2026-12-16

[ADR-0032](adr/0032-unattended-operation.md) is accepted. The source now includes a separate [review service](../cmd/factory-review-service/main.go). The installed alpha still uses the original approval path. No release or live grant is implied.

**Authority.** An existing repository policy editor must sign the change adding `release.review_delegation`. The first settings import cannot enroll a service. Pin a GitHub submitter login and account ID, publisher bot ID, a specific directory under `docs/`, two distinct public identities for independent acceptance and service decisions, and separate `review` and `merge` choices. Keep the owner and other release signing keys separate from both services. Changing the editor or branch requires removing the grant first. A new settings revision invalidates outstanding acceptance receipts and decisions.

**Scope.** Limit the pilot to modifications of one to five existing Markdown files within the approved directory, with at most 100 changed lines total. Reject moves, missing patches, extra reviews, inline comments, changed criteria, an unexpected PR author, stale refs and ambiguous results. The independent observer must separately confirm eligibility and low risk. File extensions alone cannot establish that. Solo and F27 keep their human requirements.

**Inputs.** The one-shot service expects a private settings store at `/Library/Application Support/NW Agentic Software Factory/Review Service` owned by its unprivileged account. Protect it from the builder and publisher. Its `installation.json` pins the review App installation and signer. The supervised profile also requires the reviewed GitHub CLI path and digest. Only the dedicated review App can post checks. Authenticated reads must be available in the service account. Never copy a personal session into the service.

The independent observer must sign the canonical JSON bytes of [AcceptanceObservation](../internal/providerconfig/delegation.go) with its own Ed25519 key after a separate read-only acceptance evaluation. It binds the current settings revision, repository, PR, base, head, issue, submitter, exact issue body digest, report, session and result. The observer is trusted to attest its own work. The service checks that signature and re-reads the issue and PR. It also verifies separate hosted code and security receipts and the four successful GitHub Actions results. Merely receiving an agent's assertion of success is insufficient.

For delegated review, the Connector’s authenticated v1 code summary must name the full head commit, report `completed` and explicitly set both findings flags to `false`. GitHub must resolve the separate unedited code receipt’s revision to that same head. The receipt text stays in the evidence digest. Changes to the greeting, emoji or help text do not determine the verdict. A missing or ambiguous receipt blocks publication. Security still requires its own [verified clean receipt](github-draft-observation.md#hosted-security-evidence), even when the summary reports completion.

**Operations.** One-time enrollment creates a new non-exported service identity in System Keychain. The service prints only the public key. Status signs a fixed health challenge and verifies the result. A locked, mismatched or missing identity yields a hold. No fallback to the owner's signing key is available.

- `decide` takes a signed acceptance file, verifies hosted facts and records the machine decision privately under the settings lock. Repeating the same request reuses the verified decision.
- `code`, `security` and `policy` each take that file. The isolated trial requires an enrolled Keychain signer. Only the separate supervised path can take an ephemeral App JWT on standard input. Recheck authority and evidence before reserving a write. On a lost response reconcile against GitHub and the existing reservation. Stop on an uncertain write. Each published summary explicitly attributes the decision to the service.
- `gate` requires all seven checks, the same service statement and fresh protected refs. It reports eligibility only. It cannot merge. Any new or unsupported required check holds the pilot for review.
- To pause, stop dispatch and set service review to Block under the current policy editor. Reconcile in-flight writes. Never reuse a head with stale successes after revocation. Restore supervised operation on a fresh head and preserve the records.

**Observed results.** Two isolated Tart 2.43.0 clones of macOS 26.6.2 arm64 used synthetic identities, a read-only fixture share and no network uplink. The final locally signed test executable had SHA-256 `40fc77df4b596af4002e3f6e1375c9cec1a4cc7f3c04fdc16267e3a4794e5af4`. After one-time guest enrollment, a different unprivileged process used the same public key. After each reboot a system launch daemon ran once, exited zero and verified the same identity while the console owner was still root. No password or signing prompt was needed. An alternate executable identity returned a hold and the original succeeded again. The harness used a disposable unprivileged guest account and ad hoc signing. This does not establish production upgrade compatibility. The temporary clones were removed.

### Isolated controller pilot

The opt-in `factoryd --unattended-trial` entry point is for [the M7 trial](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69). Leave it disabled outside the pilot. The installed alpha does not enroll it. The controller has no method for approving or installing its own build.

1. Before admission, independently review the controller, observer, review service and evidence reader. Use an isolated service store and separate System Keychain identities. Scope each App key to its intended signed executable. Keep the publisher out of Checks and the review App out of Contents writes. The three RSA public key pins are SHA-256 digests of PKCS#1 DER. Missing access must stop execution without prompting.
2. The existing editor signs a change adding `isolated_trial` to the delegation. Bind the exact base revision of `joel/unattended-69-base`, trusted issue number and body digest, and publisher installation. Both delegated choices must be automatic. Pin the resulting settings revision, scope, helper hashes and publisher signer in `controller.json`. All three processes require the same reader binding. Only the supervised path uses a CLI pin. These files contain no private keys.
3. The controller writes a private journal before creating a fresh branch. The publisher applies one plain paragraph from the issue to `docs/trials/unattended.md` and opens a ready PR. This deterministic exercise uses no paid model or repository execution. The independent acceptance executable fetches the issue and both complete trees and verifies the exact blob change, modes, PR origin and extent before signing.
4. The controller waits up to 45 minutes for automated hosted reviews and CI. The review service independently verifies the observer signature, hosted evidence, settings and checks before publishing. The publisher rechecks evidence and all seven required checks before requesting a protected merge for the exact head. After GitHub accepts the merge, the publisher checks the PR identity and requires one matching merge event in the complete PR timeline. The event must identify the publisher, merge time and returned commit. GitHub can omit `merge_commit_sha` on the PR. A conflicting value stops verification. The commit must have the approved base and head as its two parents in that order. The publisher compares the Git tree of the merge with the tree of the exact reviewed head, then confirms the protected branch points to the merge. A missing or different tree leaves the result unconfirmed. Reconcile the existing merge without resending it. No administrative merge or rule change is available.
5. A hold or uncertain write requires reconciliation against the private journal and GitHub. The controller synchronizes the parent directory of the single-use journal before publishing. Even an empty trial directory consumes the issue. Preserve the journal, inspect the remote state before deciding on a fresh trial and count any manual recovery as an intervention.

#### Repair intake before publication

The [repair controller](../internal/control/repair_open.go) checks a new
publication against the exact enrolled manifest. The independent reader
requires an open issue from the trusted submitter. The body must match
both the approved digest and the [percentage task](../internal/contracts/repair_trial.go).
The protected base must contain the original regular file at
`docs/trials/percent.py` with matching tree and blob data. All seven
required checks and their App IDs must match. A prior PR or matching
branch, an incomplete inventory or an issue edited during inspection
stops a fresh claim. Recovery uses the existing journal instead.

This read-only check runs after local handoff and before creating the
publication journal. Branch and draft writes still require separate
authority and fresh checks. The installed Markdown command continues
to reject repair grants. The synthetic reader tests do not qualify
unattended generation, handoff, CI repair or protected merge.

#### Reconcile a lost GitHub response

At admission and again before branch creation, the publisher checks the
document at the approved base. The Git tree must identify a regular,
non-executable file (mode `100644`) with the same blob ID as the file
readback. A missing mode, unexpected type or mismatch stops the attempt
before the publisher requests a credential for that step.

The isolated trial publisher saves a private `intent-<operation>.json` before
each write. The journal rejects a write before consuming its slot if the
repository, issue, criteria digest, publisher App, candidate branch or base
differs from the original admission. Each file includes these fields.
It also includes the head and PR
number once known and the digest of the exact request body. The body and
credentials stay out of the record.

An intent means the request **may** have reached GitHub. Even the last
policy check can stop the write after the record is saved. Use authenticated
reads to compare the latest intent with GitHub before deciding what happened.

| Operation | Inspect |
| --- | --- |
| `branch`, `commit` | Candidate ref, original base and single child with the requested file change |
| `pull` | Open and closed PRs from that branch with the recorded head, protected base and publisher identity |
| `request-code`, `request-security` | PR timeline and the corresponding request on that head |
| `merge` | Merge event, ordered parents, reviewed tree and protected tip as described above |

If GitHub drops the response to PR creation, the running controller first
requires confirmed publisher scope and token revocation. The independent
reader lists all PR states for the exact enrolled candidate branch. The
controller requires one result in a complete listing. It reads that PR and
checks both IDs, the authoring bot, both repositories, branches and revisions,
the title and body, and the open, ready state. It records `pull-reconciled.json`
before `opened.json` and continues through independent acceptance and all
seven checks. An older reader that lacks this lookup leaves the run on hold.
The controller never resends the creation request.

If the merge request loses its transport response, the running controller
makes one read-only reconciliation pass after confirming publisher scope
and token revocation. It takes the revision from the single matching merge
event and verifies the PR, ordered parents, reviewed tree and protected tip.
It records `merge-reconciled.json` before `merged.json` on success. HTTP errors,
malformed replies and unconfirmed token cleanup remain on hold. A process
restart still requires inspection of the existing journal.

Missing, incomplete or conflicting evidence leaves the operation on hold.
Keep the journal intact. Neither a failed read nor an intent authorizes
another write. Older trial journals can lack these files.

#### Startup holds

When an enrolled controller stops before admission, look in the private
Review Service directory for `startup-<scope digest>-<settings revision>.json`.
The first failure records the time, scope, revision, reason and next action.
Repeated starts for that scope and revision preserve the original file and
emit no second hold event. The command still exits with an error on failure.
A missing controller configuration or inaccessible store can prevent a record
from being written. Check the service exit status as well.

- For `authority_unconfirmed`, compare the enrolled revision with the current
  grant. A revoked grant cannot resume work.
- For `preflight_unavailable`, check connectivity and the enrolled identities.
  Run `factoryd --check-unattended-trial` as the service account to recheck
  readiness. This check creates neither a hold nor an admission.

A hold is historical evidence. Keep it after recovery. A subsequent run must
pass full preflight. If the trial directory already exists, reconcile its
journal and GitHub instead of repeating the operation. A hold cannot approve
a retry, switch identities or establish that an operation never reached GitHub.

**Trial evidence.** The service started before desktop login for [#79](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/79). The publisher opened and merged [#80](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/80) after all seven checks passed on `984d4b5`. The controller recorded a hold because the API omitted the PR merge SHA. A separate read-only verification confirmed merge `bc02af2`, its parents and the isolated branch tip. Preserve the original hold.

**Installed confirmation after [#81](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/81).**
A fresh [#82](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/82)
trial used the isolated documentation task. The startup record showed
pre-login identity verification and GitHub TLS readiness before admission.
On December 18, 2026 (UTC), the controller recorded admission at 06:00:01,
the open PR at 06:00:23, verification at 06:11:09 and completion at 06:11:42.
That measures 11 minutes 41 seconds from admission to recorded completion.
It excludes startup and does not measure the time from trusted submission.

All [seven pinned checks](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/83/checks)
succeeded on `5588004` before the dedicated publisher merged
[#83](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/83) at 06:11:39.
The single merge event identified [00961c5](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/00961c5ed392d13d48bc982a32e68c2f1b7e9c18).
Its ordered parents were the previous trial tip `bc02af2` and candidate
`5588004`. The merge tree matched the candidate tree. Readback confirmed
`joel/unattended-69-base` at that merge. Keep this result separate from
main, the live coding task and the intervention count for [#69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69).

**Host limits.** Pre-login starts once the operating system can run its
system services. FileVault disk unlock is outside the controller. An agent
that requires an interactive subscription session must wait for that session.
An unavailable identity or network connection cannot authorize a fallback to
a personal credential. Inspect the original journal before resuming. Never
replay a consumed trial to obtain missing evidence.

**Remaining qualification.** Verify separation of the installed identities, authenticated reads after reboot, partial publication recovery, locked-session behavior, upgrades and rollback. Verify hosted review triggers on the isolated PR. Measure the full run and all operator actions. A synthetic stage test cannot establish a zero-intervention result.

For the rehearsal, build the observer and review service with `-tags nwaf_reader_trial`. Sign with their existing identifiers suffixed by `.trial`. This selects new service and account names in System Keychain so the original identities remain available for rollback. Leave the provider broker unchanged. Verify both enrolled keys under the service account after reboot. Run `factoryd --check-unattended-trial` under that same account and require exit zero before launching the one-shot command. The check verifies the target, source tree, publisher access and evidence reader without creating a journal or changing repository data. It can mint and revoke short-lived publisher and reader tokens.

Before admitting a documentation trial or the first draft of a repair trial,
the controller checks the observer and service identities and the independent
reader. The pinned review service checks the current settings revision and the
enrolled reader, then signs a read-only request for the review App installation
on the selected repository. It requires the enrolled user account, active
installation, selected repository access and only Checks write plus optional
Metadata read. A repair also requires the reader to allow the approved file.
An older helper that only knows the offline `trial-status` challenge cannot
satisfy `trial-preflight`. Upgrade the service and its controller pin together.

If preflight fails, inspect the service identities, App installation and
connectivity before retrying. A failed probe leaves the one-use journal
unclaimed. Existing journals follow their normal recovery checks. The
installation lookup does not mint a review token, inspect the entire review
App inventory or prove revocation. Verify those separately during qualification.
Every write still needs its own authorization and scope checks.

### Independent evidence reader

Install the reviewed [reader](../cmd/factory-evidence-reader/main.go) at `/Library/PrivilegedHelperTools/factory-evidence-reader`. The executable and adjacent `factory-evidence-reader.json` must be root-owned regular files without group or other write access. The [binding](../internal/adapters/github/service_reader.go) records the unprivileged service UID, publisher slug, repository, issue and reader. Pin the same `reader` object in `isolated_trial.signing`, including its installation, public key digest and installed binary digest. Never use a desktop login as a fallback. Older grants cannot start this trial.

The helper checks the full installation inventory for exactly one active public repository. It requests read access to Contents, Issues, Checks and Pull requests. It only serves fixed repository reads, the registered publisher bot lookup and a fixed history query for a summary observed on the repository timeline. Each process closes its reader and requires token revocation. Reconcile uncertain writes against GitHub before another run, including when cleanup fails after a write.

The editor can set `isolated_trial.request_reviews` to true. The default
is false. After independent acceptance, the publisher checks the exact
trial PR once a minute within the existing 45-minute deadline. A missing
request must remain eligible on two consecutive reads. The publisher
asks for code review first, since that request can also start a security
review. A security request needs a code receipt and a current, clean
completion summary. If the Connector reports an active review, wait.

Before reserving a comment, the publisher reads the timeline again.
A late receipt can suppress the write. GitHub can still receive a receipt
between the last read and the post. A lost write response ends the attempt
for reconciliation. Never replay a missing response. The merge gate
still requires both verified receipts, independent acceptance and all
seven checks. Do not intervene during a qualifying run.

### Pre-login signing evidence

[ADR-0033](adr/0033-prelogin-app-enrollment.md) defines three separate private GitHub Apps for pre-login use. The service reader and policy binding are implemented in source. Live enrollment has not been qualified. The local controller changes require `isolated_trial.signing` for execution. The object contains `reviewer` (App installation target), `publisher_public_sha256`, `reviewer_public_sha256` and the independent `reader` binding described above. Public key hashes cover PKCS#1 DER public keys. The reviewer installation and public pin must match the review service configuration. Each signer verifies a fixed, non-JWT challenge inside its own executable. The controller compares the returned public metadata against the grant before creating its one-use journal.

An offline macOS guest used two synthetic signing-only RSA keys and two separately signed test binaries calling the native signing check. A launch daemon running as an unprivileged guest account recorded a new boot ID and console owner `root`. Both expected signatures verified. Both cross-role requests and both wrong fingerprint requests were refused. This exercise used synthetic keys generated inside the guest. It did not import a GitHub key, exercise a live installation, validate service reads or authorize a merge.

The supervised baseline stays in force until a no-file provisioning channel, authenticated pre-login reads, owner-approved grant, and protected deployment are verified. Never use a successful local probe to publish a review result.

A second isolated macOS rehearsal imported three synthetic keys from memory into the guest System Keychain. Before desktop login the unprivileged daemon verified three correct signatures, refused six cross-role attempts and rejected three incorrect fingerprints. This tested the import and executable restrictions only. Live App enrollment and a full unattended merge remain unverified.

### ChatGPT test builder rehearsal

[ADR-0034](adr/0034-local-test-proposals.md) describes an experimental [Python test builder](../scripts/build-trial-test.py). It runs under a signed-in Mac user. Its private Codex profile under the factory application support directory is separate from the console's default subscription profile. The builder checks the CLI binary digest, requires keyring-only ChatGPT sign-in and excludes API credentials from its child environment. It stops if the profile contains a file credential or custom configuration. The model receives the public task and fixture interface. Generated tests run in disposable containers without a network or host mounts.

On 2026-12-18, Codex CLI 0.177.4 with the requested model `gpt-6.3-astra` produced a test for a synthetic settings brief on base `7922ac86ad6e83797b60cd0a9e55ef728db5b6e9`. The first response failed syntax screening. Automatic repair passed in the same run, which took 18.78 seconds including verification. The CLI did not report subscription credit consumption. The resulting file had SHA-256 `3d7aa05f3d4d81e300074f2d7b1147df19b26ef2cd20dd88aaa3e02301c81ea6`.

An operator separately imported the proposal and restored the sealed Git bundle. The candidate had one changed file and the expected parent and tree. The restored bytes passed the baseline and sequence checks and caught four injected faults covering an ignored preference, an extra launch, an unexpected evidence file and a rewritten plan. A separate control exercised the installed Settings CLI with a private synthetic store and a fake delivery driver. The saved preference change blocked delivery without changing existing files. Restoring the preference allowed the next case, and changing a synthetic connection left the plan intact.

This exercise establishes signed-in proposal generation only. The independent acceptance service, pre-login dispatch, authenticated candidate import and protected issue-to-merge trial remain outstanding. The existing documentation grant cannot publish Python changes.

### One local proposal for issue 40

The [single-run entry point](../scripts/subscription-once.py) is a foreground,
owner-operated experiment on macOS. It installs no jobs. It does not require
Temporal, a reboot or a boot ticket. It shares the factory enrollment epoch
validator with Temporal admission. Successful local generation is neither
unattended startup evidence nor approval to import the proposal.

Before enrollment, obtain separate approval for this one run. Independently
verify the protected base, the exact public [issue body](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/40),
and a reviewed factory binary built with the same validator. Use Python 3.11+
and a clean detached checkout of that base. Use an absolute, resolved binary
path and a fresh operator-owned directory outside the checkout, mode 0700.
Only two files belong there initially.

- `issue.txt` contains the exact approved UTF-8 body without extra newlines.
- `scope.json` contains only `base_revision` (full approved Git ID), `file`
  (`tests/test_delivery_fixture_object_format.py`) and `preimage_sha256`
  (the digest of the original file). Changed criteria or starting bytes
  require fresh review. Never substitute a queue ticket for this enrollment.

The owner chooses 1–24 whole hours. The window starts at enrollment in UTC.
The following commands describe separate actions. Keep the digest printed by
the first command independently of the job. Never calculate it from a job
submitted for execution.

```sh
python3 -IB scripts/subscription-once.py --job "$job" --factory "$factory" enroll --base "$base" --hours 24
```

For execution, confirm the approved issue and base still match GitHub. The
runner checks local inputs only. Use the same foreground operator, pinned
Codex CLI, dedicated ChatGPT Keychain profile and local Docker image as the
builder. Subscription usage is account-managed and credit consumption is
unknown. There is no API-key fallback.

```sh
python3 -IB scripts/subscription-once.py --job "$job" --factory "$factory" run --enrollment-sha256 "$approved_digest"
```

The runner refuses a changed digest, job, checkout, file, operator or binary.
It exclusively creates `claimed.json` before generation. A failed or interrupted
claim remains spent. A readiness failure before claiming may be retried within
the original window. At most one repair follows the initial attempt. Expiry
blocks new work and local acceptance. Child timeouts are capped by the
remaining window. A local stop cannot recall a request already sent.
Create `cancel` in the job to stop at the next guard.

Keep `single-run.json`, `claimed.json`, the entire `attempt/` directory and
`result.json` together. A missing or held result requires reconciliation.
Never delete a claim to retry. The owner controls this private local store
and clock. Restoring an earlier snapshot requires reconciliation before use.
There is no service to uninstall. Independent verification, publication,
F27 human review and all seven protected checks remain separate.

Keep the three digests distinct when handing off a result.

| Value | Use |
|---|---|
| Digest printed by `enroll` | Pin the exact bytes of `single-run.json` for `run`. |
| `queue` in that verified enrollment | Retain separately before dispatch. This pins the inputs for restored-candidate replay. |
| Digest printed by a successful `run` | Pin `result.json`. Require `verified_local_proposal`, the original enrollment digest and a matching `proposal_sha256` before handoff. |

Replay checks reproducibility only. Even a reproducible proposal must stay
on hold if the single-run result is missing, changed or held.

### Subscription queue on macOS

The system controller can queue a reviewed task after disk unlock. Only the selected operator's graphical session may use ChatGPT or Docker. Queueing grants no authority to push, review or merge. The GitHub service identities keep their existing scopes.

1. Prepare a clean detached checkout of the protected base with the reviewed builder. Put the exact public brief in `issue.txt` and its approved candidate scope in `scope.json` in a new, operator-owned 0700 directory outside Git. During enrollment compute `fingerprint(directory, uid)[0]` from [the queue helper](../scripts/subscription-queue.py) over those reviewed bytes and scripts. Pin the same digest in both jobs. Never recalculate the expected digest at dispatch.
2. Configure a system LaunchDaemon with the operator's unprivileged UserName and RunAtLoad. Use an absolute Python 3.11+ interpreter, `-I`, the absolute queue script path, `controller`, the absolute directory, numeric UID and pinned digest as separate arguments. The controller creates a per-boot waiting ticket and exits. It does not load the subscription or call Docker.
3. Use a per-user Aqua LaunchAgent with the same inputs and `worker` in place of `controller`. Run at login and at a short interval while waiting. The worker verifies console ownership, current boot, pinned inputs, exact base, local verifier image and Keychain sign-in. Waiting consumes no attempt. The builder exclusively creates `attempt/` before inference and rechecks the session before any repair and before releasing the proposal.
4. To cancel, create `cancel` in the job directory and unload both jobs. Cancellation cannot recall an in-flight request. Preserve any attempt directory, even after a crash. Reconcile the evidence before authorizing a fresh job. Never remove the claim to retry. Review and publication require their own authority.

This is a single-job prototype. The trusted operator controls the queue. The boot ticket is a scheduling signal and cannot serve as independent evidence of a pre-login run.

### Recheck a restored subscription proposal

Use [the read-only checker](../scripts/check-trial-proposal.py) on a disposable
Mac checkout of the trusted base. Restore the reviewed candidate object into
that clone without checking it out. Use a fresh clone with trusted Git
configuration. Keep the original private job directory intact. Supply its
previously enrolled queue digest and the full candidate commit from the
independent handoff. Never derive those values from the job during readback.

For a historical run, detach the disposable clone at the full base commit
recorded at enrollment. The original #40 base predates this checker. If the
file is absent, copy only the checker from a separately reviewed factory
checkout. Keep the original runner, queue, verifier and test inputs intact.
Run these commands from the disposable clone with a trusted absolute path
in `reviewed_factory` and the independently recorded commit in `base`.

```sh
git switch --detach "$base" &&
  test "$(git rev-parse HEAD)" = "$base" &&
  test ! -e scripts/check-trial-proposal.py &&
  cp -n "$reviewed_factory/scripts/check-trial-proposal.py" scripts/
```

Stop if setup fails. The added checker stays untracked. Never copy scripts
from the candidate. Run the appropriate command below in that clone.

```sh
python3 -I scripts/check-trial-proposal.py --job "$job" --pin "$queue_pin" --candidate "$candidate"
```

For a single-run job, include the two other digests retained at enrollment
and completion. Use the same trusted runner version that created the records.

```sh
python3 -I scripts/check-trial-proposal.py --job "$job" --pin "$queue_pin" \
  --candidate "$candidate" --enrollment-sha256 "$approved_digest" --result-sha256 "$result_digest"
```

The checker matches the claim and successful result to the enrollment and the
restored proposal before and after replay. A missing or held result stops
replay. The recorded start and finish must fall within the original window.
You can inspect completed evidence after expiry. This never extends the grant.
The recorded checkout and factory digest describe the original installation.
The checker does not attest that installation or establish who ran it.

The checker reads Git objects without running candidate code on the host.
It requires one direct child of the enrolled base and exactly the approved
test file with its original mode. It checks the worker records against the
job and restored blob, repeats each retained proposal in the pinned offline
containers, then checks the inputs again. A syntax rejection has no retained
proposal to replay. A `cancel` marker stops the next proposal or verifier
launch. An already running container may finish. The final evidence check
still rejects a cancelled job. Keep the original evidence if any check fails.

`candidate_reproduced` means the recorded result is reproducible with the
same verifier. Attempts and duration are worker reports. Subscription credit
usage remains unknown. The receipt cannot prove the launch identity, authorize
an import or replace independent acceptance, F27 review or any GitHub check.

## Developer ID service migration

[ADR-0039](adr/0039-service-identity.md) applies to local macOS arm64 builds. The ordinary broker and legacy trial paths remain separate. Work in a protected directory from reviewed source with a trusted Go toolchain. Keep the private signing key in the build host's Keychain. Only the optional service build reads `~/Library/Application Support/NW Agentic Software Factory/service-signing.local.json`. For a different location set `FACTORY_SIGNING_SETTINGS` to an absolute path outside the checkout. Use a private directory (0700) and owner-only regular file (0600). Replace both placeholders locally.

```json
{
  "team_id": "<Apple team ID>",
  "certificate_sha1": "<Developer ID Application certificate fingerprint>"
}
```

The fingerprint selects the certificate in Keychain. Never put a private key or password here. Ordinary tests need no Apple account. Verify the team independently against the approved installation record (`approved_team`).

For each of factoryd (publisher), factory-review-service, factory-acceptance and factory-evidence-reader, run the following with absolute paths. Omit the previous pair only for first enrollment. Use independently approved digests from the build record. A digest printed by a local build alone grants no installation authority.

```sh
bash scripts/build-credential-broker.sh --service "$role" "$output"
python3 -I -S scripts/verify-service-identity.py "$role" "$approved_team" "$output" "$approved_sha256" --previous "$installed" "$installed_sha256"
```

The build is local and untimestamped. These commands sign and verify only. They neither install nor alter Keychain access for the service. Never combine the new tag with the legacy reader trial tag. Reject mismatched roles, changed requirements, unapproved bytes or unexpected entitlements before installation.

1. Rehearse offline. Enroll fresh acceptance and review identities in the guest, compare status public keys before login across replacement and rollback, verify each synthetic App key works only for its own role and revoke one. Hold on a prompt or failed comparison.
2. Before live migration stop admissions and preserve old binaries, ACLs, pins, journals and configuration. Verify the protected revision, independently approved hashes and installed ownership. Keep the old decision items intact. Enroll the new service and acceptance keys once, pin the new public identities and verify noninteractive status under the service account. Existing ad hoc App ACLs do not automatically trust a Developer ID replacement. Require a rehearsed, authorized transition for each App without exporting private keys.
3. Recheck all role and grant pins, App scope, protected base, exact seven producers and noninteractive readiness before submission. Use a fresh grant. On failure stop, restore prior executables, ACLs and settings, verify the original status and leave consumed grants spent. Never retry through the owner's identity. A passing build or guest run cannot qualify a live merge.

### Isolated subscription trial for issue 156

[ADR-0040](adr/0040-subscription-journey-trial.md) proposes one test-only run. This path is disabled without a signed journey grant. A passing rehearsal does not qualify the installed service.

**Before submission**

1. Use a reviewed build of the controller, observer, review service and evidence reader. Save the previous signed installation, settings, launch configuration and journals. Keep the three App identities separate. Verify the new binaries under their enrolled Developer ID requirements. Keep signing settings, admission files and credentials outside Git.
2. Prepare `joel/unattended-156-integration` from the protected integration revision. Verify its exact commit, unchanged source pins, active protection, no bypass, strict updates, resolved conversations and all seven required checks with the correct App IDs. Refuse admission if the candidate ref already exists. Check that dependency review runs on this base and that the required `check` job includes the independent replay. Preserve earlier trial branches.
3. Use a dedicated trial configuration with automatic intake, plan, handoff, push, draft, ready, review request, review and merge choices. Keep the installation budget, ordinary projects and release authority unchanged. A stricter applicable policy stops admission. Use the editor-signed trial policy, the three existing App pins, the exact open issue and submitter, the protected base SHA, directory `tests` and review requests enabled. Do not set a repair grant. Set `journey` on the installed reader binding and enable run controls with the operator and controller UIDs bound to the current installation.
4. Provide a private worker queue outside the checkout. Provision `/private/var/run/nwaf-journey` with the desktop user as owner, the service account's primary group and mode 0710. The socket uses mode 0660. Both endpoints check the peer UID. Other processes under the authorized desktop account share its local authority. The service keeps the App keys. Only the desktop worker uses the signed-in ChatGPT profile.
5. Use a clean checkout at the protected base. Save the exact UTF-8 GitHub issue body without an added newline. The following command creates a new private manifest, pins the current boot and scripts, and returns the proposed `journey` field. The epoch is a unique slug chosen before signing the settings revision. The manifest alone cannot authorize generation.

```sh
python3 -IB scripts/journey_worker.py "$job" "$checkout" prepare "$base" "$epoch" "$issue_file"
```

Have the policy editor review and sign the exact change. The service must have an unused journal for issue 156. A reboot requires a fresh manifest before admission. Run the installed controller preflight. Recheck the worker checkout, Docker image and ChatGPT account. A different repository, account, branch, input digest, expired epoch or conflicting hold must stop the run.

**Execution and recovery**

Start the desktop listener under the enrolled login, with the numeric service UID and the digest from the signed configuration. The listener can be prepared before trusted submission. It cannot start generation by itself.

```sh
python3 -IB scripts/journey_worker.py "$job" "$checkout" serve "$service_uid" "$admission_sha256"
```

The pre-login service owns dispatch. Its 45-minute run timeout and the 24-hour maximum grant both apply. Before connecting, it may wait for the desktop. After connecting it never redelivers an uncertain request. It checks the protected source again and journals admission before allowing one generation. The worker has no API fallback. It runs the test in networkless containers against the original checker and the duplicate-detection mutation.

The observer reads both trees and the exact PR blob. The controller compares the observation with the worker bytes. The existing required GitHub `check` job replays the test using the protected base and the PR head. The four CI checks, both clean hosted receipts and independent policy decision remain mandatory. Verify all seven App-pinned results and the merged tree and parents. Count every intervention after submission, including retries, restarts and human review requests.

On interruption, revoke further work and preserve the worker directory, service journal, refs and checks. Reconcile each intent against GitHub before any later decision. Never reuse a consumed issue. Stop the listener and restore the previous reviewed binaries and configuration after verifying no writes are pending. Retain the redacted result separately. A successful pilot covers one regression and leaves the remaining journeys and human-reviewed adoption gate open.
