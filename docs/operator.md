# Operate an admitted local task

The local owner socket supports status, cancellation, and reconciliation of an already-admitted child. Each socket belongs to one enrollment and one existing receipt. Use the exact manifest and child run ID from that submission, even when multiple repositories use the same local task ID.

## Start the socket

Follow the [local fixture](fixture.md) or [isolated worker](worker-fixture.md#run-through-native-admission) runbook through enrollment. Stop the bootstrap daemon for this enrollment. Start the same daemon with both optional socket flags. Use the same `--worker-config` when the enrollment uses the isolated worker.

```sh
operator_dir="$(mktemp -d /tmp/factory-operator.XXXXXXXX)"
chmod 700 "$operator_dir"
operator_socket="$operator_dir/owner.sock"

bin/factoryd --enrollment "$enrollment" \
  --operator-receipt "$receipt" --operator-socket "$operator_socket"
```

The socket parent must be mode 0700 and the socket is mode 0600. On macOS and Linux the daemon also checks the peer's effective UID using the Unix socket API. The CLI checks the server's UID. Choose a short absolute path because Unix socket paths have a 103-byte limit here. Keep the empty sibling lock file in place while using the path. A second daemon cannot take it over while it is active. Restart with the same flags after a clean stop or a verified stale socket.

## Inspect, cancel, or reconcile

Run these commands in a separate shell using the same socket path:

```sh
bin/factory operator status --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id"
bin/factory operator cancel --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id"
bin/factory operator reconcile --socket "$operator_socket" \
  --manifest "$manifest" --run-id "$child_run_id"
```

Status returns a bounded JSON admission record for the exact child. Cancellation and reconciliation apply to tasks using the enrolled deterministic worker. Cancellation sends a stop request to the existing workflow. Check status for a confirmed terminal stop before counting the slot as released. Reconciliation asks the existing workflow to observe its worker and cannot create new work. Use the separate socket for a second enrollment. A foreign manifest, wrong run ID, or missing original history fails closed.

Stopping `factoryd` closes the socket and stops polling. The supervised worker remains responsible for the running process and its deadline. Restart the daemon with the unchanged enrollment and receipt, then inspect or reconcile the original child.

This entry point assumes one trusted host operator and the fixture's trusted loopback Temporal development server. The socket's OS identity check applies to this ingress. Place raw development Temporal access inside the same trusted boundary. Broader operator views, clarification and continuation, redacted export, and PostgreSQL restore qualification remain under [F11](implementation-plan.md#phase-4--standalone-alpha-and-factory-adoption).

## Reproduce the two-repository check

Use a started disposable guest from the [worker runbook](worker-fixture.md), pinned Temporal CLI, and the factory's Go toolchain:

```sh
FACTORY_TEST_LIMA_HOME=/abs/disposable-lima \
FACTORY_TEST_LIMA_PATH=/abs/limactl \
  go test -tags integration -run '^TestLocalOperator$' -count=1 -v ./test/integration
```

The test builds the three binaries, starts its own loopback Temporal server, and uses two disposable repositories in one project with matching local task and submission IDs. Each has a separate enrolled socket. It checks foreign scope and run refusals, stops one daemon while its isolated worker is active, restarts, recovers a stale socket after a crash, reconciles the same invocation, and confirms exact cancellation while its peer continues.

On a disposable Linux guest, run `go test -run '^TestOtherLocalUID$' -v ./internal/operator` as root to verify the private socket denies a connection from a separate unprivileged UID.
