# Repository isolation and factory-first qualification

**Requirements accepted; integrated qualification pending.** [ADR-0009](adr/0009-isolated-repositories-and-factory-first.md) records the owner's direction: support multiple codebases without mixing their work; use the factory itself as the first real development target; use Cruuvo second, after the factory is proved. This document defines the accepted implementation contracts, tested fixture behavior and remaining qualification.

## One installation, distinct repositories

A project identifies a codebase or product and may contain several explicitly enrolled repositories. Each repository has a stable enrollment identity bound to its actual remote identity, allowed refs, task-source mapping, execution profile and authority. Display names, local paths and current working directories do not establish identity. A repository enrollment belongs to one project within an installation; aliases must not create competing writable owners for the same external task.

Resolve project, repository, task-source instance, source-local task ID and claim generation at admission. Version the canonical encoding; do not assume globally unique local IDs, concatenate ambiguous delimiters, or assume a Git hash length. Carry the binding through runs, attempts, launches, effects, callbacks, decisions, evidence and source closure. Reject ambiguous or conflicting mappings before scoped reads or writes. Routing comes from trusted enrollment records, not candidate instructions.

Each work item targets one repository. A plan spanning repositories becomes explicit child tasks with separate workspaces, authority, candidate revisions and results. Dependencies do not grant access. Supporting several repositories does not promise atomic commits or merges across them.

## Isolation contracts

| Surface | Required behavior |
| --- | --- |
| Workspace and Git | Each attempt has isolated writable files and Git metadata. No shared writable Git common directory, host checkout, controller installation or another attempt's cleanup lease is exposed. Verify resolved paths and mounts; separate branches alone are insufficient. |
| Harness and context | Isolated homes and pinned settings. Instructions, skills, retrieval and any memory remain scoped to the enrolled repository/project. Approved immutable factory skills may be shared. Cross-repository context requires an explicit read grant and cited revision; it never grants writes. |
| Credentials and tools | Routes and effect credentials bind to admitted scope. Workers lack publication/tracker-write authority. Every brokered effect verifies actual resource identity, including repository and task-store endpoint. Candidate text cannot select a more privileged target or credential. |
| Caches and evidence | Writable caches are scoped; shared caches contain only approved immutable public material. Private dependency data retains its access scope. Evidence lookup/export checks authorization and repository/run binding. Knowing a digest does not grant access. Defer cross-project physical deduplication. |
| Tasks and planning | Beads store/project and optional planning projections have explicit mappings and one writable task owner. Matching IDs or statuses do not route updates. A shared operator-managed Dolt service does not grant cross-project claims or direct internal-schema access. |
| Checks and publication | Bind candidates, PR/check events, responses and effect receipts to repository and run. Identical PR numbers or hashes cannot satisfy another repository's gates. Select scoped target credentials per effect; never rely on ambient remotes. |
| Capacity and operations | Separate project limits from shared host/provider ceilings. Cancellation and cleanup affect only the selected run. A project at its own cap cannot make another ineligible while shared capacity remains. Operator views expose scope, wait reason and evidence. |

One controller, Temporal deployment and worker host can serve the initial installation. Shared services must preserve these boundaries. Raw Temporal and storage administration remain trusted operator capabilities; workers cannot use them to bypass controller authorization. This is isolation of enrolled work under a trusted operator, not a guarantee against hostile host administrators or an enterprise tenancy product.

## Proving order

### 0. Bootstrap and disposable tests

Use ordinary reviewed development and existing coding tools to build a pinned bootstrap artifact from reproducible source. The first functioning factory cannot build itself before it exists. Bootstrap work is not evidence of successful factory operation.

Use synthetic repositories A and B before real application work. Enroll them together and test both separate projects and two repositories in one project. Deliberately reuse task IDs, branch names, paths, skill names and artifact bytes while repository/source identities differ. These fixtures do not count as application candidates.

F01/F02 seed and admit the pair. F04/F05/F21 establish scoped context, configuration and enforcement. F08 establishes stop receipts and local launch recovery before F26 proves concurrent local separation and cancellation. F11 adds integrated persistence/restore drills; F20 later qualifies shared provider reservations independently of alpha. F06/F07 extend ownership tests to Beads/Dolt, F09 qualifies drafts on disposable publication targets, and F11 exercises the integrated alpha. F10 qualifies unattended merge and source closure separately. The deterministic pair needs neither private application access nor paid model credentials.

### 1. The factory develops the factory

Before enrollment, configure and verify required branch checks and review, safe push/PR automation and a publisher identity without merge bypass. An unprotected branch cannot satisfy F27. Enroll the public factory repository as the first real target. Run a pinned, previously reviewed controller/worker release with trusted policy and required checks. Its candidate checkout is an ordinary isolated target. Record the active release/configuration and the target base/candidate identities separately.

#### Factory enrollment hold

On December 13, 2026, the [active main ruleset](https://github.com/joel-n6/NW-Agentic-Software-Factory/rules/29348622)
required a PR, stale approval dismissal, resolved conversations and a current
branch. It blocked deletion and force pushes and had no bypass actors.
GitHub required four checks from GitHub Actions (App 15368): `check`,
`Dependency review`, `Go checks` and `Model gateway fixture`.
It required zero approving reviews and did not list either Codex check.
Both Codex reviews remain mandatory under project policy. The
[disposable trial](alpha-2.md) proved the sequence on a different repository.
**Keep enrollment on hold** until [#37](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/37)
has fresh evidence for this repository.

1. Establish the identities before changing any rules. The draft publisher
   opens the PR and pushes the last change. A different, authorized human
   with write access must independently inspect the candidate. A sole
   maintainer can review a publisher-authored PR only when independent of
   the work. They cannot approve their own PR. Before requiring approval
   on every PR, arrange a second eligible reviewer for maintainer-authored
   work or move future contributions through an independently reviewable
   path. Keep the current protections throughout.
2. Verify a separate review publisher can issue both trusted checks on
   this repository. Pin each context and App ID. Confirm the publisher that
   writes code cannot issue those checks. Retain the four CI requirements.
   Obtain owner authorization before changing App scope or branch rules.
3. Require at least one approval and approval of the latest push. Run the
   [merge protection preflight](operator-console.md#check-merge-protection-before-self-development)
   with `--verify-bypass`, `--reviewer` and `--contributor`. Retain the
   effective rules, reviewer and contributor IDs, repository ID, settings
   revision and result. Stop on any missing or unverifiable requirement.
4. On an authorized protected trial PR, record the head, producer IDs and
   merge state with either review absent, then both present. Push a new
   revision and confirm the old approval and both old results no longer
   qualify. Repeat the [open PR preflight](github-draft-observation.md#check-the-open-pr-before-merge)
   with fresh approvals. Record each hold reason separately so pending CI
   cannot be mistaken for evidence of a review gate.

Candidate edits to controller code, policies, skills, checks, CI, deployment or enrollment cannot govern their own run. Do not load candidate code into the active controller or publisher. Candidate component tests use disposable state and targets with no live control, model-provider or publication credentials. Stage approved dependency access separately; test credentials, when needed, are scoped to disposable resources.

Changes to trusted rules may be proposed and independently reviewed under the current rules. They affect later authorized release/configuration activations, never their own acceptance. The same boundary applies to PR-triggered CI. Qualification requires the running factory to use a qualified live harness to produce a meaningful code/test change. A documentation-only task, pre-seeded patch or fixture-double result cannot satisfy this real-task gate. Independently verify and review the candidate, then observe its protected merge; a human merge under the protected review process is sufficient.

A fixed suite covers ordinary delivery, requested-change repair with fresh evidence, cancellation/restart, forbidden repository access and an ambiguous publication outcome reconciled without duplicate effects. Inject faults on disposable targets instead of damaging the live factory repository.

Merge does not update the running factory. Build and qualify a versioned artifact from the observed merged revision of that same task, recording source provenance and checksum. An unmerged candidate or unrelated artifact cannot satisfy the proving chain. Activate through the existing operator or explicitly authorized release process, never candidate-worker authority. Drain incompatible in-flight work or demonstrate history compatibility; test upgrade and rollback on representative durable histories. Rollback cannot reset stores, erase lineage, repeat completed effects or assume an older binary can read newly migrated state. Retain a known compatible artifact/configuration and recovery evidence.

#### Bind the reviewed candidate to its release merge

Retain the independently verified handoff, the reviewed base and candidate commit
IDs, and the SHA-256 of the sealed bundle. Record who independently reviewed the
exact candidate and their decision. Use the canonical GitHub PR to record the
final head, merge commit, base branch and merge actor. Confirm the final head
equals the reviewed candidate, the destination is protected `main`, and the
merge met the effective branch rules, required checks and human review
requirements. Preserve that GitHub evidence alongside the review record.

Use a trusted factory binary and a full local checkout of the canonical source
containing the observed merge and its tree. The verifier uses the host Git at
`/usr/bin/git`. Keep the bundle at an absolute path outside Git worktrees and
metadata, with owner-only file and directory permissions. Use local storage
for the checkout, bundle and temporary directory. The verifier bounds bytes
and checks for cancellation between copy operations. A filesystem operation
already blocked in the kernel depends on that storage recovering. Use full
commit IDs and the digest retained at review. Set `evidence_root` to your
private evidence directory. Each attempt gets a fresh directory for its
receipt.

Use the bundle retained by the installed factory for the exact successful
handoff. Use the enrolled daemon's owner socket to
[export its successful run evidence](operator.md#export-redacted-evidence).
Take `bundle_sha256` from `delivery.recorded_bundle_sha256` in that evidence
and match the retained bundle, base and candidate to the same accepted review.
The installed handoff records establish provenance. The verifier uses the
digest as a pin for the exact bytes it opens.

The builder supplies one bounded replacement file. The controller constructs
the commit on the trusted enrolled base, verifies the exact candidate and
seals its bundle for the owner's decision. Use that scoped handoff and trusted
base history for this trial. The byte limit covers the sealed bundle file,
and the deadline governs the Git process group. Git expands history on the
trusted host using its available memory and scratch space. The verifier has
no independent quota for expanded objects, memory or scratch space. Importing
arbitrary bundles requires a separately qualified resource boundary.

```sh
proof_dir=$(mktemp -d "$evidence_root/merge-XXXXXX") &&
factory release verify-merge --repository "$source_checkout" \
  --bundle "$reviewed_bundle" --bundle-sha256 "$bundle_sha256" \
  --base "$reviewed_base" --candidate "$reviewed_candidate" \
  --merge "$observed_merge" > "$proof_dir/pending.json" &&
mv "$proof_dir/pending.json" "$proof_dir/reviewed-merge.json"
```

Keep the JSON with the qualification record after a successful command exit.
An interrupted write can leave a pending file. The command checks
cancellation before writing the proof and after the write returns. The
shell promotes the pending file only on a successful exit. The verifier
checks the reviewed SHA-256 on a private copy before Git reads it. It
restores those checked bytes to a temporary object database and requires
the exact reviewed base as the first parent, the exact candidate as the
second parent and the candidate tree as the merge tree. Choose an ordinary
two-parent merge for this trial.
Coordinate with the maintainer so the enrolled base stays current until the
protected merge. Keep that exact merge at the tip of `main` until the hosted
release candidate has been signed. If the base changes before merge or the
tip changes before signing, stop this qualification attempt. The
installation's ownership claim pins the enrollment. A new base requires a
separately authorized enrollment and fresh candidate verification and review.

Before proposing the trial task, record the exact enrolled base as the
pretrial revision. Use a clean checkout of that revision for the local
attestation verification procedure. Confirm the pretrial revision and
enrolled base match before applying or checking the candidate file.
For locally reproducible required PR checks, start a separate disposable
checkout at the same pretrial revision. The enrolled public-file route
replaces one existing `.py` file, which leaves Go's `_test.go` files unchanged.
If the task changes Python implementation, take only the enrolled file from
the exact candidate with `git restore --source CANDIDATE --staged --worktree -- FILE`.
Confirm the staged file matches that candidate with
`git diff --cached --exit-code CANDIDATE -- FILE`. Check whitespace on the
staged candidate diff with `git diff --cached --check PRETRIAL -- FILE`.
Run the independent PR checks there with the pretrial tests, Makefile
targets, helpers, fixtures and pins. Record the two revisions, the enrolled
path and the passing results.

If the enrolled file is a Python product test, keep its pretrial version
for the independent repository checks. Verify the exact changed file with
the separately pinned Python verifier and its pretrial cases. Select a
different trial task if the chosen file governs its own acceptance and the
pretrial checks cannot independently verify the change.

Every required hosted PR job must pass on the candidate, including any
changed product test. Retain the successful GitHub Actions run and check for
the canonical PR with the exact enrolled base and reviewed head. Any result
from the changed assertion is supplemental to the independent pretrial
evidence, even if a required job discovers it through `make check`. Record
the workflow path, job, run attempt, trusted Actions app and evaluated
revision. If GitHub evaluated its temporary test merge, verify
that the test merge has those exact base and head parents. This includes
[Dependency review](../.github/workflows/dependency-review.yml), which uses
GitHub's dependency graph for the PR base and head.

Freeze the certification inputs that govern each required hosted job at the
pretrial revision. Include the workflow files, action pins, Makefile targets,
independent check helpers, acceptance policy and fixtures.
For example, the hosted Go checks rely on the Makefile and
`scripts/check_go_boundaries.py` even when the same checks also run locally.
Record successful path comparisons of these inputs from the pretrial revision
to the candidate and to the hosted job's evaluated revision. Select a
different trial task if it alters a frozen certification input.

The hosted release workflow builds the exact protected merge using its
committed inputs. Freeze the hosted release workflow, the distribution build,
inventory and install check scripts, and the helpers and tool pins they use
at the pretrial revision. Record those paths with the evidence. Before
dispatching the hosted release candidate, record two successful Git path
comparisons for the frozen inputs, from the pretrial revision to the exact
candidate and from the pretrial revision to the exact protected merge. For
example, use `git diff --exit-code PRETRIAL TARGET -- PATHS` for each target,
with the recorded commit IDs and paths. Select a different trial task if a
change would replace any frozen hosted input.

Use the verified merge ID as the source revision for the
[release candidate and attestation checks](release-candidate-attestations.md).
Those checks bind the archive and inventory to this source and its hosted build.
The local Git receipt proves the object link only. The live builder run,
reviewer eligibility, protected merge and artifact signatures need the
independent records above.

### 2. Enroll the second real application

The owner's selected second application is Cruuvo. Its code, private repository addresses, credentials, tracker mappings and product rules stay outside this public repository. The factory remains a separate development system; Cruuvo does not acquire a runtime dependency on it.

F27 records passing factory self-development evidence before the second application enters a real run. Then validate that application's enrolled repository set, scoped profiles and acceptance checks. Factory success does not establish another application's toolchain or authority setup. This plan does not enroll or operate on Cruuvo now.

## Tested fixture behavior

The [Temporal integration](fixture.md#local-setup-measurements) runs two repositories with the same local task and submission IDs, both within one project and across projects. The pair admits once per repository, returns separate artifact locations with the same evidence filename, and rejects evidence requests made through the other enrollment.

The [fixed candidate edit drill](candidate-worktree.md#exercise-the-fixed-edit-in-a-disposable-worker) uses two repositories with the same branch, file path and local launch identifiers. It stops one isolated edit while the peer completes, then confirms two distinct scopes can produce the same result bytes without mixing receipts or candidate imports. The original checkouts stay intact. The [detached-child drill](worker-fixture.md#validation-and-remaining-qualification) exercises both layouts against the actual worker. One saturated project leaves the other eligible while host space remains. A full host refuses further work, uncertainty retains a slot, and confirmed cleanup frees it while the peer's original invocation continues.

## Prepared workers and delivery effects

Use the [paired delivery fixture](delivery-fixture.md#reproduce-repository-isolation)
with both project layouts to check gateway approvals, candidate verification
and owner decisions through the normal enrolled workflow. It shares the local
controller services and uses separate scopes, queues, private candidate roots
and owner sockets. The effects and approvals are synthetic.

In the [disposable worker lab](worker-fixture.md#prepare-and-inspect), build
`factory` and `factory-worker` from the same revision. With the keyless
`config.json` and binaries in that lab, run:

```sh
python3 -I scripts/check-prepared-scope.py "$lab"
```

Both prepared workers remain live while the driver checks their exact systemd
workspace mounts and observes each worker's own ordinary home and cache
writes. Each worker's mounted preflight reads its own writes and refuses the
backing path under the masked journal. The receipts confirm the effective
shell, extension, hook and MCP settings and their own terminal stop proofs.
Run the same check with `--probe-peer` for named ordinary read attempts inside
both live worker units. That option builds a temporary test-only worker
with an added preflight probe, preserving the normal runner's sandbox and
mounts. The driver confirms the exact peer files exist before releasing each
probe. In both project layouts the owner reads its own fixture contents,
and the peer open is denied for the checkout marker, Git HEAD, home cache
and harness cache. Both units then complete normally with stop proof.

The harness enables no brokered tools in this profile. General writable native
execution, publication, shared-service access and live provider qualification
continue under their respective issues.

### Installation-wide ownership

New APFS owners record a volume and directory identity. A device number change alone cannot invalidate that pin. Legacy records still require their original device and inode. Preserve a complete offline snapshot before switching versions. Older binaries cannot open a registry containing new APFS pins. [Recovery limits](adr/0028-apfs-repository-identity.md)

The installed `factory` and `factoryd` share one private registry. Before the
first workflow starts, the installed CLI claims the Git common directory for
the enrolled scope and epoch. Two independent commands raced to enroll linked
worktrees under different projects. One project received the original receipt.
The other received a conflict before it created a receipt or workflow. An
independent clone with the same commit enrolled successfully. Restarting the
controller returned the winner’s original run. [Install and recovery procedure](fixture.md#evaluate-installed-repository-ownership)

An already running standalone worker could process its own fixture while the
installed task waited for its designated worker. Starting the installed worker
completed the original submission. Removing the registry or restoring an older
registry file alongside its current lock witness stopped further admissions.
A coherent rollback of the installation and its recovery records requires an
independently retained checkpoint. [Ownership decision](adr/0012-installation-writable-repository-ownership.md)

Both installed delivery layouts also passed with the native Lima builder,
a separate verifier and the local owner socket. In each layout the two
legitimate owners handed off independently restored bundles. Foreign gateway
approval, verifier enrollment and owner decision material were refused.
Both original checkouts stayed unchanged, and each builder used one
synthetic upstream response. [Installed delivery reproduction](delivery-fixture.md#reproduce-repository-isolation)

Installed export was exercised through the normal CLI and owner sockets with
Temporal and the synthetic worker in both project layouts. A matching manifest
and exact run return the scoped redacted record after evidence verification.
Swapped manifests and run IDs fail, even with colliding task and submission
IDs. Partial runs and damaged evidence fail. The separate delivery restore test
distinguishes a recorded bundle hash from observed bundle availability.
[Operator export](operator.md#export-redacted-evidence)

```sh
go test -tags integration -run '^TestInstalledRedactedExportPair$' -count=1 -v ./test/integration
```

The standalone development fixture can still produce private candidates and
local evidence. Beads and Dolt intake remains read-only. GitHub publication
and tracker writes each require a verified external resource identity and a
separate grant.

## Required evidence

| Gate | Passing evidence |
| --- | --- |
| Identity and routing | A and B each admit once despite colliding local IDs. A's retry returns only A; conflicts and ambiguous aliases reject. Source/projection writes stay in the correct store/project. |
| Concurrent isolation | Both jobs make valid progress; cross-scope files, Git, cache, context, evidence and tools deny. F26 proves local cancellation without changing B's lifecycle; F08/F11 add partition/restart and stale-generation refusal. Repeat for repositories in one project. |
| Effects and evidence | Swap repository/run identities on candidate, check, human response, PR and closure receipts; mismatches reject. Correct scoped effects succeed on disposable targets. A's success cannot close B. Qualify real adapters when their capability is selected. |
| Self-development | Pinned factory and a qualified live harness produce meaningful code/test work. Capture independent checks/review of the candidate and its observed protected merge revision. Candidate edits cannot change active authority; missing/failed checks stay visible. |
| Release transition | Build the artifact from that same observed merged revision and record provenance/checksum. It passes the fixed suite, compatible upgrade/rollback and post-activation smoke. Record old/new artifact/configuration identity and state compatibility. |
| Second-target readiness | An independently reviewed qualification record links passing supported scope with no unresolved blocking findings. Then validate the second target's own profile. A task count, documentation merge or claimed success does not establish readiness. |

F26 is qualified for one installation on the tested macOS arm64 host with the
pinned Lima Linux profile, synthetic effects, and the local owner socket.
F27 still requires the protected self-development and release transition.
MCP and shared gateways, direct access, remote hosts, Beads write modes and
extra providers need their own evidence when selected. The first live model route follows [ADR-0011](adr/0011-gateway-first-live-qualification.md). [ADR-0010](adr/0010-lean-release-and-community-planning.md) and the revised plan apply the release simplification: alpha stops at draft/handoff, human protected merge can satisfy F27, and automatic merge is an independent extension.
