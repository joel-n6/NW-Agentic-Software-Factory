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

Uninstalling the macOS package removes its launchers from their installed
paths. Moving the stopped install root intact also preserves the installation
ID, ownership registry, publication journal and binary generations. The worked
example takes a whole two-project SQLite evaluation offline after both
deterministic fixture runs have succeeded. Those runs use no live provider,
candidate delivery or GitHub publication. Recovery uses the original Mac.
Use a [manually installed fixture](fixture.md#evaluate-installed-repository-ownership)
in a directory you retain, with separate project checkouts and one installed
poller per enrollment. The automated archive smoke test below removes its
temporary installation when it exits.

1. Locate the directory passed to `factory install --root`. For each enrolled
   checkout, run `/usr/bin/env -i /usr/bin/git -C "$checkout" rev-parse --path-format=absolute --git-common-dir`
   and resolve the physical directory. Use the absolute enrolled checkout path
   and compare the result with the installation's recorded ownership claim.
   Resolve any mismatch before moving files. A linked worktree can point outside the
   checkout. Record its physical path and macOS device and inode numbers
   (`stat -f '%d:%i' "$common_dir"`). Preserve each **original** Git common directory. If an external
   one lives in temporary storage, arrange a durable same-filesystem move and
   return to its original path before recovery. Coordinate that move with every
   worktree that uses it. A file backup cannot preserve its inode.
2. Pause submissions, drain admitted work and finish all writes, including
   releases and publication. While the pollers still answer, save each run's
   status JSON. For a generation-based layout, save the output of
   `"$install_root/bin/factory" release status --root "$install_root"`.
   For an older flat layout, record the installation ID from the installed
   receipt and hash both launcher targets with
   `shasum -a 256 "$install_root/bin/factory" "$install_root/bin/factoryd"`.
   Keep checkpoints and the verified archive, checksum and any matching SBOM
   and attestations in durable private storage outside the move.
   Use the [recovery runbook](postgres-recovery.md#keep-a-complete-recovery-set)
   for pending work, repaired drafts or persistent deployments before uninstalling.
   A repaired draft needs separate original and corrective child checkpoints
   from the live owner socket (`factory operator status` with each child's
   `--run-id`). An outstanding owner decision has its own [pending-review recovery procedure](postgres-recovery.md#rehearse-an-installed-delivery-waiting-for-owner-review).
   Record the child's decision window using `factory operator list` while
   its owner socket is available. After restoring matching state, compare the
   exact parent and child histories with pollers stopped. Restart the original
   installed poller to reopen the owner socket, then use `factory operator list`
   to confirm the exact child and remaining window before issuing a decision.
   If the installation ever attempted a branch push or draft PR, independently
   checkpoint its publication journal and witness, reviewed intents, separate
   branch and draft approvals with their reviewed SHA-256 digests, and all
   creation or readback receipts. Retain these through reconciliation even
   when the enrollment expires. Before
   enabling any writers, compare the restored journal and witness with the
   checkpoint and reconcile remote attempts using the [publication readback procedure](github-draft-observation.md#read-back-a-previously-requested-draft).
   Workflow verification alone cannot confirm a GitHub write.
   Check the retention deadline of each closed history before parking the
   fixture. The namespace retention clock runs from workflow close, even while
   Temporal is stopped. An intact restored database can lose expired histories
   when Temporal restarts. Schedule live verification while both original
   parent and child histories will still be served. For longer offline review,
   export them before shutdown or expiry and keep the exports with the
   checkpoints. `restore-check` cannot use offline exports.
3. Stop this installation's pollers, workers and remaining writers. For the
   example, shut down its dedicated Temporal server with its SQLite database.
   Check the actual storage paths of all databases and services before moving
   either root. Stop if the move would include files used by any running
   service, including a shared database. Leave shared services in place.
   The whole-tree example requires both original repositories, their Git common
   directories, the database, enrollment records, manifests and evidence to be
   under a directory dedicated to this evaluation.

For an install with separate storage, inventory and preserve its **complete**
external recovery set before moving either tree. Include the stopped SQLite
database or consistent service backup, repositories and original Git common
directories, enrollments, manifests, evidence, journals, candidate bundles
and review records. Record the physical paths and ownership identities.
Move temporary originals to durable private storage on the same filesystem
and retain the mapping back to their original paths. Test independent backups
of the records you intend to retain. Once the external set is accounted for,
move only the stopped install root. Recover that root and its matching
external set together. [Complete recovery set](postgres-recovery.md#keep-a-complete-recovery-set)

For example, use the following commands in one shell for a stopped,
self-contained evaluation in an operator-controlled parent directory. Keep other
writers out of the source and destination during the move and restore. Set `evaluation` to the
evaluation directory's absolute path, ending in its directory name. The
example uses its `installed` child. Use `installation` if that is the child
you created. Set `recovery_parent` to an existing private directory you own
(mode 0700) on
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
  test "$(stat -f '%u:%Lp' "$recovery_parent")" = "$(id -u):700"
  saved=$(mktemp -d "$recovery_parent/.factory-uninstall.XXXXXXXX")
  python3 -I -S -c 'import os, sys; os.rename(*sys.argv[1:])' "$evaluation" "$saved/evaluation"
  printf 'Original directory: %s\n' "$evaluation"
  printf 'Recovery directory: %s\n' "$saved"
  test ! -e "$evaluation"
  test ! -x "$install_root/bin/factory"
  test ! -x "$install_root/bin/factoryd"
)
```

The uninstall is complete when the launchers are gone from their original
paths. Remove any PATH entries, shell aliases or service definitions you
added for this install. Keep the recovery directory private and intact.
Reviews stored inside the evaluation move with it. A separate `reviews/`
archive stays where you put it. Back it up along with any external data.
Remote repositories and trackers are independent of this local uninstall.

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
directory. Use the two physical paths printed during the uninstall. If macOS
removed a temporary parent in the meantime, recreate only its missing parent
directories at their original physical path with their original ownership and
permissions. Stop if you cannot reestablish that path.

```sh
evaluation="/absolute/path/to/the/printed/original/directory"
saved="/absolute/path/to/the/printed/recovery/directory"
(
  set -eu
  physical_saved=$(cd "$saved" && pwd -P)
  test "$physical_saved" = "$saved"
  test "$(stat -f '%u:%Lp' "$saved")" = "$(id -u):700"
  test -d "$saved/evaluation"
  test ! -L "$saved/evaluation"
  parent=$(dirname "$evaluation")
  physical_parent=$(cd "$parent" && pwd -P)
  test "$physical_parent" = "$parent"
  test ! -e "$evaluation"
  test ! -L "$evaluation"
  python3 -I -S -c 'import os, sys; os.rename(*sys.argv[1:])' "$saved/evaluation" "$evaluation"
)
```

Set `install_root` to the restored installation. For a generation-based
layout, compare its release status with the saved ID, generation and
executable hashes. For a flat layout, compare the ID in the restored
ownership registry and both launcher target hashes with the checkpoint.
For the SQLite example,
restart its dedicated Temporal server with the restored database at its
enrolled address and namespace, leaving pollers stopped.

Compare every enrolled Git common directory's physical path, device number
and inode to its saved identity, including after a remount on the same Mac.
Keep writers stopped and reconcile any mismatch.

Verify each successful fixture run with `"$install_root/bin/factory" restore-check`
and its original `--enrollment`, `--receipt`, `--manifest` and `--checkpoint`.
The deterministic fixture omits `--candidate-root`. After both verifications
succeed, its pollers can resume. For a candidate delivery, use the absolute
`--candidate-root` and the [delivery verification procedure](postgres-recovery.md#inspect-a-completed-delivery-after-restart).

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
