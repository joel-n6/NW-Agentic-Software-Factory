import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import selectors
import subprocess
import sys
from threading import Thread
import time

workspace = Path("/run/factory-work")
cwd = str(workspace / "repo")
binary = Path("/opt/factory/bin/codex")
control = len(sys.argv) == 2 and sys.argv[1] == "unmasked-system"
with binary.open("rb") as stream:
    assert hashlib.file_digest(stream, "sha256").hexdigest() == (
        "873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a"
    )
environment = {'HOME':'/run/factory-work/home','CODEX_HOME':'/run/factory-work/codex-home', 'PATH':'/usr/bin:/bin', 'LC_ALL':'C'}
with open('/run/factory-work/state/protocol.stderr', 'wb') as errors, subprocess.Popen(
    [str(binary), "app-server", "--strict-config", "--stdio"],
    cwd=cwd,env=environment,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=errors,bufsize=0,
) as proc:
    try:
        poll = selectors.DefaultSelector()
        poll.register(proc.stdout,selectors.EVENT_READ)
        buffered = b''
        def send(message):
            proc.stdin.write(json.dumps(message).encode()+b'\n')
        def request(id_, method, params):
            global buffered
            send({'id':id_,'method':method,'params':params})
            deadline = time.monotonic() + 7
            while time.monotonic() < deadline:
                line, nl, remaining = buffered.partition(b'\n')
                if nl:
                    item = json.loads(line)
                    buffered = remaining
                    if item.get('id') == id_:
                        if 'error' in item:
                            raise ValueError(f'{method}: {item["error"]}')
                        return item['result']
                elif poll.select(deadline-time.monotonic()):
                    received = os.read(proc.stdout.fileno(),65536)
                    if not received:
                        raise ValueError(f'{method}: app server exited before response')
                    buffered += received
                    if len(buffered) > 1024*1024:
                        raise ValueError(f'{method}: oversized response')
            raise TimeoutError(method)

        request(1,'initialize',{'clientInfo':{'name':'factory_profile_fixture','version':'1.0.0'},'capabilities':{'experimentalApi':True}})
        send({'method':'initialized'})
        results = {
            'config':request(2,'config/read',{'cwd':cwd,'includeLayers':True}),
            'skills':request(3,'skills/list',{'cwds':[cwd],'forceReload':True}),
            'hooks':request(4,'hooks/list',{'cwds':[cwd]}),
            'mcp':request(5,'mcpServerStatus/list',{'detail':'toolsAndAuthOnly'}),
            'thread':request(6,'thread/start',{'cwd':cwd,'ephemeral':True}),
        }
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            proc.kill()


def check_inventory():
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
    for feature in ("shell_tool", "shell_snapshot", "shell_snapshot_v2", "hooks",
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


def check_fixture_turn():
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
            [str(binary), "exec", "--strict-config", "--ignore-rules", "--ephemeral", "--json",
             "--cd", cwd, "--model", "gpt-6.2-sol", "--skip-git-repo-check",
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


skills = check_inventory()
receipt = {
    "codex": results["thread"]["thread"]["cliVersion"],
    "compiled_model_route_readback": results["config"]["config"]["model_providers"]["factory_openai"]["base_url"],
    "skill_aliases": skills, "hooks": 0, "mcp_servers": 0,
    "candidate_instruction_sources": results["thread"]["instructionSources"],
    "system_layer_control": control,
    "local_fixture_requests": 0 if control else check_fixture_turn(),
}
print(json.dumps(receipt, sort_keys=True))
