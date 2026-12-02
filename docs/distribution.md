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
Compare two independent builds with the same Go distribution and
Python/zlib versions. Archive member timestamps, ownership, modes and order
are fixed.

## Verify and install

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
