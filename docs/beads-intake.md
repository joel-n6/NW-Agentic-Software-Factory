# Read tasks from Beads and Dolt

The optional `factory-beads` command lists ready, unassigned beads or reads one exact bead from an enrolled source. Its output identifies the project, repository and source. Readiness is a point-in-time observation for operator planning. The adapter has no claim, dispatch, migration or closure operation. [F06](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/13)

## Qualified profile

Use the official macOS arm64 builds of Beads 1.3.4 and Dolt 2.7.3. Each source has a dedicated workspace initialized for an operator-managed Dolt SQL server bound to 127.0.0.1. The evaluated profile uses the default Beads workspace configuration, a fresh matching schema, and the disposable server's local root account without a password. It applies to a trusted local operator. Replication, shared/proxied/embedded server modes, older versions, authentication or TLS configuration, and migration or reuse of existing stores need separate qualification.

| Package | Vendor archive | Archive SHA-256 | Extracted executable SHA-256 |
| --- | --- | --- | --- |
| Beads, MIT | [1.3.4 macOS arm64 release](https://github.com/gastownhall/beads/releases/tag/v1.3.4) | `b08a9c15bff80c42235f32946f94a6566a7d90944fe8afe45f3fd2f350596cdb` | `e657e1f04aedcb4188d923d49cda1f3477aba94175eaae8c4c611fbb04f6fdb7` |
| Dolt, Apache-2.0 | [2.7.3 macOS arm64 release](https://github.com/dolthub/dolt/releases/tag/v2.7.3) | `25952ef67a12c27e3cfc3fcd3e654e90efcf1e8e59981451de4f31159fc6c6f2` | `831e12cd0d0c59d277fe2e986360e71f26f7c0d683157229ef534af8ca65b27d` |

Keep the reviewed intake config and tool workspace outside candidate control. Install the pinned binaries in a directory managed by the operator. The adapter checks the Beads binary digest before each command and the actual Dolt version on the enrolled endpoint. It checks the default local Beads route files, the effective connection and the schema version reported by the pinned Beads client. It uses a temporary subprocess home and disables automatic server startup, hooks and metrics. Startup and upkeep of the SQL server belong to the operator. The Beads project ID comes from local metadata. It cannot authenticate the backing database. Use a fixed, operator-owned endpoint for each fresh store. A replacement or restore under the same port, database name and Dolt version can pass the probes. Results are snapshots for planning and confer no dispatch authority.

## Read from a disposable source

Start Dolt with `dolt sql-server --host 127.0.0.1 --port PORT --data-dir DATA_DIRECTORY` and an empty dedicated data directory. In a new private Git workspace, initialize a fresh Beads source. Use the port of that disposable server and use a private, isolated tool home for setup. The reproducer below handles both steps.

```sh
BEADS_DOLT_AUTO_START=0 bd --sandbox init --prefix lab --non-interactive \
  --skip-agents --skip-hooks --server --external --server-host 127.0.0.1 --server-port PORT
```

Build the reader with `go build -o bin/factory-beads ./cmd/factory-beads`. Save a local file such as `.factory-local/beads-intake.json` and use these fields. Replace the example workspace and binary paths with their canonical absolute paths and the example ID with `project_id` from the enrolled workspace's `.beads/metadata.json`. Each additional source needs a distinct scope, workspace, Beads project ID and endpoint/database route. The reader does not start or initialize a store.

```json
{
  "schema_version": 1,
  "beads_executable": "/absolute/tools/bd",
  "sources": [
    {
      "scope": {"project_id": "sample", "repository_id": "repo-a", "source_id": "beads"},
      "workspace": "/absolute/disposable/workspace-a",
      "beads_project_id": "00000000-0000-0000-0000-000000000000",
      "port": 43307,
      "database": "lab"
    }
  ]
}
```

```sh
bin/factory-beads ready --config .factory-local/beads-intake.json \
  --project-id sample --repository-id repo-a --source-id beads

bin/factory-beads show --config .factory-local/beads-intake.json \
  --project-id sample --repository-id repo-a --source-id beads --issue-id lab-42
```

The reader accepts at most 32 ready results. For a detail request it requires one response row with the exact ID. It returns a bounded projection and reports mismatches or tool errors without printing upstream logs. Bead titles, descriptions and acceptance criteria are context for the operator. They grant no execution or publication authority.

The upstream commands run with `--readonly --sandbox --json`. The adapter verifies the endpoint and database with `dolt show`, then runs the fixed metadata query `SELECT DATABASE() AS database_name, DOLT_VERSION() AS dolt_version`. Beads' server status `version` field reported the MySQL compatibility version in the lab. `info --schema` verifies the reported Beads version. Its schema field is a marker, and `migrate --inspect --json` emitted text, so the adapter supports the freshly initialized profile without claiming arbitrary physical schema verification. A failed probe or unsupported tuple refuses the read. To disable the adapter, stop invoking `factory-beads`; it holds no claims or persistent factory state.

## Qualification and the claim boundary

Run the opt-in test with Python 3.11 or later. It verifies both extracted binaries, launches two short-lived loopback servers, seeds synthetic issues through Beads and works only in its own temporary directory.

```sh
python3 scripts/check-beads-intake.py --bd /absolute/tools/bd --dolt /absolute/tools/dolt
```

The two stores used the same database name and bead IDs with distinct content. The reader returned the intended store's issue and rejected mismatched routes. Ready listings excluded dependency-blocked, deferred and foreign-owned beads. Version probes confirmed Dolt 2.7.3, and the working database hash stayed unchanged across reads.

The separate primitive lab recorded six simultaneous claim pairs, each with one winner. Same-actor retries preserved the observed revision, a competing actor was refused against a human claim, and an incorrect assignee guard returned 13. Those results apply to the tested operations. The decisive negative test added an active dependency after observing a bead in the ready list. A fresh ready check excluded it, but exact-ID `update --claim` still moved it to `in_progress`. `ready --claim` chooses the first filtered bead without an exact-ID selector. The assignee and status guards compare field values without pinning a generation. F07 needs an authoritative exact readiness and ownership condition before it can dispatch claimed work. F10 covers conditional closure. [Claim implementation](https://github.com/gastownhall/beads/blob/v1.3.4/internal/storage/issueops/claim.go) · [Ready command](https://github.com/gastownhall/beads/blob/v1.3.4/cmd/bd/ready.go) · [Update guards](https://github.com/gastownhall/beads/blob/v1.3.4/cmd/bd/update.go#L945-L961)

The pinned smoke also covers two tempting shortcuts. When a blocked bead and
a different ready bead shared a label, `ready --claim --label` claimed the
different bead. When an intervening transfer returned a bead to its original
owner and status, the old field guards accepted a write against the new
revision. Exact acceptance needs a claim on the named bead that checks
dependency readiness and the ownership generation as part of the write.

### Prerelease comparison

On December 7, 2026 UTC, a separate lab repeated the claim test with Beads
1.4.0-rc.4 and Dolt 2.7.3. The HTTP exact-ID claim rejected an incorrect
`expected_version` with 409. Reopening a blocker took the dependent out of
the ready list while its own revision stayed the same. The HTTP claim using
that matching revision still assigned the blocked bead. The claim-next
endpoint rejected an exact-ID query and selected a different ready bead
when called without it. The prerelease result leaves exact-ID automatic
intake unqualified. [Beads 1.4.0-rc.4](https://github.com/gastownhall/beads/releases/tag/v1.4.0-rc.4)
