# Rehearse PostgreSQL recovery locally

This opt-in F11 drill uses two synthetic repositories on one macOS arm64 host. It requires the factory source revision that contains `factory restore-check`, the pinned Go toolchain, Git with SHA-256 support, Python 3.11 or newer, and PostgreSQL 18.7 tools. It starts a fresh database as the current unprivileged user and requires no service accounts, provider credentials, or connection to an existing database.

From the factory checkout, build the CLI and poller, then supply the absolute directory of the PostgreSQL 18.7 tools:

```sh
go build -o bin/ ./cmd/factory ./cmd/factoryd
python3 -I scripts/check-postgres-restore.py \
  --factory-bin "$PWD/bin" \
  --pg-bin /absolute/path/to/postgresql-18.7/bin
```

The script downloads the official macOS arm64 Temporal Server and SQL Tool 1.32.3 archive and the Temporal CLI 1.10.2 archive. It checks the fixed published SHA-256 hashes before extracting the three tools. Use `--server-archive` and `--cli-archive` to use locally cached copies with the same verification. Allow a little over 1 GB of temporary disk space for the tools, database, and physical copies. [Temporal Server release](https://github.com/temporalio/temporal/releases/tag/v1.32.3) · [Temporal CLI release](https://github.com/temporalio/cli/releases/tag/v1.10.2)

The script stops the poller, Temporal, and PostgreSQL before copying the entire database directory. It restores two separate copies on loopback and keeps the original synthetic evidence files, enrollment receipts, and checkpoints for comparison. [PostgreSQL file system backup guidance](https://www.postgresql.org/docs/18/backup-file.html)

- The newer copy recovers both exact parent and child identities and the checksummed artifact without starting a factory poller. Swapping the receipts or the checkpoints between repositories returns `conflict`.
- The older copy contains both parent enrollments and predates the tasks. Both restore checks return `missing_lineage`. The script reads the parents' histories before and after the refusal to verify they were unchanged.

The only success output is a compact JSON receipt with the tested versions, run identities, artifact checksums, and refusal codes. The script uses a private temporary directory, generates a disposable database password, stops owned processes, and removes its temporary files. If a restore check is unconfirmed, keep the original inputs and disable affected automation until the operator reconciles the exact lineage.

This rehearsal uses the local TCP trust boundary for Temporal and a private PostgreSQL cluster. The basic drill tests a cold physical copy with retained evidence. The installed pending-review drill below also restores both projects’ evidence and candidate files from backup.

## Inspect a completed delivery after restart

Keep the enrollment, receipt, original task manifest, and a separately saved
successful `factory status` response. Keep the scoped evidence directory and
managed candidate snapshot store with the recovery inputs. Restart Temporal
with the recovered state and leave the factory pollers and guests stopped.
For an installed enrollment, use the recovered installation's `factory`
launcher after checking its release selection against the recovery checkpoint.

```sh
factory restore-check --enrollment "$enrollment" --receipt "$receipt" \
  --manifest "$manifest" --checkpoint "$checkpoint" \
  --candidate-root "$candidate_root"
```

The command verifies the enrollment and the exact child start and completed
close in persisted Temporal history. It also requires the parent's recorded
completion to match that child result. It checks the retained handoff,
clarification when required, and the exact final approval and findings. It
restores the reviewed Git bundle into a temporary independent object store,
then compares its size, checksum and candidate tree with the recorded handoff.
This requires the original source worktree with its pinned base and the
retained managed snapshot records. The independent object store is created
in system temporary storage, outside the recovery inputs.

The returned admission describes the existing successful handoff. Missing
lineage, incomplete delivery, changed evidence or a changed snapshot makes the
check fail. Keep affected automation stopped while the failure is reconciled.
The command reads persisted history directly and requires no workflow query,
guest, model credential or active worker.

Reproduce this path after a full restart of the disposable SQLite-backed
Temporal server. The test uses synthetic builder and verifier activities,
an actual Git proposal and snapshot, and retained approval and handoff
evidence. It exercises delivery with and without clarification, and refuses a
tampered bundle, missing or changed approval findings, tampered evidence and
a missing recorded child.

```sh
go test -tags integration -run '^TestColdDeliveryRestore$' -count=1 -v ./test/integration
```

## Rehearse physical recovery of a completed delivery

Use the same pinned PostgreSQL tools and verified Temporal archives. Build the
credential-free integration test and supply it to the existing drill:

```sh
go test -c -tags integration -o bin/factory-restore-fixture ./test/integration
python3 -I scripts/check-postgres-restore.py \
  --factory-bin "$PWD/bin" \
  --pg-bin /absolute/path/to/postgresql-18.7/bin \
  --delivery-seed "$PWD/bin/factory-restore-fixture"
```

The drill completes one synthetic delivery using the same fixture as the
SQLite restart test. It retains a PostgreSQL copy made after parent enrollment
and a second copy made after the handoff. The newer copy returns the original
candidate and bundle with zero polling workers. It also refuses a changed
candidate checkpoint or a missing retained approval. The older copy retains
the parent and reports
`missing_lineage` for the absent child. Both checks leave the restored history
unchanged. The JSON receipt contains identities and checksums from synthetic
work.

## Rehearse an installed delivery waiting for owner review

Use a dedicated disposable worker guest and the same pinned gateway binary
as the [supervised delivery fixture](delivery-fixture.md). The drill invokes
the real installer, creates two separate synthetic projects, and uses the
generated `factory` and `factoryd` commands. The builder and verifier run in
Lima. The gateway uses only the local synthetic Responses peer and fixture
credentials.

```sh
python3 -I scripts/check-postgres-restore.py \
  --factory-bin "$PWD/bin" \
  --pg-bin /absolute/path/to/postgresql-18.7/bin \
  --server-archive "$verified_temporal_server_archive" \
  --cli-archive "$verified_temporal_cli_archive" \
  --pending-lima-home "$disposable_lima_home" \
  --pending-gateway-bin "$agentgateway"
```

To run the same drill with a release candidate, first follow the hosted
candidate verification guide and unpack the verified archive. Run the
command below from the factory checkout that contains this drill. Point
`unpacked` at the archive contents and `verified_spdx` at the SPDX file
matched to the signed attestation. [Verify the candidate and its inventory](release-candidate-attestations.md)

```sh
python3 -I scripts/check-postgres-restore.py \
  --factory-bin "$unpacked/bin" --packaged-sbom "$verified_spdx" \
  --pg-bin /absolute/path/to/postgresql-18.7/bin \
  --server-archive "$verified_temporal_server_archive" \
  --cli-archive "$verified_temporal_cli_archive" \
  --pending-lima-home "$disposable_lima_home" \
  --pending-gateway-bin "$agentgateway"
```

The packaged mode matches four executables to the supplied SPDX inventory
before running them, then compares the executables selected by the installed
launchers with the same pins. It uses those programs for the preview and the
delivery. The receipt records the packaged and installed executable hashes,
the inventory hash, and the release generation when present. Signature
verification is a separate step before the drill.

The drill takes a cold database copy after enrollment and a second copy
when project A awaits review and B has handed off its candidate. With the
services and pollers stopped, it also copies both evidence directories and
both candidate stores. It records relative paths, file sizes, hashes and
permission modes, then moves the originals aside. The restored files occupy
new filesystem objects at the enrolled paths.

The older database lacks both task histories. The drill keeps the pollers
stopped. With the current backup restored, it checks both parent and child
histories. The completed project must return `evidence_lost` while its final
evidence directory is missing and `unknown` while its candidate snapshot
directory is missing. Replacing each from backup restores the exact saved
result before polling resumes.

The owner then starts the original installed pollers, verifies A’s pending
candidate through its socket, and approves it. Only handoff and evidence
writing run. B’s histories, both synthetic reservations and all four worker
receipts retain their original values.

This same-host drill preserves the enrolled Git checkouts, installation
registry and witness, worker journals and spend ledger. Recovery of those
stores, an active worker, or a complete host loss still needs separate
evidence.

The two-repository publication rehearsal separately recovered completed
handoffs from an archive of the installed programs, ownership and publication
state, SQLite history, evidence, and candidate stores. Restore preserved
the exact executable modes and reused the original enrolled Git checkouts.
Both approved bundle digests matched with the pollers stopped. A copied
checkout at the same path and base commit was refused in each repository
because its Git common directory had a new filesystem identity. Recovery
with replacement checkouts requires ownership reconciliation before resuming
repository effects. [Ownership decision](adr/0012-installation-writable-repository-ownership.md)

### Restore results for the signed `bbb5363` archive

On December 11, 2026, the three PostgreSQL drills on this page passed on their
first attempts. They used the executables from the signed macOS arm64 archive
for protected revision `bbb5363`, PostgreSQL 18.7, Temporal Server 1.32.2 and
Temporal CLI 1.10.1. The archive has SHA-256
`3d86b3df81c38212862700d2d7d9c7084b3a75b910c7f00aa91f494d922753f3`.
[Candidate verification](release-candidate-attestations.md)

| Drill | Observed result |
| --- | --- |
| Basic restore of two repositories | Both tasks and their artifacts were recovered with no poller running. The older copy returned `missing_lineage` for both. Swapped receipts and checkpoints returned `conflict`. |
| Completed delivery | The candidate and bundle matched with zero pollers. A changed checkpoint returned `conflict`, and missing approval evidence returned `evidence_lost`. A test binary built from the same revision created the delivery. |
| Installed delivery waiting for owner review | Project A resumed after the restore and handed off its candidate. Project B was unchanged. Two synthetic reservations and four worker receipts were retained. Four packaged executables matched the SPDX inventory, and the installed `factory` and `factoryd` matched the same hashes. |

All work was synthetic, on one Mac, with no provider request. Losing the whole
host, restoring onto another machine and recovering an active worker were not
tested.

## Rehearse delivery history compatibility across revisions

Before changing the active worker, replay representative histories with both
the prospective release and the intended rollback source. The credential-free
delivery fixture uses the pinned loopback Temporal server and synthetic
activities. It captures a child waiting for owner review, a completed handoff,
and the corresponding admission history, each with and without clarification.
Replay uses the original workflow and run IDs and executes no activities. The
normal cold-restore test also replays the completed child and its parent.

Use two disposable source checkouts pinned to the revisions being compared.
Use the same test instrumentation in both. For protected revisions on either
side of the delivery plan wait change, `d272100` and `65b9fc8`, the original
`delivery_restore_test.go` is identical. Copy the
two instrumented files `test/integration/delivery_restore_test.go` and
`test/integration/delivery_replay_test.go` into each disposable checkout.
For another revision, confirm that any port of the test changes leaves the
workflow, worker, and storage code at the pinned source revision.

```sh
old=/absolute/path/to/rollback-source
new=/absolute/path/to/prospective-source
state=$(mktemp -d)
mkdir -m 700 "$state/old" "$state/new"

FACTORY_TEST_DELIVERY_REPLAY_CAPTURE="$state/old" \
  go -C "$old" test -tags integration -run '^TestColdDeliveryRestore$' -count=1 ./test/integration
FACTORY_TEST_DELIVERY_REPLAY_CAPTURE="$state/new" \
  go -C "$new" test -tags integration -run '^TestColdDeliveryRestore$' -count=1 ./test/integration
FACTORY_TEST_DELIVERY_REPLAY_INPUT="$state/old" \
  go -C "$new" test -tags integration -run '^TestReplayDeliveryHistories$' -count=1 ./test/integration
FACTORY_TEST_DELIVERY_REPLAY_INPUT="$state/new" \
  go -C "$old" test -tags integration -run '^TestReplayDeliveryHistories$' -count=1 ./test/integration
```

Record each source and instrumentation revision, the captured history
checksums, and both replay results. Keep the files in private storage.
Histories contain serialized workflow inputs and results. Use disposable
fixture inputs for shared qualification records.

On December 7, 2026, clean checkouts of `e7b3757b` and protected `main`
at `5c0e68a` each captured six ordinary delivery histories and three
post-draft repair histories. Each checkout replayed all nine histories from
the other source using its own unmodified test driver. All 18 synthetic
histories and their checksums were retained in the local recovery set.
This exercise covers Temporal replay. Worker compatibility and release
activation still require their own evidence. [Signed Mac evaluation](release-candidate-attestations.md) · [Protected source](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/5c0e68adadf728beb3c4ca311dad4a8aef415e94e3f204037a1ed7a4a63b0a4d)

This rehearsal covers the fixed delivery profile common to both sources.
Plan waits on the generalized public-file route, worker and effect journals,
and actual artifact activation require their own compatibility evidence or
a drain before switching revisions. The [factory adoption contract](repository-isolation.md#1-the-factory-develops-the-factory)
also requires the observed protected merge, its exact artifact and post-activation smoke.

## Keep a complete recovery set

Configure at least 72 hours of Temporal namespace retention. Normal history
expiry is measured from workflow close. The controller checks the configured
minimum when it opens the namespace. An enrollment can admit 128 submissions
during an epoch of at most 24 hours. Expiry blocks submission and exact
retries. Inspection depends on the original history and the evidence it names.
Namespace retention does not remove factory files. Choose local evidence and
backup retention together according to how long a run must remain inspectable.
[Admission limits and retry behavior](fixture.md#retry-and-recovery-rules)

1. The installation owner pauses new submissions, stops pollers and other
   writers, and finishes any release transition. Use the
   [worker recovery procedure](worker-fixture.md) to account for running or
   uncertain launches. A stopped poller proves only that the poller stopped.
2. Save the exact status JSON for each run you expect to recover. For an
   installed run waiting for owner approval, retain its original parent and
   child histories as well as the reviewed candidate, approvals already
   recorded, worker stop receipts and spend ledger. The rehearsal above
   covers that wait after confirmed worker stops. Record the installation,
   enrollment and child identities, backup generation, component versions
   and the checksums needed for comparison. For a generation-aware
   installation, save the output of
   `factory release status --root "$installation"` with the checkpoint. It
   identifies the active generation, its predecessor and both executable
   digests. Keep the checkpoint
   independently of the backup under the installation owner's access
   control. Local checks can miss a coherent rollback of all copies.
3. Copy the whole stopped PostgreSQL cluster using the physical procedure
   exercised above. The drill uses one database directory. Include all
   tablespace and WAL locations if the cluster spans directories or disks.
   Copy the entire matching installation directory as one unit. Preserve
   file contents, ownership, permissions, configuration paths and symbolic
   links. Keep provider credentials in their separate custody and backup
   process. [PostgreSQL physical backup guidance](https://www.postgresql.org/docs/18/backup-file.html)
4. Restore into an isolated environment with pollers stopped. Check
   `factory release status --root "$installation"` against the independent
   checkpoint before resuming a generation-aware installation. Run the
   documented `restore-check` against each expected success. For the
   tested installed owner wait, verify the exact parent and child histories
   against the independent checkpoint before restarting the original
   pollers. Check the same candidate and its remaining decision window
   through the owner socket before submitting a decision. Keep other
   pending states, including active or uncertain workers, paused for
   separate reconciliation. Installed admission refuses a copied repository
   under a claim for its prior filesystem identity. Keep affected automation
   paused whenever required history, ownership, effects or files cannot be
   confirmed.

| Keep with the recovery set | What it lets the owner verify |
| --- | --- |
| For a post-draft repair, retain both successful child checkpoints and Git bundles, the common admission history, and the private owner correction in the evidence store | Restore the original handoff, then the successor. The successor checks its original handoff evidence, the exact owner decision and its immediate Git parent. Record independent digests for both handoffs. Keep the repair-capable executable pair to inspect this history. [Owner procedure](operator.md#repair-a-published-draft) |
| Whole installation directory, including the fixed launchers, the relative `bin/current` link, retained `bin/releases` directories, the `release-generation` marker, `writable-ownership.json`, and `writable-ownership.lock` | The exact active pair and retained rollback lineage, along with the same writable owner and enrollment. Preserve the marker and ownership witness contents and permissions after the installed processes stop. Older flat installations require their original binaries and alias links. [Release selection](fixture.md#switch-the-installed-release) |
| Original source checkout and pinned base, enrollment config, active receipt and scoped bootstrap intent, and exact task manifest | The identity that Temporal admitted, including its namespace and run. A new checkout or epoch cannot stand in for missing lineage. |
| Scoped evidence root, including approval and clarification records, plus the managed candidate snapshot store for deliveries | Evidence bytes and the Git bundle that the completed child recorded. A success or `handed-off` status records the decision; independently checking the files establishes availability. |
| The installation's `draft-publication.json` and `draft-publication.sha256` files, reviewed publication intent, separate branch and draft approvals, their byte digests and creation or readback receipts | The exact reserved branch and draft attempts. Compare the publication journal and its witness with an independent checkpoint, then inspect unresolved branch and draft effects through the original intent. Restoring both files from an older backup can restore consistent bytes and still lose the latest attempt. [Draft recovery](github-draft-observation.md#read-back-a-previously-requested-draft) |
| Applicable worker and capacity journals, guest launch evidence, spend ledger and dispatch references | Outstanding execution, slots and spend. The pending-review drill retains these records and checks that verified stop receipts and synthetic reservations stay unchanged. Recovering these stores independently is a separate operation. |

## Decide when evidence may be deleted

Keep the original records for any active, waiting, uncertain, or unreconciled
run. This includes launches with unknown stop proof and provider requests
whose effects or spend are still unresolved. Keep the ownership registry and
its witness for the whole installation. An expired enrollment, removed
workspace, or elapsed history retention does not release a repository claim,
clear a reservation, or authorize a new run.

After reconciling a terminal run, the installation owner may retire its
private evidence and snapshot only after the retention period and any review,
handoff, or recovery obligations have ended. Confirm the exact enrolled scope,
check for shared references, and apply the same schedule to copies. Do not
delete the evidence root, which may contain several scopes and their
enrollment intents. The factory has no evidence garbage collector, scoped
purge command, or owner-rotation command. Deleting retained files prevents
subsequent full verification. Deleting Temporal history alone leaves local
files in place, and a recorded successful decision can outlast its artifact.
Use the [disposable deletion drill](fixture.md#local-setup-measurements) to
verify that missing history refuses a replacement.

## Reproduction and release scope

| Profile | Pinned or observed components and exercised boundary |
| --- | --- |
| Development and installed ownership | Go 1.27.4. Temporal CLI 1.10.1 with embedded Server 1.32.2 and SQLite. Observed on macOS 27.2.1 arm64. The installed enrollment uses system Git 2.54.0 in the measured host. The installed regression covers local ownership, exact replay and queue separation. [Local fixture](fixture.md) |
| Persistent recovery rehearsal | macOS arm64, Temporal Server and SQL Tool 1.32.2, CLI 1.10.1, PostgreSQL 18.7, and Python 3.11 or later for the drill. The installed pending-review drill recovers PostgreSQL and both projects’ evidence and Git candidate stores on the same host. The basic drill retains evidence in place. |
| Isolated native route | The exercised worker uses Lima 2.2.1 with VZ, the digest-pinned Ubuntu 24.04 arm64 guest image, and Codex 0.173.0. The live trial adds Agentgateway 1.8.0 in a separate Linux custodian and uses one reviewed OpenAI task. [Worker fixture](worker-fixture.md) · [Live route](model-gateway-fixture.md#first-live-gateway-result) |

The [signed macOS evaluation candidate](release-candidate-attestations.md)
records its source, archive checksum, and dependency inventory. The
[alpha milestone](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/43)
tracks end-to-end support. Recovery after
losing all local state, upgrading persisted state, or restoring a running
or uncertain worker remains separate qualification. [Release practices](engineering.md#dependencies-compatibility-and-releases)

### What the persistent host services cost in the two-repository fixture

Two fresh installations of the signed `9af7270` archive each enrolled two
projects, started one poller per repository, and completed two deterministic
tasks. Both runs stopped the services, copied the PostgreSQL directory to a
backup, restored it to a fresh path, and verified both original task records
and their evidence with the pollers stopped. The host was a 10-core Apple M4
with 16 GiB of RAM on macOS 27.2.1. The measurements used the persistent
recovery versions above and locally cached, digest-verified tool archives.

| Wall-clock observation | First installation | Second installation |
| --- | ---: | ---: |
| Install the packaged CLI and daemon into an empty root | 0.55 s | 0.33 s |
| Stage cached Temporal tools, initialize PostgreSQL and set up both schemas | 2.53 s | 2.57 s |
| Start Temporal and wait for cluster health | 0.91 s | 1.07 s |
| Create the namespace, prepare two repositories and enroll both | 0.83 s | 1.05 s |
| Start both pollers, submit two tasks and observe both completions | 11.03 s | 11.17 s |
| Copy the stopped PostgreSQL directory to backup | 0.36 s | 0.35 s |
| Copy from backup, start both services and verify both original tasks | 1.01 s | 1.03 s |

At approximately 3, 6 and 9 seconds after task completion, the sum of process
resident sizes was 414.1–414.5 MiB in the first run and 497.4–497.6 MiB in
the second. The samples included Temporal Server, PostgreSQL and its children,
and the two factory pollers. Summing RSS can count shared pages more than once.
The stopped PostgreSQL directory occupied 74.8 and 74.7 MiB respectively,
as reported by `du -sk`.

These observations cover the host control services with two completed tasks.
Downloads, Lima guests, model inference and active human setup time were outside
the measurement. A larger history or an off-host restore needs its own measurement.
[Signed build and two-project install](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47027277796/attempts/1)

### Rebuild and verify the local bootstrap

Two clean checkouts of protected revision
`c6889d88c9f3aca3f632dee06552c9a3bf632ec079d3e963bfd305a7e9f27a48`
produced matching binary hashes on macOS arm64 with Go 1.27.4, separate Go
build caches, and a shared verified module cache. From a clean checkout of
the revision under review, use the pinned Go distribution and a populated
module cache. Build outside the checkout. The installation check below
uses a generation-aware build.

```sh
set -eu
umask 077
test "$(go version)" = 'go version go1.27.5 darwin/arm64'
test -z "$(git status --porcelain --untracked-files=all)"
revision="$(git rev-parse HEAD)"
out="$(mktemp -d)"
out="$(cd "$out" && pwd -P)"
mkdir "$out/bin" "$out/cache" "$out/installation"
printf '%s\n' "$revision" > "$out/REVISION"

export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
export GOOS=darwin GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=0 GOCACHE="$out/cache"
go mod verify
go build -trimpath -buildvcs=true -mod=readonly -o "$out/bin/" \
  ./cmd/factory ./cmd/factoryd ./cmd/factory-worker ./cmd/factory-beads ./cmd/factory-spend-authz
(cd "$out/bin" && shasum -a 256 factory factoryd factory-worker factory-beads factory-spend-authz) > "$out/SHA256SUMS"
for name in factory factoryd factory-worker factory-beads factory-spend-authz; do
  go version -m -json "$out/bin/$name" > "$out/$name.build.json"
  go version -m "$out/bin/$name" | awk -v want="vcs.revision=$revision" '
    $1 == "build" && $2 == want { revision = 1 }
    $1 == "build" && $2 == "vcs.modified=false" { clean = 1 }
    END { exit !(revision && clean) }
  '
done

"$out/bin/factory" install --root "$out/installation" --factoryd "$out/bin/factoryd" > "$out/install.json"
"$out/installation/bin/factory" release status --root "$out/installation" > "$out/installed-release.json"
python3 - "$out" "$revision" <<'PY'
import json
from pathlib import Path
import sys

output = Path(sys.argv[1])
install = json.loads((output / "install.json").read_text())
selected = json.loads((output / "installed-release.json").read_text())
checksums = {
    name: digest for digest, name in
    (line.split() for line in (output / "SHA256SUMS").read_text().splitlines())
}
if (
    selected["installation_id"] != install["installation_id"]
    or selected["generation_sha256"] != install["generation_sha256"]
    or selected["revision"] != sys.argv[2]
    or selected["factory_sha256"] != checksums["factory"]
    or selected["factoryd_sha256"] != checksums["factoryd"]
):
    raise SystemExit("the active installation differs from the verified build")
PY
```

Repeat the build from a second clean checkout of the same revision and compare
the two `SHA256SUMS` files. The same-revision check precedes installation.
The installer copies the controller and poller into the selected generation.
The Lima supervisor, optional Beads intake and optional gateway spend guard
remain separate host binaries.

The local checksums and embedded Go module metadata describe the payloads
built here. A distributed release requires a complete SBOM and signed build
provenance bound to the shipped digests. [Release practices](engineering.md#dependencies-compatibility-and-releases)
