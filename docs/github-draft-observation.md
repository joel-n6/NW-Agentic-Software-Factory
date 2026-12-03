# Observe an existing public GitHub draft

`factory draft-observe` reads one existing same-repository draft and observes
one expected check. It is a read-only part of [F09](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/50).
The local Git bundle path continues to work without a GitHub installation.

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
Live Actions policy inspection, required environment approvals, draft writes,
and effective protected human review remain in F09. Read-only reconciliation
is available below.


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
The allowed next action is inspection only. Publication, rerunning checks,
and requesting changes after a draft each need separate authority.

### Read the draft's review feedback

Add `--reviews` to `draft-feedback` to include `observation.reviews` when the
draft and both branch tips still match the reviewed target after the read.
The observer reads
the public review list twice within the same 15-second window. Each list can
span four pages of 50 reviews, and the whole command makes at most 18
anonymous GETs. Unavailable, changing, or incomplete review data returns
`unconfirmed` with no exact review entries. CI and review remain independent
observations. A full page without a recognized continuation also leaves the
inventory unconfirmed.

`exact` gives the GitHub review ID, reviewer account ID, state, submission
time, and reviewed commit for each reported exact comment or disposition.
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

## Read back a previously requested draft

Use `factory draft-reconcile` only to look up an already requested draft.
Before any dispatch, retain the independently reviewed intent and record the
SHA-256 of its file bytes. The intent wraps the same `target` described above,
with both draft IDs omitted. It supplies `schema_version: 1`, the App bot's
numeric user ID as the decimal string `app_bot_id`, and a unique,
precommitted 64-character lowercase
hexadecimal `marker`. GitHub's numeric App bot user ID is distinct from an
App's ID or installation ID. The draft body must have the exact marker once on
its own line in this form.

```text
<!-- factory-draft-intent: <precommitted-marker> -->
```

If the response was retained, supply its number and ID as separate lookup
arguments. Both commands below use the original intent file and checksum.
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

The command performs at most six anonymous GETs under the same HTTPS limits.
Both paths return the same `intent_binding_sha256`. An exact open draft
reports `draft_observed`. The
`observed_draft` field contains IDs read back from GitHub after a complete
match. The output omits the remote body and marker. Anonymous visibility
limits the readback to public data, including after the original deadline.

The bot author, editable body marker and current refs correlate the draft
as observed. The readback cannot establish the installation or credential,
recover the original body, or identify which attempt sent a request. It
cannot establish dispatch or clear an uncertain write for retry.
[GitHub list, get and update pull requests](https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10)

For a future live qualification, enroll two disposable targets and verify the
App installation on each. Restrict each short-lived installation token to the
single selected repository ID and the minimum permissions for its effect. A
branch push uses Contents write and a draft creation uses Pull requests write.
Keep the App out of ruleset bypass lists. Independently verify the effective
push and PR workflows and runner, token, secret and required-check policies
before either write. Ordinary anonymous readback requires no App credential or
organization administration. [GitHub installation access tokens](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/authenticating-as-a-github-app-installation#generating-an-installation-access-token)
