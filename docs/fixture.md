# Run the local fixture

The factory accepts a versioned task manifest for a disposable Git repository. Temporal records the submission and runs a deterministic task that waits briefly, then writes a checksummed result. The two sample repositories share the same local task ID, submission ID, and Git commit. Their repository and source identities keep their runs separate.

This is the F01/F02 evaluation path. It runs on loopback under one trusted operator, without provider accounts, repository credentials, or a tracker. Use the separate [isolated worker fixture](worker-fixture.md) to evaluate supervised process execution. The [local owner socket](operator.md) adds scoped task inspection and worker control. F11 covers the persistent PostgreSQL profile, authorization, and backup and restore. F27 covers factory self-development. [F01](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/6) · [F02](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/7) · [Implementation plan](implementation-plan.md)

## Pinned support matrix

These are the configurations exercised so far. The first standalone alpha,
[v0.1.0-alpha.1](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/releases/tag/v0.1.0-alpha.1),
is the signed build of protected revision `bbb5363`. Rows that name another
revision record evidence from that earlier build.

| Area | Tested configuration and scope |
| --- | --- |
| Host and worker | macOS 27.2.1 arm64, Lima 2.2.1 with VZ, and the pinned Ubuntu 24.04 arm64 guest. The isolated worker fixture exercised deterministic execution, bounded results, and confirmed stop. [Worker runbook](worker-fixture.md) |
| Development controller | Go 1.27.5 with Temporal Go SDK 1.53.0 and API 1.64.4. Local macOS arm64 integration checks passed, including an installed generation switch and rollback. All 18 retained synthetic delivery and draft repair histories replayed successfully. |
| Historical controller and state | Go 1.27.4 and Temporal Go SDK 1.52.0. Temporal CLI 1.10.1 with embedded Server 1.32.2 runs the local SQLite fixture. Two fresh installations of the signed candidate each completed two deterministic runs and verified their evidence after a cold physical restore using PostgreSQL 18.7 and Temporal Server and SQL Tool 1.32.2. [Version pins](../deploy/local/versions.env) · [Persistent host measurements](postgres-recovery.md#what-the-persistent-host-services-cost-in-the-two-repository-fixture) |
| Packaged installation | The signed macOS arm64 archive for protected revision `9af7270` matched two independent local builds. The downloaded archive completed a two-project install. The [later signed candidate](release-candidate-attestations.md#signed-candidate-at-5c0e68a) has separate recovery, clarification and export receipts. Its CLI, daemon, worker and spend authorizer also ran a synthetic delivery through same-host restoration of PostgreSQL, evidence and candidate bundles. [Installed recovery drill](postgres-recovery.md#rehearse-an-installed-delivery-waiting-for-owner-review) The verification guide records the full revision, archive digest, and signed inventory. The signed archive for `bbb5363` later passed the same PostgreSQL recovery drills. [Restore results](postgres-recovery.md#restore-results-for-the-signed-bbb5363-archive) · [Candidate verification](release-candidate-attestations.md) · [Hosted build](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/47027277796/attempts/1) |
| Linux controller fixture | Source-built Linux arm64 CLI and daemon completed two separate projects, rejected unauthenticated and cross-repository console requests, exported both records, and cold-restored both runs. [Linux install and recovery check](#exercise-the-installed-console-on-linux) |
| Mac evaluation reinstall | The signed archive for protected revision `e7b3757b` completed two deterministic project runs and owner-socket inspection with the pinned local SQLite profile. A separate fresh installation had its own identity. Restoring the original evaluation recovered both runs and verified the retained generation and Git identities. [Candidate verification](release-candidate-attestations.md) · [Hosted attempt](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/47556153513/attempts/1) |
| Coding tasks | Codex CLI 0.173.0 on Linux arm64 has a credential-free synthetic Responses fixture. The earlier protected revision `bb1b4c2` handed off one verified `percent.py` candidate using OpenAI Responses, the observed `gpt-6.2-sol` alias, and Agentgateway 1.8.0 in a dedicated guest. That live result covers the exact reviewed request with tools disabled. The signed archive for protected revision `bbb5363` handed off one verified `signed_magnitude.py` candidate from `gpt-6-luna` through the macOS credential broker. [Synthetic delivery](delivery-fixture.md) · [Gateway result](model-gateway-fixture.md#first-live-gateway-result) · [Broker result](credential-broker.md#first-live-broker-result) |
| Operator controls | The owner socket uses the OS peer UID and a private socket path. On a hosted macOS 15.8.2 arm64 installation, a second account connected to a public control socket and received `EACCES` at both enrolled project sockets. The owner recovered both original work lists and results. The signed archive for `bbb5363` listed and inspected work, recorded a clarification, continued after a requested repair, cancelled a waiting task and exported verified evidence. The same signed programs passed the [local control drill](operator.md) for restart, crash recovery, reconciliation and two-project separation. That drill ran them unpacked, outside an installation root. [Two-account run](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/47092528061) · [Owner socket and drills](operator.md) |
| Git and publication | The fixture uses Git with SHA-256 support and hands off a checksummed Git bundle for independent verification and human review. GitHub Issues is the public planning surface. On the two disposable GitHub targets, the scoped App pushed the reviewed commits and created drafts. GitHub shows passing push and PR checks, followed by exact-head human approval and merge. [Bundle handoff](delivery-fixture.md) · [Publication trial](github-draft-observation.md#live-two-repository-publication-trial) |
| Optional task sources | Native manifest intake works without a tracker. Beads 1.3.4 with Dolt 2.7.3 is qualified for read-only intake on the pinned local SQL setup. Linear is an optional planning projection with its own qualification. [Beads profile](beads-intake.md) · [Linear plan](implementation-plan.md) |

Start with the [credential-free quickstart](#start-the-fixture) for a
source-based exercise, or [verify and install the archive](distribution.md#verify-and-install)
to evaluate the packaged binaries. Follow the [recovery and retention runbook](postgres-recovery.md#keep-a-complete-recovery-set)
when evaluating persistent state.

The owner released the signed `bbb5363` build as v0.1.0-alpha.1 on
December 11, 2026. The owner accepted the
[broker run](credential-broker.md#first-live-broker-result) as the alpha's
qualified live route, within the limits recorded there.

Alpha 1 shipped GitHub draft publishing as an optional preview with the
verified Git bundle as the supported handoff. After release, both disposable
PRs numbered 4 completed the two workflow receipts, human approval and
protected merge on the same candidates. The trial used reconstructed
observation inputs. Keep the Alpha 1 support boundary unchanged.
[Current trials](github-draft-observation.md#live-two-repository-publication-trial)

The alpha has no measured comparison with manual single-agent work, so it
makes no claim to be faster, cheaper or better than working by hand. The owner
moved that comparison to F16. [ADR-0023](adr/0023-defer-manual-comparison.md)

The hosted two-account check last passed on `65e52a3`, also on December 11,
2026. No file that triggers that check changed between that revision and
`bbb5363`. It was not repeated on the signed archive.

Factory self-development follows as its own adoption
trial. [Alpha acceptance](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/43) ·
[Manual comparison](manual-comparison.md) ·
[Factory adoption](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/6)

## Exercise the installed console on Linux

The source-built controller and console can run on Linux with the pinned
Temporal CLI and a SHA-256-capable `/usr/bin/git`. Use Python 3.12 or later.
Verify the Temporal download with the amd64 or arm64 checksum in
[versions.env](../deploy/local/versions.env).

```sh
work=$(mktemp -d)
mkdir -m 700 "$work/bin"
CGO_ENABLED=0 go build -trimpath -mod=readonly -o "$work/bin/" ./cmd/factory ./cmd/factoryd
python3 -I scripts/check-distribution-install.py --factory-bin "$work/bin" \
  --temporal "$(command -v temporal)" --check-console --check-reinstall
```

This exercises two installed repositories, authenticated console readback,
verified evidence export, uninstall, fresh install, and cold restore using
disposable SQLite state. On December 7, 2026 UTC the check passed in Ubuntu
24.04 arm64 with kernel 6.8, Git 2.43.0, Python 3.12.3 and the pinned Go and
Temporal versions. The source-built pair was drawn from local work based on
`1a805fb9`. The development Go workflow adds the installed-console check on
a Linux amd64 runner.

A follow-up on December 7 Pacific tested protected revision `5c0e68a` on
Ubuntu 24.04 arm64 with kernel 6.8.0-142, Git 2.43.0, Python 3.12.3 and
Temporal CLI 1.10.1. The protected CLI and controller completed both
projects' owner-socket checks and recovered both original runs after a
fresh reinstall. The separate development console on the same guest
denied unauthenticated and cross-repository requests, verified both redacted
exports, and also recovered both runs. [Protected revision](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/5c0e68adadf728beb3c4ca311dad4a8aef415e94e3f204037a1ed7a4a63b0a4d)

The protected `5c0e68a` source also cross-compiled all five distribution
programs for Linux amd64 with Go 1.27.4 and CGO disabled. The hosted Go job
for PR #102 passed its Linux Temporal recovery suite. The installed-console
rehearsal on Linux amd64 remains open.
[Hosted Go recovery job](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/47893855131/job/146891010824)

The Linux installation rehearsal covers the controller and console.
The [isolated worker runbook](worker-fixture.md) and
[macOS credential broker](credential-broker.md) have separate host and
qualification requirements. The signed distribution is macOS arm64.

On Windows, WSL 2 is the first candidate for the Linux controller profile.
Keep Git checkouts, installation state, SQLite, and owner sockets on the
Linux filesystem for that trial. The native Windows amd64 build of
`5c0e68a` stopped at the Unix `O_NOFOLLOW` and `O_NONBLOCK` flags used by
the private file reader. Native support also requires platform equivalents
for Unix owner-socket checks. WSL 2 qualification still needs a Windows host.
[Microsoft’s WSL filesystem guidance](https://learn.microsoft.com/en-us/windows/wsl/filesystems)

## Start the fixture

Use the Go 1.27.5 toolchain, a Git build with SHA-256 support, and Temporal CLI 1.10.2 with Server 1.32.3. The Go dependencies and Temporal versions are pinned in [go.mod](../go.mod) and [versions.env](../deploy/local/versions.env). Run the commands from a fresh checkout in one shell.

Install the matching host builds from [Go's official downloads](https://go.dev/dl/#go1.27.5) and the [Temporal CLI 1.10.2 release](https://github.com/temporalio/cli/releases/tag/v1.10.2), checking the published archive checksums. Verify `go version` and `temporal --version` before starting; the launcher rejects another Temporal CLI or embedded server version. The [Go workflow](../.github/workflows/go.yml) installs the Linux test binary with a committed checksum.

```sh
port=7233
temporal_address="127.0.0.1:$port"
mkdir -p bin
go build -o bin/ ./cmd/factory ./cmd/factoryd
run_dir="$(mktemp -d)"
fixture_dir="$run_dir/fixture"
bin/factory fixture --dir "$fixture_dir" --object-format sha256 --port "$port"
scripts/start-temporal.sh "$run_dir/temporal" "$port" >"$run_dir/temporal.log" 2>&1 &
temporal_pid=$!
```

If 7233 is already in use, replace `7233` on the first line with a free port. The launcher also accepts a third argument for a distinct free HTTP port. Wait for the new server at `"$temporal_address"` before continuing. Inspect `"$run_dir/temporal.log"` if startup fails. Use a fresh fixture directory when changing routing.

The disposable server starts with 24-hour retention. Set it to 72 hours once for this SQLite store, then start the controller. The controller polls the queue derived from the fixture evidence root. Both repositories share that root and queue, so one controller serves the pair. A second fixture root needs its own controller.

```sh
temporal --disable-config-env --disable-config-file --address "$temporal_address" \
  operator namespace update --namespace default --retention 72h

bin/factory validate --enrollment "$fixture_dir/enrollment-a.json" \
  --manifest "$fixture_dir/manifest-a.json"
bin/factoryd --enrollment "$fixture_dir/enrollment-a.json" >"$run_dir/controller.log" 2>&1 &
controller_pid=$!
```

## Admit work and restart the controller

```sh
for target in a b; do
  bin/factory enroll --enrollment "$fixture_dir/enrollment-$target.json" \
    --receipt "$fixture_dir/receipt-$target.json"
done

fixture_task() {
  bin/factory "$1" --enrollment "$fixture_dir/enrollment-$2.json" \
    --receipt "$fixture_dir/receipt-$2.json" --manifest "$fixture_dir/manifest-$2.json"
}
fixture_task submit a | tee "$run_dir/before-restart.json"
kill -TERM "$controller_pid"
wait "$controller_pid"
bin/factoryd --enrollment "$fixture_dir/enrollment-a.json" >>"$run_dir/controller.log" 2>&1 &
controller_pid=$!
fixture_task submit a
fixture_task submit b
```

Run that block together to restart during the fixture's 10-second wait. The retry of A returns the original run identifiers. B gets its own run. Use `fixture_task status a` and `fixture_task status b` until both report `SUCCEEDED`, then fetch and verify the evidence through the CLI.

```sh
fixture_task evidence a
fixture_task evidence b
kill -TERM "$controller_pid"
wait "$controller_pid"
kill -TERM "$temporal_pid"
wait "$temporal_pid"
```

Status includes the artifact's relative path, size, and SHA-256. Evidence lookup verifies those bytes against Temporal's recorded artifact and checks the requested scope, submission, run, and attempt. Use `--project-mode separate` with a fresh fixture directory to exercise the pair across projects.

## Evaluate installed repository ownership

Use a fresh disposable fixture and the same pinned Temporal server when
testing [installed ownership](adr/0012-installation-writable-repository-ownership.md).
Build both binaries from the same reviewed checkout. Before creating
installation state, the installer checks the CLI and daemon package and host
platform, the daemon installation protocol, and matching Go version and main
module build metadata. When Go includes Git source metadata, both binaries
must have the same valid revision, commit time, and modification status.
A developer pair built without any VCS fields, such as with
`-buildvcs=false`, can still install with matching Go and main module metadata.
An unstamped pair carries no revision identity, and a modified stamp carries
no hash of uncommitted source. Use the [verified archive procedure](distribution.md#verify-and-install)
to establish release provenance.
Before starting a poller, create one empty private installation root outside
every Git checkout.

```sh
install_root="$(cd "$run_dir" && pwd -P)/installation"
mkdir -m 700 "$install_root"
bin/factory install --root "$install_root" --factoryd "$PWD/bin/factoryd"
"$install_root/bin/factory" doctor --enrollment "$fixture_dir/enrollment-a.json"
"$install_root/bin/factory" enroll --enrollment "$fixture_dir/enrollment-a.json" \
  --receipt "$fixture_dir/receipt-a.json"
"$install_root/bin/factoryd" --enrollment "$fixture_dir/enrollment-a.json"
```

Start Temporal with the required retention before running `doctor`. The
enrollment accepts `localhost:PORT`, `127.0.0.1:PORT`, or `[::1]:PORT`.
For `localhost`, the controller tries both loopback addresses directly.
The command reads the installed
CLI and daemon pins, checks the daemon's host platform and protocol, verifies
the registry witness and exact Git base, and describes the enrolled Temporal
namespace and retention. It reports `unclaimed` or `matching-claim`. A
competing owner fails with `conflict`. Doctor creates no claim, evidence
directory, receipt, or workflow. Enrollment and polling remain separate steps.
Release provenance and live worker/provider readiness have their own checks.
[Worker doctor](worker-fixture.md#prepare-and-inspect)

Use these same installed commands for enrollment and task operations across
all projects. Each command locates the same registry through its installed
executable. Environment variables and project files cannot select another
root. Use the standalone binary for the evidence-only fixture or to
initialize a deliberately separate installation. An installed receipt and
its Temporal admission history carry the same installation ID. The
installed poller checks the owning enrollment's original active receipt
and uses a dedicated queue for that enrollment. A standalone poller
cannot process that queue, even when it already serves the same fixture.

The registry reserves the Git common directory's measured filesystem identity
before writing a receipt or dispatching its first workflow. It holds up to
64 repository owners on this host. A routine exact replay uses the same
installed command, inputs and original enrollment lineage. A competing
scope, a changed epoch or base, and a replaced target require operator
reconciliation. This slice has no automatic owner retirement or rotation.
Missing registry evidence, an unconfirmed bootstrap, or a mismatch between
the registry and its persistent lock witness blocks a replacement.

For installation recovery, first stop writers. Keep the installation ID,
entire private bin directory, the `release-generation` marker for a generation-aware install, `writable-ownership.json`, and
`writable-ownership.lock` with the Temporal backup, unchanged enrollment
inputs, bootstrap intents, receipts, and scoped evidence. Restore these
records together and compare them with an independently retained recovery
checkpoint before restarting writers. Rolling back every local copy can
look internally consistent. Initializing an empty registry creates a
different installation and cannot recover old receipts. This check covers
one host and one installation. Local ownership grants no permission to
publish to GitHub or write to a task tracker. See the [complete recovery and
retention procedure](postgres-recovery.md#keep-a-complete-recovery-set).

Run the installed ownership regression against disposable Git and Temporal
state. It exercises doctor before enrollment, a linked-worktree race, an
independent same-commit clone, exact replay after restart, and a raw poller
already serving its own task.

```sh
go test -tags integration -run '^TestInstalledOwnership$' -count=1 ./test/integration
```

## Switch the installed release

`factory release status` reports the selected generation, the CLI and daemon hashes and the previous generation. Fresh installations support this command. Older flat installations require a separate migration before they can switch releases in place. [Proposed activation protocol](adr/0014-installed-release-generations.md)

Before an upgrade, verify the candidate archive and its source revision, rehearse compatibility with outstanding histories, and retain a backup of the installation and evidence. Take the two executable checksums from the verified archive inventory. Record the selected generation before making a change.

An enrolled delivery with a fixed or Python CLI verifier cannot switch in
place to the bounded guard release: the verifier recipe and runner ID change,
and the poller rejects the old target before accepting work. Finish or reconcile every
delivery with the prior release and retain that release and its evidence. The
old worker can still observe or stop an exact launch during reconciliation.
On the disposable pinned Ubuntu guest, the historical Bash guard on a valid
10,924-character encoded source was killed after 2.61 seconds at 1,829,248 KiB
maximum RSS. The bounded guard accepted the same input in less than 0.01
seconds at 3,072 KiB. The fixed-verifier guest drill passed with the new recipe.
Do not edit the existing config or target. If that enrollment must remain
servable for status, cancellation, or later review, keep its installation on
the prior release and evaluate the bounded guard in a separate installation
with a separate physical clone and project scope. Preserve both installations'
registries and evidence. This is a new evaluation lane, not an in-place
migration. If the same installation is switched to the new release, the old
enrollment stays offline until a compatible rollback; its retained daemon
cannot serve from a retired generation. Check rollback compatibility with any
new histories before switching back. The ownership registry prevents binding
a second enrollment to the old checkout or scope, and in-place claim
reassignment is not qualified for this alpha.

```sh
"$install_root/bin/factory" release status --root "$install_root"
```

Drain or reconcile ongoing work, stop the installation's pollers and allow active CLI and owner-socket operations to finish. The factory refuses a switch while another installed process holds the installation lock. Use the saved generation as `previous` and the extracted directory as `candidate`.

```sh
"$install_root/bin/factory" release activate --root "$install_root" \
  --expect-generation "$previous" \
  --factory "$candidate/bin/factory" --factory-sha256 "$factory_sha256" \
  --factoryd "$candidate/bin/factoryd" --factoryd-sha256 "$factoryd_sha256"
```

Read back the generation and both digests. Restart each poller through the installation's stable `bin/factoryd` launcher. Verify existing run evidence and submit a new disposable task through the selected pair. If a switch is interrupted or reports an unknown outcome, leave pollers stopped. Run `release status` to verify the selected pair and flush the directory that contains the selection. Resume from the generation it reports only after that command succeeds.

Before rolling back, check whether any enrollment accepted an [owner-approved draft repair](adr/0013-post-draft-continuation.md). An older worker can replay an ordinary delivery yet fail to replay the same enrollment after it starts a corrective child. Draining the poller frees its process lock. The accepted repair remains in Temporal history even after both children finish. Keep a repair-capable release serving that enrollment. To qualify a rollback target, replay the repaired parent, original child and corrective child with that target's workflow code. A failed replay rules out an in-place rollback for that enrollment. Keep the database, both evidence stores and the installation journal together for recovery.

For a compatible rollback, drain the pollers again and use the observed current generation as `selected`. The rollback result identifies a fresh generation of the previously verified bytes. Restart the pollers, verify evidence produced under both releases and confirm that new work completes. A rollback preserves the current database and ownership records.

```sh
"$install_root/bin/factory" release rollback --root "$install_root" \
  --expect-generation "$selected" --to-generation "$previous"
```

## Retry and recovery rules

An enrollment admits up to 128 distinct submissions in its 24-hour epoch. A repeated submission uses the same manifest and the same receipt. Changes to the manifest under that submission ID fail with a conflict. After expiry, new submissions and retries are refused. Read-only inspection remains possible while the original history is retained.

The controller records a private, canonical pending intent in `evidence/enrollments/` before the bootstrap request. The active enrollment receipt pins the namespace ID, workflow ID, and run ID. Keep it with the unchanged enrollment and manifests. If an enrollment call has an unknown outcome, repeat `enroll` with the same inputs to reconcile the pending intent. Missing or unconfirmed lineage stops recovery. Creating a new epoch is a separate enrollment, so it is unsuitable for retrying an ambiguous submission.

The [PostgreSQL recovery rehearsal](postgres-recovery.md) verifies two restored task histories and their retained evidence before any factory worker starts.

To restart the development server, stop both processes and start the server against the same `"$run_dir/temporal"` directory and port, then restart the controller. The existing store retains the namespace identity and retention setting. Start a fresh fixture for a fresh experiment. Recovery after database loss, history deletion, or stale restore requires operator reconciliation. The fixture uses plain local files and a loopback server, so the operator owns access to the inputs, state, and evidence.

## Local setup measurements

Run `make check`, `make check-go`, `make check-go-deps` and `make check-integration` from a clean checkout. The integration suite builds both binaries, starts isolated loopback services and SHA-256 Git fixtures, kills the controller during a timer, restarts the same SQLite store, replays recorded histories, verifies one terminal result and checksummed evidence, and tests missing-history refusal. It repeats the pair within one project and across separate projects. It uses no provider credentials and cleans up its own test processes.

Recovery and replay use the normal development-server defaults in both project layouts. The later history-deletion fault drill uses a separate restart with a one-second transfer-queue acknowledgement interval and no interval jitter. Temporal's close-before-delete safeguard stays enabled. The test waits for the exact run's history to return `NotFound` before asserting refusal to restart; accepting a delete request alone does not establish that history is gone. This test-only timing configuration is necessary because the [pinned server's asynchronous deletion](https://github.com/temporalio/temporal/blob/v1.32.3/service/history/transfer_queue_task_executor_base.go) can outlast a short CI deadline under its normal checkpoint cadence.

One macOS 27.2.1 arm64 host used Git 2.56.0, Go 1.27.4, Temporal CLI 1.10.1, and embedded Server 1.32.2 in headless mode. With a fresh SQLite state directory, the default namespace answered the describe request in 296 ms and 319 ms in two observations. A restart took 261 ms and retained the namespace ID. A separate restart check retained the configured 72-hour history retention. After applying retention with the server idle, two samples at roughly 3 and 5 seconds showed about 144 MiB RSS and 0.1% and 0.7% CPU. These samples exclude the controller and are local setup observations.
