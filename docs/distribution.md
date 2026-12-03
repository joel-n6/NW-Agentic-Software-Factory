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
