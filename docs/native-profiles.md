# Prepare a Codex launch profile

`factory profile` turns a reviewed Git role and selected skills into files that the worker can mount for one launch. It writes a native configuration, role instructions, skill files and a manifest under an operator-owned directory. Compilation runs locally with Git and Go.

The profile selects Codex CLI 0.173.0 for Linux arm64, the pinned executable digest, the OpenAI Responses HTTPS route, API-key authentication, and the requested model `gpt-6.2-sol`. MCP is disabled for this profile. The command records a policy digest supplied by the operator. Policy evaluation and authorization belong to the controller.

## Try a disposable profile

Run the example in [the context guide](context.md) first. It creates the context configuration and query used below. From the same checkout, run:

```bash
profile_root=$(mktemp -d)
chmod 700 "$profile_root"
python3 - <<'PY'
import hashlib
import json
import os
from pathlib import Path
from uuid import uuid4

os.umask(0o077)
inputs = Path(".factory-local/context")
context = json.loads((inputs / "config.json").read_text())
launch = {
    "scope": context["subject"],
    "run": {"workflow_id": "profile-example", "run_id": uuid4().hex},
    "step_id": "review", "attempt_id": "attempt-1", "launch_id": "launch-1",
}
context["role"] = "reviewer"
# This digest identifies a synthetic policy for the local preparation exercise.
policy = hashlib.sha256(b"synthetic reviewer policy v1").hexdigest()
profile = {
    "schema_version": 1, "launch": launch, "profile_revision": 1,
    "harness_version": "0.173.0",
    "harness_sha256": "873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a",
    "policy_sha256": policy, "model": "gpt-6.2-sol",
    "model_route": "openai-responses-http", "mcp_route": "disabled",
    "required_capabilities": ["role-instructions", "scoped-skills"],
}
(inputs / "profile.json").write_text(json.dumps({
    "schema_version": 1, "context": context, "profile": profile,
}) + "\n")
PY
go run ./cmd/factory profile \
  --config .factory-local/context/profile.json \
  --request .factory-local/context/request.json \
  --out "$profile_root"
```

Use a private output root outside Git worktrees and harness settings. The result identifies the launch directory and the hashes of its inputs. The manifest records the project, repository, task source, subject revision, workflow run, step, attempt, launch, and profile revision. The separate request may select context within the enrolled pins. Only the trusted configuration selects the role, launch and route.

Verify an existing launch against the same reviewed inputs with the following command. It reassembles the pinned role and skills, checks the expected manifest and every file, and rejects extra entries. A successful result returns the same manifest digest. The check reads the operator's private staging directory. The guest checks the files it receives separately.

```bash
go run ./cmd/factory profile verify \
  --config .factory-local/context/profile.json \
  --request .factory-local/context/request.json \
  --out "$profile_root"
```

## Skills and revisions

The native alias includes the skill's scope. For example, selecting a skill named `review` in both repositories produces `factory-review` and `project-review`. The manifest records the original Git citation and the SHA-256 of the staged document with its native name. This compiler accepts a single `SKILL.md` with a matching name, one description and a body. Skills that need companion programs or additional frontmatter need their own support.

A prepared launch owns its directory. A repeat against that directory reports a conflict. On a partial write, preserve the reservation for inspection. The manifest is written after the inputs. For a later launch, select a new launch identity and the desired reviewed pins. Rolling back the profile means preparing those earlier inputs for a new launch.

## Runtime evidence

The manifest lists the read-only mounts, masked paths, clean homes and native command options a runner needs to apply. `native_qualification: unverified` means the operator has a compiled bundle. Before dispatch, the supervisor must verify the selected base revision, harness and file hashes, set up the isolated home, apply the mount layout, and check the effective native settings. The provider route, policy enforcement and candidate isolation each need runtime evidence. Follow [the profile implementation issue](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/17).
