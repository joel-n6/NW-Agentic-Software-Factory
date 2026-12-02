# Run the local fixture

The factory accepts a versioned task manifest for a disposable Git repository. Temporal records the submission and runs a deterministic task that waits briefly, then writes a checksummed result. The two sample repositories share the same local task ID, submission ID, and Git commit. Their repository and source identities keep their runs separate.

This is the F01/F02 evaluation path. It runs on loopback under one trusted operator, without provider accounts, repository credentials, or a tracker. Use the separate [isolated worker fixture](worker-fixture.md) to evaluate supervised process execution. The [local owner socket](operator.md) adds scoped task inspection and worker control. F11 covers the persistent PostgreSQL profile, authorization, and backup and restore. F27 covers factory self-development. [F01](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/6) · [F02](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/7) · [Implementation plan](implementation-plan.md)

## Start the fixture

Use the Go 1.27.4 toolchain, a Git build with SHA-256 support, and Temporal CLI 1.10.1 with Server 1.32.2. The Go dependencies and Temporal versions are pinned in [go.mod](../go.mod) and [versions.env](../deploy/local/versions.env). Run the commands from a fresh checkout in one shell.

Install the matching host builds from [Go's official downloads](https://go.dev/dl/#go1.27.4) and the [Temporal CLI 1.10.1 release](https://github.com/temporalio/cli/releases/tag/v1.10.1), checking the published archive checksums. Verify `go version` and `temporal --version` before starting; the launcher rejects another Temporal CLI or embedded server version. The [Go workflow](../.github/workflows/go.yml) installs the Linux test binary with a committed checksum.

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

If 7233 is already in use, replace `7233` on the first line with a free port. Wait for the new server at `"$temporal_address"` before continuing. Inspect `"$run_dir/temporal.log"` if startup fails. Use a fresh fixture directory when changing routing.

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

## Retry and recovery rules

An enrollment admits up to 128 distinct submissions in its 24-hour epoch. A repeated submission uses the same manifest and the same receipt. Changes to the manifest under that submission ID fail with a conflict. After expiry, new submissions and retries are refused. Read-only inspection remains possible while the original history is retained.

The controller records a private, canonical pending intent in `evidence/enrollments/` before the bootstrap request. The active enrollment receipt pins the namespace ID, workflow ID, and run ID. Keep it with the unchanged enrollment and manifests. If an enrollment call has an unknown outcome, repeat `enroll` with the same inputs to reconcile the pending intent. Missing or unconfirmed lineage stops recovery. Creating a new epoch is a separate enrollment, so it is unsuitable for retrying an ambiguous submission.

The [PostgreSQL recovery rehearsal](postgres-recovery.md) verifies two restored task histories and their retained evidence before any factory worker starts.

To restart the development server, stop both processes and start the server against the same `"$run_dir/temporal"` directory and port, then restart the controller. The existing store retains the namespace identity and retention setting. Start a fresh fixture for a fresh experiment. Recovery after database loss, history deletion, or stale restore requires operator reconciliation. The fixture uses plain local files and a loopback server, so the operator owns access to the inputs, state, and evidence.

## Local setup measurements

Run `make check`, `make check-go`, `make check-go-deps` and `make check-integration` from a clean checkout. The integration suite builds both binaries, starts isolated loopback services and SHA-256 Git fixtures, kills the controller during a timer, restarts the same SQLite store, replays recorded histories, verifies one terminal result and checksummed evidence, and tests missing-history refusal. It repeats the pair within one project and across separate projects. It uses no provider credentials and cleans up its own test processes.

Recovery and replay use the normal development-server defaults in both project layouts. The later history-deletion fault drill uses a separate restart with a one-second transfer-queue acknowledgement interval and no interval jitter. Temporal's close-before-delete safeguard stays enabled. The test waits for the exact run's history to return `NotFound` before asserting refusal to restart; accepting a delete request alone does not establish that history is gone. This test-only timing configuration is necessary because the [pinned server's asynchronous deletion](https://github.com/temporalio/temporal/blob/v1.32.2/service/history/transfer_queue_task_executor_base.go) can outlast a short CI deadline under its normal checkpoint cadence.

One macOS 27.2.1 arm64 host used Git 2.56.0, Go 1.27.4, Temporal CLI 1.10.1, and embedded Server 1.32.2 in headless mode. With a fresh SQLite state directory, the default namespace answered the describe request in 296 ms and 319 ms in two observations. A restart took 261 ms and retained the namespace ID. A separate restart check retained the configured 72-hour history retention. After applying retention with the server idle, two samples at roughly 3 and 5 seconds showed about 144 MiB RSS and 0.1% and 0.7% CPU. These samples exclude the controller and are local setup observations.
