# Prepare a native launch profile

`factory profile` turns a reviewed Git role and selected skills into files that the worker can mount for one launch. It writes a native configuration, role instructions, skill files and a manifest under an operator-owned directory. Compilation runs locally with Git and Go.

The Codex profile selects Codex CLI 0.173.0 for Linux arm64, the pinned executable digest, the OpenAI Responses HTTPS route, API-key authentication, and the requested model `gpt-6.2-sol`. MCP is disabled for this profile. The command records a policy digest supplied by the operator. Policy evaluation and authorization belong to the controller.

## Try a disposable Codex profile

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

### Check rollout and rollback locally

This host-only check builds the existing factory and worker CLIs and uses the same synthetic Git fixture as the native test. It requires Git with SHA-256 support, the pinned Go toolchain, and Python 3.

```bash
lab=$(mktemp -d)
go build -o "$lab/" ./cmd/factory ./cmd/factory-worker
python3 -I scripts/check-native-profile-fixture.py --rollout \
  "$lab/fixture" "$lab/factory" "$lab/factory-worker"
```

The compiler verifies revisions 1, 2 and 1 again under three fresh launch identities. The rollout changes the reviewed subject commit and project skill. Rollback restores the original input hashes, and the original staged files and receipt remain byte for byte intact. The worker refuses a changed Git bundle when revision 1 is pinned, before it journals a launch or contacts a runner. The check emits the three manifest digests and the refusal results as JSON.

Hosted pull-request checks run `make check-profile-rollout` and parse the diagnostic retry settings with Python 3.11 or newer. The opt-in Lima run covers native execution, mounted-input verification and stop proof.

To exercise the same sequence through the actual supervisor, provision a fresh [disposable Lima lab](worker-fixture.md#supervise-a-prepared-profile) and pass its absolute state path as the final argument.

```bash
scripts/worker-lab.sh "$lab/lima"
scripts/install-lab-codex.sh "$lab/lima"
python3 -I scripts/check-native-profile-fixture.py --rollout \
  "$lab/native-fixture" "$lab/factory" "$lab/factory-worker" "$lab/lima"
LIMA_HOME="$lab/lima" limactl stop factory-f03
```

The worker accepts two reviewed synthetic revisions. Each fresh launch has an exact managed grant and a persisted OPA decision. The guest checks the Git bundle, complete mounted skill bytes and exact read-only checkout. The loopback responder requires the revision-specific project skill description in the actual Codex turn. Each native receipt binds its manifest and checkout and includes proof of both units and cgroups stopping before the lease releases. A repeat of the original request returns its unchanged terminal receipt after rollback.

The experiment uses one fixed prompt and keyless transport. The native fixture uses this exact role, two approved skill packs and the two pinned Git bundles. The old profile and runner identities remain tied to the original recipe binary. Drain or reconcile launches with that binary and its existing configuration before enrolling a new recipe. This test covers profile changes within the same enrolled recipe.

## Runtime evidence

The manifest lists the read-only mounts, masked paths, clean homes and native command options a runner needs to apply. `native_qualification: unverified` means the operator has a compiled bundle. Before dispatch, the supervisor must verify the selected base revision, harness and file hashes, set up the isolated home, apply the mount layout, and check the effective native settings. The provider route, policy enforcement and candidate isolation each need runtime evidence. Follow [the profile implementation issue](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/17).

For a prepared synthetic launch, the worker reads Codex's effective settings inside the checked namespace before starting the turn or passing the synthetic bearer. The receipt records the mounted config and manifest hashes, observed harness identity, skill inventory, settings and retry limits. It records the compiled HTTPS endpoint separately from the effective loopback Responses HTTP route and its synthetic authentication. Disabled MCP has empty server, tool, schema and resource permissions. The managed decision binds the same launch and compiled inputs. Live routes and enabled MCP are separate qualifications.

## Run the native fixture

On the [qualified macOS arm64 host and Lima version](worker-fixture.md), run the following commands from the factory checkout. The installer verifies both the release archive and the Linux arm64 executable. It installs Codex in the disposable guest. To reuse a downloaded archive, pass its absolute path as the second argument to the installer.

```bash
lab=$(mktemp -d)
scripts/worker-lab.sh "$lab/lima"
scripts/install-lab-codex.sh "$lab/lima"
go build -o "$lab/factory" ./cmd/factory
scripts/check-native-profile.sh "$lab/lima" "$lab/factory"
LIMA_HOME="$lab/lima" limactl stop factory-f03
```

The fixture checks the settings reported by the pinned Codex binary, initiates one turn against a loopback responder, and checks which instructions and skills reach that responder. A separate control exposes a synthetic system configuration to show that the readback detects it. The offline turn uses synthetic authentication. Live provider routes, general candidate execution and controller policy enforcement require separate qualification. [Live route decision](adr/0011-gateway-first-live-qualification.md)

The qualified fixture used Codex CLI 0.173.0 on Linux arm64 and a Git SHA-256 checkout. The masked run observed the expected subject commit, matched every mounted input digest, loaded only `factory-review` and `project-review`, and reported zero hooks and MCP servers. The candidate startup-hook marker stayed absent after the turn. Each JSON receipt records the launch identity, manifest and input digests, effective configuration, subject commit and observed harness version. The control runs without an inference turn.

## Prepare an offline Claude reviewer

A project can select a reviewer role from the factory and one skill from each of two Git repositories. The context config pins both commits. The profile compiler assigns scope-specific command names such as `factory-change-discipline` and `project-change-discipline`, even when the underlying skills share a name. It records the source path and revision, the hash of the staged file, and the hash of its skill body. The body hash trims ASCII spaces, tabs and line feeds at the edges and preserves interior text. This profile supports reviewed, static instructions and a tool-free session.

Run the preparation check from the factory checkout. It creates two disposable projects with different instructions for the same project skill. The output directory must be new. This portion also runs in hosted CI through `make check-profile-rollout`.

```bash
lab=$(mktemp -d)
go build -o "$lab/" ./cmd/factory ./cmd/factory-worker
python3 -I scripts/check-claude-reviewer.py \
  --factory "$lab/factory" --out "$lab/prepared"
```

Both disposable project repositories use SHA-1 by default. Pass `--object-format sha256` to opt into Git SHA-256 for this fixture. The summary records the selected format. The factory checkout keeps its existing format.

For native execution, prepare the disposable Lima guest on the supported macOS arm64 host and supply the pinned Linux arm64 Claude executable. The worker and the local responder run without a provider key.

```bash
scripts/worker-lab.sh "$lab/lima"
scripts/install-lab-claude.sh "$lab/lima" "$claude_linux_arm64"
python3 -I scripts/check-claude-reviewer.py \
  --factory "$lab/factory" --worker "$lab/factory-worker" \
  --lima-home "$lab/lima" --out "$lab/native"
LIMA_HOME="$lab/lima" limactl stop factory-f03
```

The script writes each project's profile config, launch request and terminal receipt under its own directory. It enrolls the recipe reported by `factory-worker doctor` using `claude_reviewer` and `native_profile_sha256`. Both `inspect` and a fresh `start` verify the same inputs. To inspect the completed project's request, run the command below with the guest running and the files from the native exercise.

```bash
"$lab/factory-worker" inspect --config "$lab/native/worker-review.json" \
  --request "$lab/native/review-b/launch.json" \
  --profile-config "$lab/native/review-b/profile.json" \
  --context-request "$lab/native/review-b/context.json" \
  --profile-root "$lab/native/review-b/profiles"
```

The worker stages the selected role, settings and skills. The pinned CLI receives each skill as a separate command in the same session. The loopback Messages responder checks the role and the newly expanded skill's alias, directory and complete body on each turn. Separate commands matter because headless Claude Code expands only the first skill in a combined message. [Claude Code skill invocation](https://code.claude.com/docs/en/skills#stack-several-skills-in-one-message)

The drill cancels one project between turns while its peer completes. A fresh worker process must recover each original receipt. The completed Linux arm64 run bound both skill bodies to the project's manifest, reported zero callable tools and MCP servers, and listed three built-in plugins. The receipt counts the two skills invoked. The pinned CLI also lists bundled skills at startup. The two synthetic replies reported 22 input and 8 output tokens in total. Live Anthropic inference, candidate review quality and end-to-end delivery remain open qualifications. [F12 qualification](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/7)
