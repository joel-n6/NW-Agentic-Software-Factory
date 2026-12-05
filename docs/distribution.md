# Build the local Darwin arm64 distribution

The archive contains the five macOS arm64 executables, the project LICENSE
and NOTICE, and license and notice texts for the Go runtime and its linked
dependencies, including packages vendored into the standard library. Each executable carries the exact Git commit in its Go build
metadata. The archive also carries `REVISION` and a `SHA256SUMS` for its files.
The adjacent checksum covers the compressed archive.

## Build from clean source

Use a fresh, full checkout of the reviewed commit, Go 1.27.4 for Darwin arm64
and Python 3.11 or newer with zlib. Populate a Go module cache before running
the build. It needs the project modules and the dependencies of the already
pinned `github.com/google/go-licenses/v2@v2.0.1` tool. Running
`go mod download` with the project and `go install` for the pinned tool during
a separate dependency preparation step supplies those caches. The packager uses
that cache with network lookup disabled and builds the extractor in isolated
scratch space.

```bash
revision=$(git rev-parse HEAD)
lab=$(mktemp -d)
lab=$(cd "$lab" && pwd -P)
python3 -I scripts/build-distribution.py --revision "$revision" \
  --mod-cache "$(go env GOMODCACHE)" --out "$lab/distribution"
```

Pass a new directory outside Git checkouts. The build rejects modified, ignored,
untracked and hidden index inputs. It checks out the exact commit into its own
scratch directory, verifies cached modules, normalizes archive metadata and
checks that every packaged executable carries the requested commit and target.
Compare two independent builds with the same Go distribution and zlib version.
The packager fixes gzip compression at level 6 across supported Python
versions. Archive member timestamps, ownership, modes and order are fixed.

## Verify and install

For a hosted candidate, verify the signed build and inventory against the
reviewed revision before unpacking the archive. For a local reproduction,
compare the archive checksum with the independently rebuilt copy.
[Hosted candidate verification](release-candidate-attestations.md)

```bash
cd "$lab/distribution"
shasum -a 256 -c nw-agentic-software-factory-darwin-arm64.tar.gz.sha256
mkdir "$lab/unpacked"
tar -xf nw-agentic-software-factory-darwin-arm64.tar.gz -C "$lab/unpacked"
cd "$lab/unpacked"
shasum -a 256 -c SHA256SUMS
mkdir -m 700 "$lab/installation"
"$lab/unpacked/bin/factory" install --root "$lab/installation" \
  --factoryd "$lab/unpacked/bin/factoryd"
```

The payload's normal entry points use an external Git executable and a configured
Temporal service. Use the [local fixture setup](fixture.md) for the pinned
Temporal development server. Persistent operation requires its separately
configured PostgreSQL and Temporal deployment. The isolated-worker profiles
need the pinned Lima guest and harness described in the [worker guide](worker-fixture.md).
Optional Beads/Dolt or model gateway profiles need their own tools, configuration
and approvals. Fixture and provisioning scripts are available from the same
source revision. The CLI uses explicitly supplied repository pins when assembling
roles and skills.

Archive checksums identify bytes for an independent comparison. Distributed
builds need separately generated SBOM and build provenance associated with the
same archive digest. [Release practices](engineering.md#dependencies-compatibility-and-releases)

## Uninstall and keep your data

This procedure takes a local macOS installation offline and keeps its records.
The example moves a complete SQLite evaluation on the original Mac after its
fixture runs have finished. For an installation with active or uncertain work,
follow the [recovery runbook](postgres-recovery.md#keep-a-complete-recovery-set)
before moving files. If a run awaits owner approval, record its deadline.
Stopping pollers does not extend it. Confirm the remaining decision window
through the restored owner socket before attempting to resume the run.

1. Identify the private directory passed to `factory install --root` and the
   enclosing evaluation directory, if any. Pause submissions and new writes.
   Drain admitted work and active CLI operations, including publication and
   release switches. Reconcile outstanding effects, uncertain worker stops and
   release transitions. Save exact run status while the poller can answer
   queries. For a completed draft repair, save separate successful status
   checkpoints for the original and corrective child. Query the live owner
   socket with `"$install_root/bin/factory" operator status --socket "$operator_socket" --manifest "$manifest" --run-id "$child_run_id"`
   once per child, saving each response separately. [Draft repair](operator.md#repair-a-published-draft)
   For a generation-based install, save the output of
   `"$install_root/bin/factory" release status --root "$install_root"`.
   For a flat install, record the installation ID and
   the SHA-256 of each installed executable against the verified package.
   Keep these checkpoints outside every directory you plan to move. In a
   separate private location, keep the verified archive and its checksum.
   For a hosted build, keep the matching SBOM and attestations there too.
   If review records must outlive Temporal namespace retention, export each
   run's exact parent and child histories before expiry. Keep the exports
   with the checkpoints for offline inspection. `restore-check` reads live
   Temporal histories and cannot use those exports.
2. Stop the installation's pollers, workers and remaining writers. Shut down
   its dedicated Temporal server before moving a SQLite database. If the move
   includes a dedicated PostgreSQL cluster, stop its dedicated Temporal service
   and then shut PostgreSQL down cleanly. Leave shared services running.
3. Move the install root into durable private storage on the same filesystem. For a
   self-contained evaluation, move the whole evaluation directory together.
   This removes the launchers and retained binary generations from their
   original paths and preserves the Git checkouts' filesystem identity. Keep
   the ownership registry and lock, publication journal, enrollment receipts,
   manifests, evidence and candidate bundles with the matching Temporal data.
   Back up data outside the moved directory separately, including any review
   archive or fixture dependencies in temporary storage. Preserve their original
   paths for recovery. [Complete recovery set](postgres-recovery.md#keep-a-complete-recovery-set)
4. Confirm that `bin/factory` and `bin/factoryd` are gone from the original
   install root. If you added shell aliases, PATH entries or service definitions,
   remove those entries. Keep any separate `reviews` directory and any other
   installations in the parent folder. Git checkouts, evidence and databases
   outside the selected directory, shared tools and services, and remote
   repositories and trackers are managed separately.

For example, use the following commands in one shell for a stopped,
self-contained evaluation in an operator-controlled parent directory. Keep other
writers out of the source and destination during the move and restore. Set `evaluation` to the
evaluation directory's absolute path, ending in its directory name. The
example uses its `installed` child. Use `installation` if that is the child
you created. Set `recovery_parent` to an existing owner-only directory on
durable storage outside the evaluation, such as a private directory under
`~/Library/Application Support`. A fixture created under `$TMPDIR` can be
cleaned up by macOS. Use a durable destination on the same filesystem even
for that fixture. Save both printed paths outside temporary storage. If the
volumes differ, Python's `os.rename` fails and leaves the original in place.

```sh
evaluation="/absolute/path/to/your/evaluation"
install_root="$evaluation/installed"
recovery_parent="/absolute/path/to/private/durable/storage"
(
  set -eu
  case "$evaluation" in */|*/.|*/..) exit 1 ;; /*) ;; *) exit 1 ;; esac
  test ! -L "$evaluation"
  test ! -L "$install_root"
  physical_evaluation=$(cd "$evaluation" && pwd -P)
  physical_root=$(cd "$install_root" && pwd -P)
  case "$physical_root" in "$physical_evaluation"/*) ;; *) exit 1 ;; esac
  evaluation=$physical_evaluation
  install_root=$physical_root
  test -x "$install_root/bin/factory"
  test -x "$install_root/bin/factoryd"
  recovery_parent=$(cd "$recovery_parent" && pwd -P)
  case "$recovery_parent" in "$evaluation"|"$evaluation"/*) exit 1 ;; esac
  saved=$(mktemp -d "$recovery_parent/.factory-uninstall.XXXXXXXX")
  python3 -c 'import os, sys; os.rename(*sys.argv[1:])' "$evaluation" "$saved/evaluation"
  printf 'Original directory: %s\n' "$evaluation"
  printf 'Recovery directory: %s\n' "$saved"
  test ! -e "$evaluation"
  test ! -x "$install_root/bin/factory"
  test ! -x "$install_root/bin/factoryd"
)
```

The uninstall is complete when the launchers are gone from their original
paths. Keep the recovery directory private and intact. A sibling `reviews/`
directory stays in place. Reviews stored inside the evaluation move with it.
The rename preserves the Git directories' device and inode numbers. A copied
checkout can invalidate an existing ownership claim.

Keep the evidence root and enrollment intents. Retire only an individual
terminal run's evidence and snapshot after the owner checks shared references,
retention and outstanding obligations. Deleting those files prevents later
verification of that run. Test an independent backup before relying on it to
preserve records. [Evidence retention](postgres-recovery.md#decide-when-evidence-may-be-deleted)

To start fresh, repeat [Verify and install](#verify-and-install) from the
separately saved archive into an empty private directory and enroll fresh fixtures.
This creates a new installation ID. To recover the old runs, return the saved
directory to its original path and restore the matching data together. Check
that the original path is vacant first. If you tested a clean install there,
stop and move that install aside as a whole before returning the saved
directory. Use the two physical paths printed during the uninstall.

```sh
evaluation="/absolute/path/to/the/printed/original/directory"
saved="/absolute/path/to/the/printed/recovery/directory"
(
  set -eu
  test -d "$saved/evaluation"
  test ! -L "$saved/evaluation"
  test ! -e "$evaluation"
  test ! -L "$evaluation"
  python3 -c 'import os, sys; os.rename(*sys.argv[1:])' "$saved/evaluation" "$evaluation"
)
```

For a generation-based install, compare release status with the saved ID,
generation and binary hashes. For a flat install, verify the original CLI and
daemon against their saved hashes and installation identity. Restart only
the dedicated services you stopped, PostgreSQL first if applicable, then
Temporal at the enrolled address. For a running shared Temporal service, use
its existing address and namespace. If inspecting a shared backup, isolate
the restored service at the original enrolled address and namespace. A
different host with copied repositories supports history inspection only.
Installed verification also requires the original Git common directory at its
enrolled path with the same device and inode. [Isolated restore procedure](postgres-recovery.md#keep-a-complete-recovery-set)

Set `install_root` to the restored installation. With pollers still stopped
and the original histories available from Temporal, run
`"$install_root/bin/factory" restore-check` for each saved `SUCCEEDED` run.
Supply its `--enrollment`, `--receipt`, `--manifest` and `--checkpoint`.
For a delivery manifest, also supply the absolute `--candidate-root`.
Omit that flag for the deterministic two-project fixture. Inspect original
histories for other outcomes. Resume writers after the expected records
match and outstanding work is reconciled. [Delivery verification](postgres-recovery.md#inspect-a-completed-delivery-after-restart)
[Installation recovery](fixture.md#evaluate-installed-repository-ownership)

## Exercise the installed archive

From a checkout of the same reviewed revision, run the following check with
Python 3.12 or newer and Temporal CLI 1.10.1 (embedded Server 1.32.2). Set
`expected_sha256` to the archive digest you verified above. The check runs
the archived executables from a fresh directory with an empty home and system
Git. It starts a disposable loopback Temporal service, enrolls two repositories
in separate projects, runs the same local task ID in both, and checks each
result against its enrollment. It then stops the service and both pollers.

```sh
python3 -I scripts/check-distribution-install.py --archive "$lab/distribution/nw-agentic-software-factory-darwin-arm64.tar.gz" \
  --sha256 "$expected_sha256" --temporal "$(command -v temporal)"
```

The JSON receipt reports the archive digest, installation verification and
the count of independently completed project runs. The check invokes the
installed CLI and daemon through their normal entry points and compares the
selected executables with the original inputs. A generation-based installation
also reports the verified generation and its executable hashes in
`release_generation`. The check follows the exact binary aliases on earlier
signed flat installations. Live model use, persistent recovery and factory
self-development have separate qualification gates.
[Implementation plan](implementation-plan.md)

Add `--check-owner-socket` to inspect both completed tasks through their
installed daemons. Each socket must list only its project’s task and return
the exact submitted run. To check access from another account on a disposable
Mac, use `--check-other-user` instead. The install runs under your ordinary
account. The probe requires noninteractive permission to run the system Ruby
as the built-in `nobody` user. Both application socket directories stay at
`0700` and their sockets at `0600`. The second user must connect to a public
control socket and receive `EACCES` at each private socket. The owner then
rechecks the original socket identities, work lists and task results. This
exercises the filesystem boundary before the daemon receives a request.

The same check accepts `--factory-bin DIR` in place of the archive and its
checksum when testing a source build. Its receipt records both executable
hashes. The [macOS installation workflow](../.github/workflows/macos-operator.yml)
uses this mode on a standard hosted runner. Repository branch pushes exercise
the second account. When a branch changes the install check, it also tests
the default branch’s executables with the revised check and records their
hashes for comparison with a release inventory. Fork pull requests exercise
the owner socket.
