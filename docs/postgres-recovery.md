# Rehearse PostgreSQL recovery locally

This opt-in F11 drill uses two synthetic repositories on one macOS arm64 host. It requires the factory source revision that contains `factory restore-check`, the pinned Go toolchain, Git with SHA-256 support, Python 3.11 or newer, and PostgreSQL 18.7 tools. It starts a fresh database as the current unprivileged user and requires no service accounts, provider credentials, or connection to an existing database.

From the factory checkout, build the CLI and poller, then supply the absolute directory of the PostgreSQL 18.7 tools:

```sh
go build -o bin/ ./cmd/factory ./cmd/factoryd
python3 -I scripts/check-postgres-restore.py \
  --factory-bin "$PWD/bin" \
  --pg-bin /absolute/path/to/postgresql-18.7/bin
```

The script downloads the official macOS arm64 Temporal Server and SQL Tool 1.32.2 archive and the Temporal CLI 1.10.1 archive. It checks the fixed published SHA-256 hashes before extracting the three tools. Use `--server-archive` and `--cli-archive` to use locally cached copies with the same verification. Allow a little over 1 GB of temporary disk space for the tools, database, and physical copies. [Temporal Server release](https://github.com/temporalio/temporal/releases/tag/v1.32.2) · [Temporal CLI release](https://github.com/temporalio/cli/releases/tag/v1.10.1)

The script stops the poller, Temporal, and PostgreSQL before copying the entire database directory. It restores two separate copies on loopback and keeps the original synthetic evidence files, enrollment receipts, and checkpoints for comparison. [PostgreSQL file system backup guidance](https://www.postgresql.org/docs/18/backup-file.html)

- The newer copy recovers both exact parent and child identities and the checksummed artifact without starting a factory poller. Swapping the receipts or the checkpoints between repositories returns `conflict`.
- The older copy contains both parent enrollments and predates the tasks. Both restore checks return `missing_lineage`. The script reads the parents' histories before and after the refusal to verify they were unchanged.

The only success output is a compact JSON receipt with the tested versions, run identities, artifact checksums, and refusal codes. The script uses a private temporary directory, generates a disposable database password, stops owned processes, and removes its temporary files. If a restore check is unconfirmed, keep the original inputs and disable affected automation until the operator reconciles the exact lineage.

This rehearsal uses the local TCP trust boundary for Temporal and a private PostgreSQL cluster. It tests a cold physical copy with retained evidence. F11 still covers the release operating profile, restoration of evidence storage, and operator procedures for other recovery cases.

## Inspect a completed delivery after restart

Keep the enrollment, receipt, original task manifest, and a separately saved
successful `factory status` response. Keep the scoped evidence directory and
managed candidate snapshot store with the recovery inputs. Restart Temporal
with the recovered state and leave the factory pollers and guests stopped.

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

The drill copies PostgreSQL after both enrollments and before either task.
It takes another cold copy while A awaits approval for its verified
candidate and B has completed its handoff. It retains the installation
registry, worker journals, synthetic reservations, candidate bundles and
review evidence outside the database.

The pinned Temporal CLI reports both original children missing from the older
copy. The rehearsal keeps both factory pollers off after that result. On
the current copy it compares both original parent and child histories and
runs the completed peer's cold bundle check before polling. It starts only
the original installed daemons, checks the exact pending candidate through
the owner socket, refuses the peer's approval, and accepts the correct
approval. A schedules only its original handoff and the final evidence
write. B's histories, both existing synthetic reservations and all four
confirmed worker stop receipts stay unchanged.

This is an operator-controlled rehearsal of a waiting-for-approval run on
one host. The pending readback uses restarted pollers. The older-copy
refusal comes from Temporal's missing-history result and the rehearsal's
decision to keep pollers stopped. Recovery of an active worker, missing
candidate storage, or a coherent rollback of every local record requires
separate evidence.
