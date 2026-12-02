"""Observe one compiled, synthetic launch inside an isolated Lima guest."""

import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import selectors
import socket
import subprocess
import sys
from threading import Thread
import time

workspace = Path("/run/factory-work")
cwd = str(workspace / "repo")
binary = Path("/opt/factory/bin/codex")
binary_sha256 = "873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a"
environment = {
    "HOME": str(workspace / "home"), "CODEX_HOME": str(workspace / "codex-home"),
    "PATH": "/usr/bin:/bin", "LC_ALL": "C", "GIT_CONFIG_GLOBAL": "/dev/null",
    "GIT_CONFIG_NOSYSTEM": "1", "GIT_NO_REPLACE_OBJECTS": "1",
}
skill_aliases = ("factory-review", "project-review")
mount_targets = {
    "config.toml": workspace / "codex-home" / "config.toml",
    "instructions.md": workspace / "instructions.md",
    "skills": workspace / "home" / ".agents" / "skills",
}
supported_masks = (
    "/etc/codex", "/.agents/skills", "/run/.agents/skills",
    str(workspace / ".agents" / "skills"), str(workspace / "repo" / ".agents" / "skills"),
    str(workspace / "repo" / ".codex"),
)
supported_exec_options = (
    "--strict-config", "--ignore-rules", "--ephemeral", "--json", "--cd", cwd, "--model", "gpt-6.2-sol",
)


def load_manifest(path):
    assert not path.is_symlink() and path.stat().st_size <= 65536
    manifest = json.loads(path.read_text())
    assert manifest["schema_version"] == 1
    assert manifest["native_qualification"] == "unverified"
    assert manifest["harness"] == "codex" and manifest["harness_platform"] == "linux-arm64"
    assert manifest["harness_version"] == "0.173.0" and manifest["harness_sha256"] == binary_sha256
    expected_layout = {
        "home": environment["HOME"], "codex_home": environment["CODEX_HOME"],
        "working_directory": cwd, "mask_paths": list(supported_masks),
        "read_only_mounts": [{"source": k, "target": str(v)} for k, v in mount_targets.items()],
        "required_exec_options": list(supported_exec_options),
    }
    assert manifest["layout"] == expected_layout, "unsupported diagnostic layout"
    assert [item["native_alias"] for item in manifest["skills"]] == list(skill_aliases)
    inputs = [entry["path"] for entry in manifest["inputs"]]
    assert inputs == sorted(["config.toml", "instructions.md", *(
        "skills/" + alias + "/SKILL.md" for alias in skill_aliases
    )])
    return manifest


def verify_inputs(manifest, locate):
    observed = {}
    for entry in manifest["inputs"]:
        path = locate(entry["path"])
        assert path.is_file() and not path.is_symlink()
        assert 0 < entry["bytes"] <= 32768 and path.stat().st_size == entry["bytes"]
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        assert digest == entry["sha256"], f"staged input digest changed: {entry['path']}"
        observed[entry["path"]] = digest
    return observed


def bindings(root, control):
    manifest = load_manifest(root / "manifest.json")
    verify_inputs(manifest, lambda name: root / "assets" / name)
    layout = manifest["layout"]
    mounts = [f"{root / 'assets' / x['source']}:{x['target']}" for x in layout["read_only_mounts"]]
    for target in layout["mask_paths"]:
        source = root / "work" / ("system" if control and target == "/etc/codex" else "empty")
        mounts.append(f"{source}:{target}")
    print(" ".join(mounts))


def mounted_input(name):
    top, _, relative = name.partition("/")
    return mount_targets[top] / relative if relative else mount_targets[top]


def read_inventory():
    with (workspace / "state" / "protocol.stderr").open("wb") as errors, subprocess.Popen(
        [str(binary), "app-server", "--strict-config", "--stdio"], cwd=cwd, env=environment,
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=errors, bufsize=0,
    ) as process, selectors.DefaultSelector() as poll:
        poll.register(process.stdout, selectors.EVENT_READ)
        buffered = b""

        def send(message):
            process.stdin.write(json.dumps(message).encode() + b"\n")

        def request(request_id, method, params):
            nonlocal buffered
            send({"id": request_id, "method": method, "params": params})
            deadline = time.monotonic() + 7
            while time.monotonic() < deadline:
                line, newline, remainder = buffered.partition(b"\n")
                if newline:
                    item = json.loads(line)
                    buffered = remainder
                    if item.get("id") == request_id:
                        if "error" in item:
                            raise ValueError(f"{method}: {item['error']}")
                        return item["result"]
                elif poll.select(deadline - time.monotonic()):
                    received = os.read(process.stdout.fileno(), 65536)
                    if not received:
                        raise ValueError(f"{method}: app server exited before response")
                    buffered += received
                    if len(buffered) > 1024 * 1024:
                        raise ValueError(f"{method}: oversized response")
            raise TimeoutError(method)

        try:
            request(1, "initialize", {
                "clientInfo": {"name": "factory_profile_fixture", "version": "1.0.0"},
                "capabilities": {"experimentalApi": True},
            })
            send({"method": "initialized"})
            return {
                "config": request(2, "config/read", {"cwd": cwd, "includeLayers": True}),
                "skills": request(3, "skills/list", {"cwds": [cwd], "forceReload": True}),
                "hooks": request(4, "hooks/list", {"cwds": [cwd]}),
                "mcp": request(5, "mcpServerStatus/list", {"detail": "toolsAndAuthOnly"}),
                "thread": request(6, "thread/start", {"cwd": cwd, "ephemeral": True}),
            }
        finally:
            process.terminate()
            try:
                process.wait(timeout=3)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


def check_inventory(results, control):
    config_result = results["config"]
    config = config_result["config"]
    assert config["model"] == "gpt-6.2-sol"
    assert config["model_provider"] == "factory_openai"
    assert config["approval_policy"] == "never"
    assert config["sandbox_mode"] == "read-only"
    assert config["project_doc_max_bytes"] == 0
    assert config["model_instructions_file"] == str(workspace / "instructions.md")
    assert config["forced_login_method"] == "api"
    assert config["mcp_servers"] == {}
    assert config["skills"]["include_instructions"] is True
    assert config["skills"]["bundled"]["enabled"] is False
    for feature in ("unbounded_connection_retries", "shell_tool", "shell_snapshot", "shell_snapshot_v2", "hooks",
                    "plugins", "apps", "enable_mcp_apps", "memories"):
        assert config["features"][feature] is False, feature
    provider = config["model_providers"]["factory_openai"]
    assert provider["base_url"] == "https://api.openai.com/v1"
    assert provider["wire_api"] == "responses"
    assert provider["env_key"] == "CODEX_API_KEY"
    assert provider["supports_websockets"] is False
    assert provider["request_max_retries"] == provider["stream_max_retries"] == 0
    assert config_result["origins"]["model"]["name"]["file"] == str(
        workspace / "codex-home" / "config.toml"
    )
    layers = {layer["name"]["type"]: layer for layer in config_result["layers"]}
    assert layers["project"]["disabledReason"]
    assert layers["project"]["config"] == {}
    if control:
        assert layers["system"]["config"]["model"] == "system-model"
    else:
        assert layers["system"]["config"] == {}
    skill_data, = results["skills"]["data"]
    assert not skill_data["errors"]
    skills = sorted(skill_data["skills"], key=lambda skill: skill["name"])
    assert [skill["name"] for skill in skills] == ["factory-review", "project-review"]
    for skill in skills:
        assert skill["enabled"] is True and skill["scope"] == "user"
        assert skill["path"] == str(workspace / "home" / ".agents" / "skills" / skill["name"] / "SKILL.md")
    hook_data, = results["hooks"]["data"]
    assert hook_data["hooks"] == hook_data["warnings"] == hook_data["errors"] == []
    assert results["mcp"] == {"data": [], "nextCursor": None}
    thread = results["thread"]
    assert thread["model"] == "gpt-6.2-sol"
    assert thread["modelProvider"] == "factory_openai"
    assert thread["sandbox"] == {"type": "readOnly", "networkAccess": False}
    assert thread["instructionSources"] == []
    return [skill["name"] for skill in skills]


def check_fixture_turn(exec_options):
    # The only streamed provider response is this synthetic local message.
    # The transient unit has its own network namespace. This server has no
    # upstream client, and the harness environment carries synthetic auth only.
    expected_reply = "F21_SYNTHETIC_REPLY"
    request_results = []

    class Fixture(BaseHTTPRequestHandler):
        def do_POST(self):
            size = int(self.headers.get("Content-Length", "0"))
            assert self.path == "/v1/responses" and 1 <= size <= 65536
            assert self.headers.get("Authorization") == "Bearer factory-synthetic-profile"
            request = json.loads(self.rfile.read(size))
            assert request["model"] == "gpt-6.2-sol"
            instructions = json.dumps([request.get("input"), request.get("instructions")])
            assert "F21_ROLE_FOR_TEST" in instructions
            assert "factory-review" in instructions and "project-review" in instructions
            assert "F21_CANDIDATE" not in instructions
            item = {
                "type": "message", "id": "msg_fixture", "role": "assistant", "status": "completed",
                "content": [{"type": "output_text", "text": expected_reply, "annotations": []}],
            }
            response = {
                "id": "resp_fixture", "model": "gpt-6.2-sol", "status": "completed", "output": [item],
                "usage": {"input_tokens": 12, "output_tokens": 4, "total_tokens": 16},
            }
            events = [
                {"type": "response.created", "response": response},
                {"type": "response.output_item.done", "output_index": 0, "item": item},
                {"type": "response.completed", "response": response},
            ]
            payload = "".join("data: " + json.dumps(event) + "\n\n" for event in events).encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            request_results.append(True)

    with HTTPServer(("127.0.0.1", 0), Fixture) as server:
        server.timeout = 10
        worker = Thread(target=server.handle_request, daemon=True)
        worker.start()
        port = server.server_address[1]
        output = subprocess.check_output(
            [str(binary), "exec", *exec_options,
             "-c", f'model_providers.factory_openai.base_url="http://127.0.0.1:{port}/v1"',
             "Reply with F21_SYNTHETIC_REPLY and nothing else."],
            cwd=cwd, env={**environment, "CODEX_API_KEY": "factory-synthetic-profile"},
            stdin=subprocess.DEVNULL, timeout=15,
        )
        worker.join(timeout=2)
    assert request_results == [True]
    events = [json.loads(line) for line in output.splitlines()]
    assert sum(event["type"] == "turn.completed" for event in events) == 1
    assert any(event.get("item", {}).get("type") == "agent_message" and
               event["item"]["text"] == expected_reply for event in events)
    assert not (workspace / "state" / "unexpected-hook").exists()
    return len(request_results)



def probe(control):
    assert [name for _, name in socket.if_nameindex()] == ["lo"], "expected loopback-only network"
    manifest = load_manifest(workspace / "manifest.json")
    for target in [*mount_targets.values(), *supported_masks]:
        assert os.statvfs(target).f_flag & os.ST_RDONLY, f"expected a read-only bind mount at {target}"
    observed_inputs = verify_inputs(manifest, mounted_input)
    with binary.open("rb") as stream:
        harness_sha256 = hashlib.file_digest(stream, "sha256").hexdigest()
    assert harness_sha256 == manifest["harness_sha256"]
    revision = subprocess.check_output(
        ["git", "rev-parse", "--verify", "HEAD^{commit}"], cwd=cwd, env=environment, text=True, timeout=4,
    ).strip()
    assert revision == manifest["subject_revision"]
    object_format = subprocess.check_output(
        ["git", "rev-parse", "--show-object-format"], cwd=cwd, env=environment, text=True, timeout=4,
    ).strip()
    assert object_format == "sha256"
    results = read_inventory()
    skills = check_inventory(results, control)
    calls = 0 if control else check_fixture_turn(manifest["layout"]["required_exec_options"])
    print(json.dumps({
        "schema_version": 1,
        "test": "unmasked-system-control" if control else "masked-native-profile",
        "launch": manifest["launch"], "manifest_sha256": manifest["digest"],
        "context_sha256": manifest["context_sha256"], "policy_sha256": manifest["policy_sha256"],
        "profile_revision": manifest["profile_revision"], "observed_subject_revision": revision,
        "git_object_format": object_format, "observed_input_sha256": observed_inputs,
        "observed_harness": {
            "name": "codex", "version": results["thread"]["thread"]["cliVersion"],
            "sha256": harness_sha256,
        },
        "compiled_model_route_readback": manifest["model_route"],
        "skill_aliases": skills, "hooks": 0, "mcp_servers": 0,
        "candidate_instruction_sources": results["thread"]["instructionSources"],
        "ambient_system_layer": "synthetic-control-observed" if control else "masked",
        "local_fixture_requests": calls, "provider_inference": "not-exercised",
    }, sort_keys=True))


if __name__ == "__main__":
    if sys.argv[1:2] == ["--mounts"]:
        bindings(Path(sys.argv[2]), sys.argv[3] == "1")
    else:
        probe(sys.argv[1:] == ["unmasked-system"])
