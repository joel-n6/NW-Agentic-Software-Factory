# Alpha 2 operational reliability

[Milestone 1](https://github.com/joel-n6/NW-Agentic-Software-Factory/milestone/1)
covers eight issues. A passing local fixture is development evidence.
Record separate measurements for each signed candidate. Never combine
observations from different heads into one successful trial.

## Installation and recovery (#12)

On a clean macOS arm64 host verify both the published Alpha 1 and proposed
Alpha 2 archives using the [attestation procedure](release-candidate-attestations.md).
Retain workflow URL, attempt, source revision, archive and SPDX digests.
Use the [distribution guide](distribution.md) for installation and the
[pinned environment](fixture.md). Run in an empty private evaluation.

```sh
python3 -I scripts/check-distribution-install.py --archive "$archive" \
  --sha256 "$verified_sha256" --temporal "$temporal" --check-doctor --check-console --check-reinstall
```

Require the installed doctor to report `unclaimed` before each enrollment and
`matching-claim` afterwards, with the same Temporal namespace identity.
Require two separate runs, two matching console exports, absent parked
launchers, a distinct new installation and two cold-restored runs. Require
both `restored_review_exports` and `external_review_exports` to equal two.
The fresh installation must start without the parked review records. Preserve
the original installation, Settings, review records and Temporal data as a
unit. Follow the [uninstall procedure](distribution.md#uninstall-and-keep-your-data)
for the separate operator-managed files.

For the transition test, extract each verified archive into a separate
empty private directory. Verify its SHA256SUMS and REVISION against the
attested inputs. Supply the absolute directories, independently verified
revisions and the two program digests from each authenticated checksum file.

```sh
export FACTORY_PREVIOUS_RELEASE="$alpha1" FACTORY_CANDIDATE_RELEASE="$alpha2"
export FACTORY_PREVIOUS_RELEASE_REVISION="$alpha1_revision"
export FACTORY_CANDIDATE_RELEASE_REVISION="$alpha2_revision"
export FACTORY_PREVIOUS_RELEASE_FACTORY_SHA256="$alpha1_cli"
export FACTORY_PREVIOUS_RELEASE_FACTORYD_SHA256="$alpha1_daemon"
export FACTORY_CANDIDATE_RELEASE_FACTORY_SHA256="$alpha2_cli"
export FACTORY_CANDIDATE_RELEASE_FACTORYD_SHA256="$alpha2_daemon"
PATH="$(dirname "$temporal"):$PATH" go test -tags integration -v -count=1 \
  -timeout 150s -run '^TestInstalledReleaseGeneration$' ./test/integration
```

Verify both revisions appear in the log. Without the release variables the
test builds two synthetic revisions. It admits work before stopping the
pollers, checks the same run after upgrade and compares enrollment, evidence
and closed histories after rollback. Both projects must complete new work.
For incompatible releases, stop intake, finish or reconcile pending work and
reservations, stop all pollers and preserve a consistent restore point before
switching. Never roll an older reader onto incompatible records. Restore the
matching state and binaries together, reconcile external effects, then resume.

## Delivery repeatability (#13)

[Alpha 1 evidence](credential-broker.md#first-live-broker-result) records
one synthetic failure before three successes. The worker exited during
profile checking before any gateway request. The discarded error prevents a
root cause determination. A later pass cannot classify that first failure.

Before testing, record macOS arm64, Temporal CLI and server pins, Lima,
Codex and gateway versions from the [delivery fixture](delivery-fixture.md).
Use a clean checkout at the exact attested revision, the credential-free
synthetic route and a private evidence directory outside the checkout.
Predeclare four first attempts in order. Use a freshly started disposable
worker for cold-a and cold-b, then the same running worker for the respective
warm case. Both pairs use Git SHA-1 by default. Each invocation constructs fresh
disposable Git inputs. These labels describe the worker state, not persistence
of an individual repository across runs. Record guest boot identity separately.

```sh
# Set trial_case to cold-a, warm-a, cold-b and warm-b in turn.
python3 -I scripts/check-alpha-repeatability.py "$results" "$lima_home" \
  "$agentgateway" "$archive" "$verified_sha256" "$alpha2_revision" "$trial_case" \
  --settings "$factory" "$settings_dir"
```

For an installation, pass `--settings "$factory" "$settings_dir"` on every
invocation. Use absolute paths to the trusted factory CLI and the directory
used by the console. The runner reads **Settings → Releases & reviews →
Release testing**. Changing the format requires a fresh series. If the
selected settings cannot be read, the trial stops before launch.

For a standalone trial, omit `--settings` and its two paths. To opt in, add `--include-sha256` to
every command in a fresh series, including retries. Only the B pair changes
format. The first invocation records all four formats in `plan.json`.
Keep earlier results with the revision that produced them. Archive checksums
and signed attestations still use SHA-256 in either mode.

Require the expected rejected initial proposal, repaired minutes.py, exact
owner handoff, independent Git restore, unchanged repositories and cold
readback. The expected repair belongs to one trial. The reader records fixed stage labels
as each builder progresses. Each launch starts with `launch_unconfirmed`.
On timeout, the driver receives an interrupt and up to 90 seconds to clean
up before forced termination. Confirm the guest bridge and pollers are gone
before any retry. Raw responses stay out of the trial record. A files_verified
observation without a profile or upstream narrows a recurrence to profile
readback. It does not identify an internal Codex error.

Inspect any timeout or failure before continuing. Reconcile active processes
and reservations before the single allowed diagnostic retry with `--retry`.
Keep every start and result. A start without a result is interrupted and a
missing start is skipped. Publish first-attempt passes out of four and eventual
passes out of four separately. Require four first-attempt passes for a clean
series. Any reproduction requires diagnosis and a regression test before a
new candidate series. Four passes still leave uncertainty about rare failures.

## Current review enforcement (#14)

On December 12, seven milestone issues were closed. [#14](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/14)
remained open. [Test-a #7](https://github.com/joel-n6/factory-publish-test-a/pull/7)
changed only a Markdown file. The existing rules required one human approval,
dismissal of stale approvals, approval of the last push, resolved discussions
and the current fixture check. A separate rule required both review names
from GitHub App 6188555 on the current branch. Neither ruleset allowed bypasses.

| Revision | Evidence at observation | Ordinary GitHub merge |
| --- | --- | --- |
| `5f04fc660870` | [Fixture CI](https://github.com/joel-n6/factory-publish-test-a/actions/runs/49052441628/job/150884428207) and [human approval](https://github.com/joel-n6/factory-publish-test-a/pull/7#pullrequestreview-6316848334), both review checks missing | Blocked |
| Same | [Codex code review](https://github.com/joel-n6/factory-publish-test-a/runs/150923021130) passed, Codex Security missing | Blocked |
| Same | [Codex Security](https://github.com/joel-n6/factory-publish-test-a/runs/150923753766) also passed | Eligible, intentionally left open |
| `1064912b18cf` | [New CI](https://github.com/joel-n6/factory-publish-test-a/actions/runs/49064649091/job/150924002535) passed, prior approval dismissed, neither old review counted | Blocked |
| Same | [Human approval renewed](https://github.com/joel-n6/factory-publish-test-a/pull/7#pullrequestreview-6317549965), both current checks still missing | Blocked |
| Same | [Codex Security](https://github.com/joel-n6/factory-publish-test-a/runs/150950360596) passed, followed by [Codex code review](https://github.com/joel-n6/factory-publish-test-a/runs/150951220157), both from App 6188555 | [Merged at 11f4fae](https://github.com/joel-n6/factory-publish-test-a/commit/11f4faef05241126a506f817ee6b0373779cd55d) |

On macOS arm64, [factory 802ebd7](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/49062428022)
verified the signed first decision, confirmed both published check identities
and rejected reuse after the push. [Factory 3b657d0](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/49064867115)
confirmed the second hold using signed-in reads. It later refused the
[new receipt](https://github.com/joel-n6/factory-publish-test-a/pull/7#issuecomment-7665793889)
because the Connector had also posted a setup notice. GitHub subsequently
recorded both successful checks against the new head before the merge.
The merge commit has the reviewed head as its second parent and the same
Git tree. The earlier approval remains dismissed.

The adapter test `TestReviewGateRejectsGeneralCIAndDuplicateReviewerIdentity`
rejects CI and CodeQL as substitutes for either reviewer. CodeQL substitution
was tested locally. The live trial used fixture CI from GitHub Actions and
two distinct checks from the review App. This record demonstrates stale
review handling for that disposable repository. It does not qualify the
factory's seven-check Solo profile or authorize a rollout. See the
[operator guide](github-draft-observation.md#signed-in-review-reads) for
issuer checks and recovery. Independent human review for F27 remains separate.

For each gate publish revision, platform, relevant fixture versions, outcome
(pass, fail, interrupted or skipped), evidence links and remaining uncertainty.
Keep local paths, credentials and restricted findings out of the public record.

## Development evidence, December 11, 2026

The local macOS arm64 rehearsal used Go 1.27.5, Temporal CLI 1.10.1 and
Server 1.32.2. The initial attempt refused the installed CLI 1.10.2. An early
test submitted after both pollers stopped and failed to confirm admission.
The revised test admitted delayed work before stopping the final poller.

- [Alpha 1 run 48894180757, attempt 1](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/48894180757/attempts/1)
  passed archive checksum, provenance, invocation, SPDX and payload checks.
  The archive SHA-256 was `3d86b3df81c38212862700d2d7d9c7084b3a75b910c7f00aa91f494d922753f3`.
- The transition from Alpha 1 at `bbb5363` to local source build `9ece60c`
  and back passed across two projects. Pending work kept its identity.
  The separate source smoke test verified two console exports and restored
  two original runs after a clean reinstall.
- The disposable draft feedback and cold repair fixtures passed. The
  admission, original and successor histories replayed. The
  [two live PRs](github-draft-observation.md#live-two-repository-publication-trial)
  reached protected merge.
- Signed Alpha 2 installation and repeatability, System broker reboot and
  live required review checks remain unverified by this rehearsal.


## SHA-1 recovery rehearsal

On December 11, 2026, the local macOS arm64 build of
`4b5af1ec4fe20f39936184ba3ff6a4223bc32a7d` produced archive SHA-256
`2e834f912827f9baa5b3ea47879963ac00c98a5c695cf147201430013e6c64b2`.
The first test stopped when the export loop overwrote the installer path.
After isolating archive writes, the revised test passed against the same
binaries. Both original runs were readable after cold recovery. Both project
exports matched byte for byte inside the restored evaluation and in the
separate archive. This exercise used Go 1.27.5 and Temporal CLI 1.10.1 with
Server 1.32.2. Signed candidate testing remains open.

## Funded System broker reboot

On December 12, 2026, two offline macOS 26.6.2 (25G83) arm64 guests ran
the [boot comparison](credential-broker.md#record-the-boot-trial) using the
controller CLI from the [b143dcf candidate](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/49007938686).
Each synthetic pool had a 400 micro-USD limit and one 2 micro-USD reservation
through the guarded ledger transaction. Neither guest contacted a provider.

| System install | Device before → after | First launch after reboot | Funding records |
| --- | --- | --- | --- |
| Legacy `serve` upgraded offline | 16777230 → 16777231 | Keychain readable | Unchanged |
| Fresh `serve-system` | 16777227 → 16777226 | Keychain readable | Unchanged |

Each comparison verified a different boot session, one automatic launch,
no broker desktop login, unchanged artifact pins, controller, broker UID
and saved Settings revision. Separate SHA-256 comparisons covered the
ledger, approvals and independent checkpoint. The old service reported
`broker-upgrade-required` with an enrolled synthetic key and
`broker-unreachable` when stopped. The ad hoc signing change required
synthetic re-enrollment after upgrade. No second enrollment occurred
after reboot. Enrollment used the installed broker interface, without
testing the native prompt or login Keychain mode.

| Artifact | SHA-256 |
| --- | --- |
| Legacy broker | `058b834bcf0cafa7877bfac05cfa62e56fd167e2a311b951b3ed9d2471e65dc5` |
| Tested broker | `b5b488452c0be136816fed1f698698407fa254f1b0c948ae1afe075424fee7b6` |
| Installer | `0853df5653f50084f0096d2d4f22941cbcea5550473c855766d222a4c3bb7dc9` |
| Upgrade after-boot receipt | `f1599aaa745f9fbe31df3f56c2dfecbfe3eae29cf1ae7b495a9404020632dadc` |
| Fresh after-boot receipt | `610ab03332e230f22b54fa661a264cd7dbfd4d6a1dcd118a7ce84c152bb1b543` |

The installer unit test interrupted replacement and required the same
funding proof to resume. The macOS policy tests rejected copied directories,
a changed mapping and stale state. The two funded reboot trials ran without interruption.

## Upgrade recovery and login Keychain

On December 12, 2026, we tested two additional cases in isolated macOS
26.6.2 arm64 guests with Tart 2.43.0 and synthetic credentials. The controller
CLI came from [the b143dcf build](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/49007938686).
Neither trial used a paid provider.

**Interrupted replacement.** In an earlier legacy upgrade, we prevented
replacement of the old helper. Installation stopped with the upgrade marker
present and the broker executable absent. After clearing the simulated fault,
we reran the same installer inputs. Both installed binaries and both service
definitions matched. A comparison of nine retained files, including controller
and guard state, found no change through recovery. That guest had no outstanding
reservations. Its subsequent reboot exposed the directory identity failure
that prompted [ADR-0024](adr/0024-stable-broker-identity.md). The two later funded reboot trials above used the
correction and completed without interruption.

**Login Keychain.** In a separate signed-in session using the tested broker
above, the controller initially reported an unavailable credential. The
enrollment prompt's parent process timed out, so the enrollment exit status
is unknown. The controller independently reported a readable credential
before a LaunchAgent restart and twice after the process ID changed. The broker account
remained signed in throughout this test. Unattended startup
after reboot uses the System broker.

The SHA-256 of the retained login readiness log is
`bcba8be2dd7acdea66cb6b0ba70af7a3c449253fe930119605302cbdc2fc545c`.
