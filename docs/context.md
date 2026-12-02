# Pinned roles and context

F04 adds `factory context`: a local, read-only context assembler. It loads a builder or reviewer role from the reviewed factory revision, selects factory and project skill packs explicitly, and retrieves cited files from enrolled Git revisions. It requires Git and Go, with no Temporal server, model credentials, catalog, or graph service.

This command produces inputs for a future worker. It does not start a harness, grant filesystem permissions, or claim that a model follows the role. F21 materializes native harness settings; F05 enforces capabilities through the worker and controller.

## Try the factory repository

From a reviewed checkout containing the role definitions, create an ignored local configuration. The example uses the factory itself as the context subject and pins its current commit. Choose the reviewed source revisions before assembling context for another repository.

```bash
python3 - <<'PY'
import json
import os
from pathlib import Path
import subprocess

repo = Path.cwd().resolve()
revision = subprocess.check_output(
    ['git', 'rev-parse', '--verify', 'HEAD^{commit}'], text=True
).strip()
scope = {'project_id': 'factory', 'repository_id': 'factory', 'source_id': 'native'}
pin = {'scope': scope, 'repository_path': str(repo), 'revision': revision}
config = {
    'schema_version': 1, 'subject': scope, 'role': 'builder',
    'factory': {**pin, 'skills': ['change-discipline']},
    'repositories': [{**pin, 'context_paths': ['README.md', 'docs/adr/0002-durable-orchestration.md']}]
}
directory = repo / '.factory-local' / 'context'
directory.mkdir(parents=True, exist_ok=True)
directory.chmod(0o700)
for name, data in [('config.json', config), ('request.json', {'schema_version': 1, 'query': 'workflow'})]:
    with os.fdopen(os.open(directory / name, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), 'w') as output:
        json.dump(data, output, indent=2)
        output.write('\n')
    (directory / name).chmod(0o600)
PY
go run ./cmd/factory context \
  --config .factory-local/context/config.json \
  --request .factory-local/context/request.json
```

Change the trusted configuration's `role` to `reviewer` to select the distinct reviewer definition. An empty query returns all selected files that fit the limits. A nonempty query ranks files by distinct, case-insensitive term matches in their paths or contents; it does not search outside the selected paths. The request can narrow selection with `sources`, each containing `scope`, `path`, and an optional expected `revision`.

## Authority and source identity

The operator configuration selects the subject, role, absolute local repository paths, full commit IDs, approved context paths, and read grants. Treat it as trusted enrollment input. The separate request cannot supply these grants or local paths. Both inputs reject unknown fields, duplicate keys, case aliases, invalid UTF-8, and trailing JSON.

Each repository is bound to its full project/repository/source scope. Duplicate repository mappings and conflicting path aliases reject configuration. A cross-repository read requires both an enrolled context path and an explicit grant from the subject to that exact target scope and path. It never changes the subject or grants a write. An unauthorized request returns `denied` before opening the requested repository. An expected revision different from the trusted pin returns `stale`.

Factory roles come from `profiles/roles/builder.json` or `profiles/roles/reviewer.json`. Factory skills come from `skills/factory/<name>/SKILL.md`; project skills come from `.factory/skills/<name>/SKILL.md` at the subject's reviewed revision. The two skill namespaces remain distinct even when names collide. Factory and project pins can refer to separate trusted clones and revisions of the same repository, as needed when the factory develops itself. The role position and each skill's `scope` are part of its provenance; preserve that namespace when consuming citations.

Only regular Git blobs are read. Working-tree edits, replacement refs, symlinks, submodules, ambient Git routing variables, and unselected skills cannot redirect the source. Reads use exact commit and object identities, literal pathspecs, disabled replacement objects and lazy fetching, and bounded subprocesses. Repository text remains context; it cannot amend the operator's configuration.

## Packet and limits

The packet records the subject, selected role, scoped skill contents, query, and results. Available content has a citation containing its scope, exact revision, path, Git object ID, and SHA-256 content digest. Its packet digest is the SHA-256 of the canonical Go JSON encoding with the `digest` field omitted. It excludes local checkout paths and timestamps. Equivalent inputs produce the same digest after relocation or input reordering.

Results distinguish `available`, `missing`, `stale`, `denied`, `unmatched`, and `budget_exceeded`. Missing or invalid required roles and skills reject the whole assembly. Optional context failures remain explicit results; omission is not success. The caller must inspect those results before treating a packet as sufficient for its task.

Configuration and request files are each limited to 64 KiB. One configuration permits 16 repositories, 32 paths per repository, and eight selected factory/project skills combined. A request selects at most 32 sources and a 256-byte query containing at most 16 distinct terms. Each role, skill, or source blob is limited to 16 KiB. Role and skill content consume the 64 KiB content budget first; ranked optional context uses the remainder. Citation and JSON metadata are additional bounded overhead. Larger sources receive `budget_exceeded`; this initial resolver does not chunk files. Git calls have five-second deadlines, the library has a thirty-second assembly deadline, and the CLI's fifteen-second command deadline can end it sooner.

## Validation

`make check-go` includes the resolver and CLI tests. Synthetic SHA-256 Git repositories cover distinct roles, both skill scopes, colliding skill names, candidate and working-tree changes, replacement refs, explicit cross-repository grants, missing and stale revisions, symlinks, submodules, path limits, lexical ranking, content bounds, and stable digests. The CLI test verifies the actual JSON command without Temporal or provider access. Existing admission/parser tests continue to use the shared strict JSON reader.

Run `make check`, `make check-go`, and `make check-go-deps` before publication. The existing Temporal integration suite remains a regression check for the shared input-reader extraction. These checks qualify local context assembly, not worker isolation or live delivery.
