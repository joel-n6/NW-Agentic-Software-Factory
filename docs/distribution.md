# Build the local Darwin arm64 distribution

The archive contains the five macOS arm64 executables, the project LICENSE
and NOTICE, and license and notice texts for the Go runtime and its linked
dependencies, including packages vendored into the standard library. Each executable carries the exact Git commit in its Go build
metadata. The archive also carries `REVISION` and a `SHA256SUMS` for its files.
The adjacent checksum covers the compressed archive.

## Build from clean source

Use a fresh, full checkout of the reviewed commit, Go 1.27.5 for Darwin arm64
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
untracked and hidden index inputs. It fetches the exact commit into an
empty local repository without copying tags or setting an upstream. This
keeps release tags out of Go module version selection. The build verifies
cached modules, normalizes archive metadata and
checks that every packaged executable carries the requested commit and target.
Compare two independent builds with the same Go distribution and zlib version.
The [release candidate workflow](release-candidate-attestations.md) checks
both archive and checksum bytes before creating the SPDX inventory.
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

Uninstalling removes the two launchers from their installed paths. Keep the
installation directory intact to preserve its identity, ownership registry,
journal and binaries. Keep the matching Temporal data, checkouts, enrollment
receipts, manifests, evidence and review records for recovery.
[Complete recovery set](postgres-recovery.md#keep-a-complete-recovery-set)

The optional source-built OpenAI credential broker runs under a separate macOS account. Its Keychain item, launchd service, and spending ledger have a separate lifecycle. [Broker installation and recovery](credential-broker.md)

The commands below apply to a **retained, self-contained macOS evaluation**.
It has one generation-based installation, two successful deterministic fixture
runs, and a dedicated SQLite Temporal server. The two ordinary Git repositories
use their own objects. Their checkouts, common directories, database and evidence
all live under the evaluation directory. The automated archive smoke test cleans
up its temporary installation. For a retained fixture, use a private directory
and one installed poller per enrollment. [Manual installation](fixture.md#evaluate-installed-repository-ownership)

When first starting this evaluation, retain a verified copy of the Temporal
executable in durable private storage. Record its resolved path, SHA-256 and
CLI/server version output at launch, and start the fixture with that exact
copy. A package-manager link can change while the old server is still running.

If your setup differs, use the recovery procedure for your installation before
moving anything. This includes flat installs, external files or Git object
stores, shared databases, workers, candidate deliveries, pending decisions
and attempted publication. Park only the stopped installation root once its
entire external recovery set is durably preserved with the original paths and
Git identities. [Installation recovery](fixture.md#evaluate-installed-repository-ownership)
· [Pending decisions and persistent storage](postgres-recovery.md#keep-a-complete-recovery-set)
· [Publication recovery](github-draft-observation.md#read-back-a-previously-requested-draft)

**Before the move**

1. Identify the root passed to `factory install --root`. Pause submissions and
   drain all writes. While the pollers can answer, save each successful run's
   status JSON and `"$install_root/bin/factory" release status --root "$install_root"`.
   Keep these independent checkpoints, verified archive and checksum, and any
   matching SBOM and attestations in durable private storage outside the move.
   Retain the independent archive digest and reviewed source revision. For a
   signed build, also record the signing workflow run ID and attempt. Temporal's
   retention clock starts at workflow close and continues during downtime.
   Allow time to verify both runs before their parent or child histories expire.
   Export those histories before shutdown for longer offline review.
2. Confirm each enrolled checkout's Git common directory using
   `/usr/bin/env -i GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 /usr/bin/git -C "$checkout" rev-parse --path-format=absolute --git-common-dir`.
   If enrollment used `DEVELOPER_DIR` to select Xcode, add
   `DEVELOPER_DIR="$DEVELOPER_DIR"` immediately after `-i`, with the
   original toolchain path. This keeps the Apple Git selection while clearing
   repository overrides such as `GIT_DIR`.
   Record the enrollment's `DEVELOPER_DIR` value or its unset state, the
   selected developer tools path and `/usr/bin/git --version` with the
   independent checkpoints.
   For each result, resolve its physical path and measure its device and inode
   with `stat -f '%d:%i' "$common_dir"`. Check all three against the ownership
   registry and save the two measured identities with the independent checkpoints
   outside the evaluation. Resolve any mismatch before proceeding.
   If either repository uses a linked checkout, an alternate object store
   (`objects/info/alternates`) or another external dependency, use the
   complete recovery procedure above. A copied checkout cannot restore the
   original directory's inode.
3. Get the original startup command and Temporal binary identity from the
   launch record. For an existing server without a launch record, confirm
   the actual binary loaded by that process before checkpointing its digest
   and `--version` output. Keep the evaluation in place if that identity is
   uncertain. Record the database filename (`--db-filename`), address and
   namespace. Resolve the database filename from the running
   server's working directory and record its physical absolute path. Keep
   these values with the independent checkpoints. Also retain a runnable copy
   of that host executable or its verified original package in durable private
   storage in case the package manager removes the installed version.
   Resolve the actual SQLite file and **both** projects' original enrollment
   JSON files, manifests, receipts, evidence and repositories to confirm
   they are physically inside the evaluation. Keep durable copies of any
   external enrollment files with their original paths.
   If the database or another required input resolves outside the evaluation,
   leave the tree in place. The move below covers only a self-contained SQLite
   evaluation.
   Stop both installed pollers. While the original Temporal service is still
   available, use `"$install_root/bin/factory" restore-check` on each original
   enrollment, receipt, manifest and saved successful status checkpoint.
   Require both checks to verify the retained evidence before parking the
   tree. Then shut down the dedicated Temporal server cleanly.
   Confirm no process still uses the SQLite database or writes inside the tree.
   Keep other writers out of its parent directories during both moves.

Set `evaluation` to the directory created solely for this evaluation, using
its original absolute path ending in its directory name. Inspect its contents,
including hidden entries, before proceeding. If the directory also contains
another installation, project or unrelated data, leave it in place. Confirm
the selected directory boundary independently of the containment checks below.
Set `install_root` to the actual installed child (`installed` or `installation`).
Set `sqlite_db` to the database filename you recorded.
Choose an existing owner-only directory (mode 0700) for `recovery_parent`,
outside the evaluation on durable storage on the same filesystem. Check its
effective permissions, including inherited macOS ACLs, and run the examples
in a trusted shell with the expected Python and system tools. A private
folder under `~/Library/Application Support` is a typical choice. A recovery
copy left in macOS temporary storage can be cleaned up. The rename below
refuses a cross-filesystem move.

```sh
evaluation="/absolute/path/to/your/evaluation"
install_root="$evaluation/installed"
sqlite_db="/absolute/path/from/temporal/db-filename"
recovery_parent="/absolute/path/to/private/durable/storage"
(
  set -eu
  case "$evaluation" in */|*/.|*/..) exit 1 ;; /*) ;; *) exit 1 ;; esac
  test ! -L "$evaluation"
  test ! -L "$install_root"
  physical_evaluation=$(CDPATH= cd -P -- "$evaluation" && /bin/pwd -P)
  physical_root=$(CDPATH= cd -P -- "$install_root" && /bin/pwd -P)
  case "$physical_root" in "$physical_evaluation"/*) ;; *) exit 1 ;; esac
  test -f "$sqlite_db"
  test ! -L "$sqlite_db"
  python3 -I -S -c '
from pathlib import Path
import sys
root, database = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
if not any(parent.samefile(root) for parent in database.parents):
    sys.exit("The Temporal database is outside the evaluation.")
' "$physical_evaluation" "$sqlite_db"
  evaluation=$physical_evaluation
  install_root=$physical_root
  test -x "$install_root/bin/factory"
  test -x "$install_root/bin/factoryd"
  recovery_parent=$(CDPATH= cd -P -- "$recovery_parent" && /bin/pwd -P)
  case "$recovery_parent" in "$evaluation"|"$evaluation"/*) exit 1 ;; esac
  test "$(stat -f '%u:%Lp' "$recovery_parent")" = "$(id -u):700"
  saved=$(mktemp -d "$recovery_parent/.factory-uninstall.XXXXXXXX")
  mapping=$(mktemp "$recovery_parent/uninstall-paths.XXXXXXXX")
  printf 'Original directory: %s\nRecovery directory: %s\n' "$evaluation" "$saved" > "$mapping"
  printf 'Path checkpoint: %s\n' "$mapping" >&2
  python3 -I -S -c '
import os, sys
source, destination, record = sys.argv[1:]
def sync_parent(path):
    directory = os.open(os.path.dirname(path), os.O_RDONLY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)

with open(record, "rb") as stream:
    os.fsync(stream.fileno())
sync_parent(record)
os.rename(source, destination)
sync_parent(destination)
sync_parent(source)
' "$evaluation" "$saved/evaluation" "$mapping"
  test ! -e "$evaluation"
  test ! -x "$install_root/bin/factory"
  test ! -x "$install_root/bin/factoryd"
  cat "$mapping"
)
```

The private `uninstall-paths.*` checkpoint records both paths before the
rename. If interrupted, inspect those paths to see which tree is present
before retrying. Keep this record with the independent checkpoints. The launchers are
gone from the original install root. The saved tree contains the binaries,
local history, fixture repositories and any reviews inside it. A separate
`reviews/` archive stays in its original location. Back it up separately
and retain the evidence root. Remove any PATH entries, aliases or service
definitions you added for this installation. [Evidence retention](postgres-recovery.md#decide-when-evidence-may-be-deleted)

**Reinstall or recover**

To start fresh, create an empty private directory **outside every Git
checkout** and set `lab` to its absolute path.
Canonicalize it with `lab=$(CDPATH= cd -P -- "$lab" && /bin/pwd -P)` before
staging the archive or installing. This preserves the physical root expected
by the installer even when a macOS parent such as `/var` is an alias.
Create `"$lab/distribution"` and copy the separately saved archive and its
checksum into it with their original filenames. From `"$lab/distribution"`,
verify the retained bytes against the independently saved digest.

For a signed build, also stage its matching SBOM and follow the [hosted verification procedure](release-candidate-attestations.md)
using the saved revision, run and attempt. Skip only `gh run download`
when using files already staged there. Require the run check, checksum,
both signatures from that workflow attempt and its SBOM comparison to pass.
Verification still requires access to GitHub, its original workflow run and
the hosted attestations. If any of those checks are unavailable, keep the
archive staged until it can be verified.

Continue with [Verify and install](#verify-and-install). For a fresh evaluation,
select a free `port` and the SHA-256-capable Apple Git toolchain that the
installed CLI will use. Restore the recorded `DEVELOPER_DIR` selection in
this shell. To generate the fixture using enrollment's `/usr/bin/git`, run
`PATH=/usr/bin:/bin:/usr/sbin:/sbin "$lab/installation/bin/factory" fixture --dir "$lab/fixture" --port "$port" --object-format sha256 --project-mode separate`.
For this fresh fixture, set `temporal_bin` to the absolute path to the verified
Temporal copy, and choose a free `http_port` distinct from the gRPC `port`.
Record the launch details as above. Start the new SQLite server in the same shell.

```bash
(
  set -eu
  umask 077
  mkdir -m 700 "$lab/temporal"
  exec "$temporal_bin" --disable-config-env --disable-config-file server start-dev \
    --ip 127.0.0.1 --port "$port" --http-port "$http_port" --headless \
    --db-filename "$lab/temporal/temporal.sqlite"
) >"$lab/temporal.log" 2>&1 &
temporal_pid=$!
```

Confirm that `temporal_pid` is serving the new database and wait for the server
at `127.0.0.1:$port`. Use the checked Temporal CLI to set the default namespace
retention to 72 hours at that address. Use `"$lab/installation/bin/factory"` for both
enrollments and `"$lab/installation/bin/factoryd"` for their two pollers.
For each new project, use the installed CLI to `submit` its task, poll
`status` until `SUCCEEDED`, then run `evidence` with the same enrollment,
receipt and manifest. Confirm each project's scope and admitted run ID match
the returned status and verified evidence. [Fixture task commands](fixture.md#admit-work-and-restart-the-controller)

The fixture guide gives the namespace command, and the ownership
guide gives the per-enrollment arguments. Use the new archive installation
and the directories above throughout. [Fixture setup](fixture.md#start-the-fixture) · [Installed enrollments](fixture.md#evaluate-installed-repository-ownership)

To recover the original runs, use the printed paths on the original Mac.
If you tested a fresh install at the old location, stop it and move that whole
evaluation aside first. If macOS removed a temporary parent, recreate only
its missing directories with their original ownership and permissions at the
recorded physical path. Leave the destination itself vacant.

```sh
evaluation="/absolute/path/to/the/printed/original/directory"
saved="/absolute/path/to/the/printed/recovery/directory"
(
  set -eu
  physical_saved=$(CDPATH= cd -P -- "$saved" && /bin/pwd -P)
  test "$physical_saved" = "$saved"
  test "$(stat -f '%u:%Lp' "$saved")" = "$(id -u):700"
  test -d "$saved/evaluation"
  test ! -L "$saved/evaluation"
  parent=$(dirname "$evaluation")
  physical_parent=$(CDPATH= cd -P -- "$parent" && /bin/pwd -P)
  test "$physical_parent" = "$parent"
  test ! -e "$evaluation"
  test ! -L "$evaluation"
  python3 -I -S -c '
import os, sys
source, destination = sys.argv[1:]
os.rename(source, destination)
for path in (destination, source):
    directory = os.open(os.path.dirname(path), os.O_RDONLY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)
' "$saved/evaluation" "$evaluation"
)
```

If either rename reports an error, check both recorded paths before retrying.
A move may have taken effect before a directory flush failed. Keep the
pollers stopped while reconciling the saved and original locations.

Set `install_root` to the restored install root. With pollers stopped,
compare the restored release status with the saved
installation ID, generation and hashes. Export the recorded `DEVELOPER_DIR`
or unset it as originally configured. Verify the selected Apple tools and
Git version before checking identities, running `restore-check` or starting
pollers. Check both Git common directories
against their original physical paths, devices and inodes. Before reopening
SQLite, set `temporal_bin` to the recorded executable, the retained copy,
or the binary recovered from its verified package. Compare its SHA-256 and
`"$temporal_bin" --version` with the independent checkpoint. On a match,
run that verified binary with the original server arguments, including
the same bind address, ports and namespace configuration. Pass the saved
physical absolute SQLite path as `--db-filename`, even if the original
command used a relative path. Verify the file exists and the original ports
are available before starting the service. Wait for the original namespace to
be available at the enrolled address. Use
`"$install_root/bin/factory" restore-check` for each of the two
successful deterministic runs with its original `--enrollment`, `--receipt`,
`--manifest` and `--checkpoint`. These runs omit `--candidate-root`. The check
requires the original histories from Temporal. Offline exports support
inspection only. Resume the two fixture pollers only when the full release
status matches the independent checkpoint (installation ID, selected and previous
generations, and CLI and daemon hashes), both Git common directory paths, devices and inodes match their
saved identities, and both original runs pass `restore-check`. Keep the
pollers stopped if any comparison fails or a required record is missing.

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

For builds with installed readiness support, add `--check-doctor` to check
the installed pair, registry, repository identity, base revision and 72-hour
namespace retention before and after each enrollment. Each project must
move from `unclaimed` to `matching-claim` in the same namespace.

For a candidate that includes the operator console, add `--check-console`.
The check starts the installed `factory gui`, reads its embedded assets and
compares both redacted exports with the CLI. The receipt includes a `console`
record with the number of verified exports and the access checks. The
console's temporary access code stays in memory during the check.

Add `--check-reinstall` to exercise the uninstall and recovery steps in the
disposable evaluation. The check stops the pollers, verifies both completed
runs, and stops Temporal before parking the evaluation. It installs the
verified binaries at the now-vacant path and checks for a new installation ID
and an empty history location. It then puts the original evaluation back,
starts its SQLite service, and verifies the original release selection, Git
directory identities, and both runs against their checkpoints. The JSON
receipt reports these results under `reinstall`. Combine `--check-console`
and `--check-reinstall` to save both verified project exports inside the
evaluation and in a separate disposable archive. The fresh installation
must have no inherited reviews. The check reads the separate archive during
the reinstall and compares both copies byte for byte after recovery.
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
