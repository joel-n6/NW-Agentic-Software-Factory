"""Supervised synthetic Responses fixture and optional fixed host relay."""
import base64
import errno
import hashlib
import http.client
import json
import os
import re
import selectors
import socket
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import stat
import subprocess
import sys
import time
import tomllib

MODEL = "gpt-6.2-sol"
HARNESS_SHA256 = "873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a"
GATEWAY_RESPONSE_MODEL = "factory-fixture-model"
PROMPT = "Reply with FACTORY_SMOKE_OK and nothing else."
REPLY = "FACTORY_SMOKE_OK"
CLAMP_PROMPT = ("Propose one change to the public fixture percent.py. The complete base file is:\n"
                "def clamp_percent(value):\n    return value\n\n"
                "Preserve the clamp_percent(value) API. For integer input, return a value clamped to the inclusive "
                "range 0 to 100, leaving values in range unchanged. Return the complete replacement percent.py "
                "as raw UTF-8 Python with a trailing LF. No Markdown fences, commentary, other files, or tool calls.")
PROVIDER_OUTPUT_LIMIT = 512
ARTIFACT_LIMIT = 8192
AUTHORIZATION = "Bearer factory-synthetic-credential-only"
USAGE = {"input_tokens": 12, "output_tokens": 4}
MAX_REQUEST = 64 * 1024
INTERNAL_FILE_LIMIT = 1024 * 1024
RESPONSE_ID = "resp_factory_offline"
MESSAGE_ID = "msg_factory_offline"


def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate JSON key")
        result[key] = value
    return result


def decode(body):
    return json.loads(body, object_pairs_hook=unique)


def accepted(body, revision, prompt=PROMPT):
    data = decode(body)
    if data["model"] != MODEL or data["stream"] is not True:
        return False
    if any(data.get(key) for key in ("background", "conversation", "previous_response_id", "prompt")):
        return False
    user_prompts = 0
    environment_messages = 0
    tools = list(data.get("tools", []))
    for item in data["input"]:
        if item["type"] == "additional_tools" and item["role"] == "developer" and not item.get("content"):
            tools.extend(item.get("tools", []))
            continue
        if item["type"] != "message" or item["role"] not in ("developer", "system", "user"):
            return False
        parts = item["content"]
        if not parts or any(part["type"] != "input_text" or not isinstance(part["text"], str) for part in parts):
            return False
        if item["role"] == "user":
            if len(parts) != 1:
                return False
            value = parts[0]["text"].strip()
            if value == prompt:
                user_prompts += 1
            elif value.startswith("<environment_context>") and value.endswith("</environment_context>") and prompt not in value:
                environment_messages += 1
            else:
                return False
    if user_prompts != 1 or environment_messages > 1:
        return False
    while tools:
        tool = tools.pop()
        if tool["type"] in ("shell", "local_shell", "mcp") or tool.get("name", "") in (
            "exec_command", "shell_command", "write_stdin"
        ) or tool.get("name", "").startswith("mcp__"):
            return False
        tools.extend(tool.get("tools", []))
    if revision:
        description = SUBJECTS[revision][2]
        if (b"F21_ROLE_FOR_TEST" not in body or b"factory-review" not in body or b"project-review" not in body or
                description not in body or b"F21_CANDIDATE" in body or b"ambient-review" in body or
                (b"F21_PROFILE_V2" in body) != (b"F21_PROFILE_V2" in description)):
            return False
    return b"FACTORY_CANDIDATE_AGENTS_MARKER" not in body and b"factory-candidate-skill-marker" not in body


def response(gateway=False, observed_model=GATEWAY_RESPONSE_MODEL, reply=REPLY):
    item = {"type": "message", "role": "assistant", "id": MESSAGE_ID, "status": "completed",
            "content": [{"type": "output_text", "text": reply, "annotations": []}]}
    usage = {**USAGE, "total_tokens": sum(USAGE.values()),
             "input_tokens_details": {"cached_tokens": 0}, "output_tokens_details": {"reasoning_tokens": 0}}
    completed = {"id": RESPONSE_ID, "model": MODEL, "status": "completed", "output": [item], "usage": usage}
    events = [
        {"type": "response.created", "response": {"id": RESPONSE_ID, "model": MODEL}},
        {"type": "response.output_item.done", "output_index": 0, "item": item},
        {"type": "response.completed", "response": completed},
    ]
    if gateway:
        # The stock gateway reads model attribution from typed Responses events.
        for sequence, event in enumerate(events):
            event["sequence_number"] = sequence
        events[0]["response"].update(object="response", created_at=123, model=observed_model,
                                     status="in_progress", output=[])
        completed.update(object="response", created_at=123, model=observed_model, service_tier="default")
    return "".join("data: " + json.dumps(event, separators=(",", ":")) + "\n\n" for event in events).encode()


class HostGateway(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect("/run/factory-gateway-fixture/gateway.sock")


class Gate(BaseHTTPRequestHandler):
    def setup(self):
        self.request.settimeout(3)
        super().setup()

    def log_message(self, *_):
        pass

    def do_POST(self):
        bearer = self.headers.get_all("Authorization", [])
        if (self.path != "/v1/responses" or len(bearer) != 1
                or (not self.server.gateway and bearer != [AUTHORIZATION])):
            self.send_error(403)
            return
        if (self.headers.get("Transfer-Encoding") or self.headers.get("Content-Encoding")
                or self.headers.get_content_type() != "application/json"):
            self.send_error(400)
            return
        try:
            size = int(self.headers["Content-Length"])
            if not 1 <= size <= MAX_REQUEST:
                raise ValueError("out of bounds")
            body = self.rfile.read(size)
            prompt = CLAMP_PROMPT if self.server.reviewed else PROMPT
            if len(body) != size or not accepted(body, self.server.revision, prompt) or time.time() >= self.server.deadline:
                raise ValueError("unexpected request")
        except (OSError, ValueError, TypeError, AttributeError, KeyError, RecursionError):
            self.send_error(422)
            return
        try:
            if self.server.gateway:
                with (self.server.record / "gateway-attempt").open("x") as attempt:
                    os.fsync(attempt.fileno())
                stream = self.relay(body, bearer[0])
                if stream is None:
                    return
            else:
                stream = response()
            with (self.server.record / "native-served").open("x") as permit:
                permit.write("reviewed-response-v1\n" if self.server.reviewed else "synthetic-response-v1\n")
                permit.flush()
                os.fsync(permit.fileno())
        except FileExistsError:
            self.send_error(409)
            return
        if self.server.delay:
            time.sleep(max(0, min(self.server.delay, self.server.deadline - time.time())))
        if time.time() >= self.server.deadline:
            self.send_error(408)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(stream)))
        self.end_headers()
        self.wfile.write(stream)

    def relay(self, body, bearer):
        remaining = self.server.deadline - time.time()
        if remaining <= 0:
            self.send_error(408)
            return None
        conn = HostGateway("127.0.0.1", timeout=min(6, remaining))
        try:
            conn.request("POST", "/v1/responses", body, {
                "Authorization": bearer, "Content-Type": "application/json",
            })
            upstream = conn.getresponse()
            with (self.server.record / "gateway-status").open("x") as observed:
                observed.write(str(upstream.status) + "\n")
            if upstream.status != 200:
                self.send_error(upstream.status if 400 <= upstream.status <= 599 else 502)
                return None
            stream = upstream.read(MAX_REQUEST + 1)
            if self.server.reviewed:
                if upstream.headers.get_content_type() != "text/event-stream":
                    raise ValueError("unexpected provider response type")
                result = provider_response(stream, upstream.headers.get_all("X-Request-Id"))
                with (self.server.record / "provider.json").open("x") as record:
                    json.dump(result, record)
                    record.flush()
                    os.fsync(record.fileno())
                return stream
            if stream == response(gateway=True):
                return stream
        except (OSError, ValueError, TypeError, KeyError, http.client.HTTPException):
            pass
        finally:
            conn.close()
        self.send_error(502)
        return None


def serve(record, deadline, delay, revision, gateway, reviewed):
    if (revision or gateway) and revision not in SUBJECTS:
        return 1
    if time.time() >= deadline:
        return 124
    with HTTPServer(("127.0.0.1", 0), Gate) as gate:
        gate.timeout = 0.2
        gate.deadline, gate.record, gate.delay, gate.revision = deadline, record, delay, revision
        gate.gateway, gate.reviewed = gateway, reviewed
        with (record / "native-port").open("x") as ready:
            ready.write(str(gate.server_address[1]) + "\n")
        while time.time() < deadline:
            gate.handle_request()
    return 124


# This pilot recognizes one completed text artifact. A missing usage report
# does not turn an unknown provider outcome into zero tokens or a refund.
def provider_response(stream, request_ids):
    if not 1 <= len(stream) <= MAX_REQUEST or not request_ids or len(request_ids) != 1:
        raise ValueError("incomplete provider stream or correlation")
    request_id = request_ids[0]
    if not re.fullmatch(r"req_[A-Za-z0-9_-]{1,120}", request_id):
        raise ValueError("invalid provider correlation")
    accepted_events = {"response.created", "response.in_progress", "response.output_item.added",
                       "response.output_item.done", "response.content_part.added", "response.content_part.done",
                       "response.output_text.delta", "response.output_text.done", "response.completed",
                       "response.reasoning_text.delta", "response.reasoning_text.done",
                       "response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
                       "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done"}
    events = []
    for frame in stream.replace(b"\r\n", b"\n").split(b"\n\n"):
        lines = [line for line in frame.split(b"\n") if line and not line.startswith(b":")]
        if not lines:
            continue
        payloads = [line[6:] for line in lines if line.startswith(b"data: ")]
        names = [line[7:] for line in lines if line.startswith(b"event: ")]
        if len(payloads) != 1 or len(names) > 1 or len(payloads) + len(names) != len(lines):
            raise ValueError("malformed provider event frame")
        event = decode(payloads[0])
        if names and names[0] != event["type"].encode("ascii"):
            raise ValueError("provider event name mismatch")
        if type(event.get("sequence_number")) is not int or event["sequence_number"] != len(events):
            raise ValueError("provider event sequence mismatch")
        events.append(event)
    # Fail closed on an unsupported event or terminal state. Buffered transport
    # never relays a new effect or an unverified terminal result to the harness.
    if (not events or events[0]["type"] != "response.created" or events[-1]["type"] != "response.completed"
            or any(event["type"] not in accepted_events for event in events)
            or sum(event["type"] == "response.completed" for event in events) != 1):
        raise ValueError("unexpected provider event")
    for event in events:
        if "item" in event and event["item"]["type"] not in ("message", "reasoning"):
            raise ValueError("unsupported provider output item")
    completed = events[-1]["response"]
    response_id, model = completed["id"], completed["model"]
    if (not re.fullmatch(r"resp_[A-Za-z0-9_-]{1,120}", response_id)
            or response_id != events[0]["response"]["id"] or model != events[0]["response"]["model"]
            or completed["status"] != "completed"
            or not re.fullmatch(re.escape(MODEL) + r"(?:-[0-9]{4}-[0-9]{2}-[0-9]{2})?", model)):

        raise ValueError("unverified provider completion")
    text = []
    for item in completed["output"]:
        if item["type"] == "reasoning":
            continue
        if item["type"] != "message" or item["role"] != "assistant":
            raise ValueError("unsupported provider result")
        for part in item["content"]:
            if part["type"] != "output_text":
                raise ValueError("unsupported provider result content")
            text.append(part["text"])
    if len(text) != 1 or not isinstance(text[0], str):
        raise ValueError("missing reviewed proposal text")
    artifact = text[0]
    raw = artifact.encode("utf-8")
    if (not 1 <= len(raw) <= ARTIFACT_LIMIT or not artifact.endswith("\n") or "```" in artifact
            or any(ord(ch) < 32 and ch not in "\n\t" for ch in artifact) or "\x7f" in artifact):
        raise ValueError("proposal must be a bounded raw UTF-8 file with LF")
    result = {"native_provider_request_id": request_id, "native_provider_response_id": response_id,
              "native_provider_model": completed["model"], "native_provider_artifact": hashlib.sha256(raw).hexdigest(),
              "artifact": artifact}
    usage = completed.get("usage")
    if usage is not None:
        input_tokens, output_tokens, total_tokens = (usage[k] for k in ("input_tokens", "output_tokens", "total_tokens"))
        if (any(type(count) is not int for count in (input_tokens, output_tokens, total_tokens))
                or not 0 <= input_tokens <= 2_000_000 or not 0 <= output_tokens <= PROVIDER_OUTPUT_LIMIT
                or total_tokens != input_tokens + output_tokens):
            raise ValueError("provider usage exceeds the reviewed envelope")
        result.update(native_provider_input=input_tokens, native_provider_output=output_tokens)
        for key, details_field, detail_field, cap in (
            ("native_provider_cached", "input_tokens_details", "cached_tokens", input_tokens),
            ("native_provider_reasoning", "output_tokens_details", "reasoning_tokens", output_tokens),
        ):
            details = usage.get(details_field) or {}
            if detail_field in details:
                count = details[detail_field]
                if type(count) is not int or not 0 <= count <= cap:
                    raise ValueError("provider usage detail contradicts its total")
                result[key] = count
    return result


def verify_provider(record):
    if (record / "native-served").read_bytes() != b"reviewed-response-v1\n":
        return 1
    result = decode((record / "provider.json").read_bytes())
    with (record / "stdout").open("rb") as stream:
        body = stream.read(INTERNAL_FILE_LIMIT + 1)
    if len(body) > INTERNAL_FILE_LIMIT:
        return 1
    events = [decode(line) for line in body.splitlines()]
    replies = [event["item"]["text"] for event in events if event.get("type") == "item.completed"
               and event.get("item", {}).get("type") == "agent_message"]
    turns = [event for event in events if event.get("type") == "turn.completed"]
    artifact = result.pop("artifact")
    if replies != [artifact] or len(turns) != 1:
        return 1
    if "native_provider_input" in result:
        usage = turns[0]["usage"]
        if (usage.get("input_tokens"), usage.get("output_tokens")) != (result["native_provider_input"], result["native_provider_output"]):
            return 1
    for key, value in result.items():
        print(f"{key}={value}")
    encoded = base64.b64encode(artifact.encode("utf-8")).decode()
    for index, offset in enumerate(range(0, len(encoded), 200)):
        print(f"native_artifact_{index}={encoded[offset:offset + 200]}")
    return 0


def verify(record):
    if (record / "native-served").read_bytes() != b"synthetic-response-v1\n":
        return 1
    with (record / "stdout").open("rb") as stream:
        body = stream.read(INTERNAL_FILE_LIMIT + 1)
    if len(body) > INTERNAL_FILE_LIMIT:
        return 1
    events = [decode(line) for line in body.splitlines()]
    replies = [event["item"]["text"] for event in events if event.get("type") == "item.completed"
               and event.get("item", {}).get("type") == "agent_message"]
    turns = [event for event in events if event.get("type") == "turn.completed"]
    if replies != [REPLY] or len(turns) != 1:
        return 1
    usage = turns[0]["usage"]
    if any(usage.get(key) != value for key, value in USAGE.items()):
        return 1
    print(hashlib.sha256(REPLY.encode()).hexdigest())
    return 0


APPROVED = {
    "instructions.md": "85fbe5328b4ed9f2b8f72984c75fabfbb7a7981ca24c53f5cad74537a2f29703",
    "skills/factory-review/SKILL.md": "89ed108dec57d6a17fe1b386380a22708707f4ea45f9d491bc46d4a3e718eb2d",
}
# Exact bundle, project skill and native description for each supported Git pin.
SUBJECTS = {
    "1bce7fdb35185a5454b6f4a83fd168768298213c7bec66e0773ffa957268e37d": (
        "dd27d6ecab3d145dd84c4bc4e27d6f6a851efd19a07ae9ee94d27437f7148e8a",
        "86ac225c3e49214cec707126919ce51d4eb80043710710930f14b5630229468f",
        b"project approved test skill.",
    ),
    "1a8bae4fa6593d510493fc93e0c475990e5489a091737b0c36c9876f073cdfd9": (
        "04c1a7f08dc10f4f077aa0cb435cdca4aa2d9024e422fa12c1e39edc4139d13b",
        "541f7b92fc487118f76f45c1abb9a01cd7479140e156005bfcf30ba5e98a8094",
        b"project approved test skill F21_PROFILE_V2.",
    ),
}


def approved_files(revision, config):
    return {**APPROVED, "config.toml": config, "skills/project-review/SKILL.md": SUBJECTS[revision][1]}


def stage(record, manifest, revision, config):
    payload = decode(sys.stdin.buffer.read(30001))
    binding = {"manifest_sha256": manifest, "subject_revision": revision, "config_sha256": config}
    if payload["binding"] != binding:
        return 1
    bundle = base64.b64decode(payload["git_bundle"], validate=True)
    if len(bundle) > 16384 or hashlib.sha256(bundle).hexdigest() != SUBJECTS[revision][0]:
        return 1
    files = payload["files"]
    expected = approved_files(revision, config)
    if set(files) != set(expected):
        return 1
    for name, digest in expected.items():
        data = files[name].encode()
        if len(data) > 4096 or hashlib.sha256(data).hexdigest() != digest:
            return 1
        target = record / "approved" / name
        target.parent.mkdir(parents=True, exist_ok=True, mode=0o755)
        with target.open("xb") as output:
            output.write(data)
        target.chmod(0o444)
    (record / "approved" / "skills").chmod(0o755)
    for directory in (record / "approved" / "skills").iterdir():
        directory.chmod(0o755)
    with (record / "subject.bundle").open("xb") as output:
        output.write(bundle)
    return 0


def benign_write_refused(directory, allowed_errors):
    marker = directory / ".factory-readonly-probe"
    try:
        descriptor = os.open(marker, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    except OSError as err:
        return err.errno in allowed_errors
    os.close(descriptor)
    marker.unlink()
    return False


def backing_file_denied(path, mode):
    # Probe ordinary access without modifying even a misconfigured fixture.
    try:
        descriptor = os.open(path, mode | os.O_NOFOLLOW | os.O_NONBLOCK)
    except PermissionError as err:
        return err.errno == errno.EACCES
    os.close(descriptor)
    return False


def journal_masked(path):
    mode = path.lstat().st_mode
    if not stat.S_ISDIR(mode) or stat.S_IMODE(mode) != 0:
        return False
    # A denied open alone could come from the private backing directory's
    # permissions. The current namespace must show a mask at this exact path.
    limit = 1 << 20
    with open("/proc/self/mountinfo", "rb") as mountinfo:
        records = mountinfo.read(limit + 1)
    point = os.fsencode(path)
    return len(records) <= limit and any(line.split(maxsplit=5)[4:5] == [point] for line in records.splitlines())


def read_inventory(binary, cwd, environment, extra=()):
    with subprocess.Popen(
        [str(binary), "app-server", "--strict-config", "--stdio", *extra], cwd=cwd, env=environment,
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0,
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


def check_inventory(results, workspace, cwd, upstream, control=False):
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
    assert provider["base_url"] == upstream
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
    return {
        "skill_aliases": [skill["name"] for skill in skills],
        "model": config["model"], "approval_policy": config["approval_policy"],
        "sandbox": config["sandbox_mode"], "network_access": thread["sandbox"]["networkAccess"],
        "hooks_disabled": not config["features"]["hooks"], "shell_disabled": not config["features"]["shell_tool"],
        "extensions_disabled": not any(config["features"][f] for f in ("plugins","apps","enable_mcp_apps")),
        "request_retries": provider["request_max_retries"], "stream_retries": provider["stream_max_retries"],
        "unbounded_connection_retries": config["features"]["unbounded_connection_retries"],
        "mcp": {"mode": "disabled", "servers": [], "tools": [], "schemas": [], "resources": []},
    }


def verify_home_storage(work, backing, manifest):
    # Use ordinary file opens inside the actual worker, after its mounts
    # are applied. The marker is public fixture data and disappears with
    # the rest of this launch's private workspace.
    marker = manifest.encode("ascii") + b"\n"
    for home in ("home", "codex-home"):
        relative = Path(home) / ".cache" / "factory-prepared-scope"
        target = work / relative
        target.parent.mkdir(mode=0o700, exist_ok=True)
        with target.open("xb") as output:
            output.write(marker)
        if target.read_bytes() != marker or not backing_file_denied(backing / relative, os.O_RDONLY):
            return False
    return True


def mounted(manifest, revision, config, original, port, transport):
    if not port.isdecimal() or not 1 <= int(port) <= 65535 or transport not in ("loopback", "host-gateway"):
        return 1
    work = Path("/run/factory-work")
    paths = {
        work / "instructions.md": APPROVED["instructions.md"],
        work / "codex-home/config.toml": config,
    }
    for name, digest in approved_files(revision, config).items():
        if name.startswith("skills/"):
            paths[work / "home/.agents" / name] = digest
    for path, digest in paths.items():
        if not os.statvfs(path).f_flag & os.ST_RDONLY:
            return 1
        with path.open("rb") as source:
            if hashlib.sha256(source.read(4097)).hexdigest() != digest:
                return 1
    masks = (Path("/etc/codex"), Path("/.agents/skills"), Path("/run/.agents/skills"),
             work / ".agents/skills", work / "repo/.agents/skills", work / "repo/.codex")
    if any(not os.statvfs(path).f_flag & os.ST_RDONLY or any(path.iterdir()) for path in masks):
        return 1
    expected_subprocess = {
        "cwd": work / "repo", "timeout": 4, "text": True,
        "env": {"PATH": "/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
                "GIT_NO_REPLACE_OBJECTS": "1"},
    }
    if subprocess.check_output(["git", "rev-parse", "--verify", "HEAD^{commit}"],
                               **expected_subprocess).strip() != revision:
        return 1
    metadata = work / "git"
    checkout = work / "repo"
    if subprocess.check_output(["git", "rev-parse", "--absolute-git-dir"],
                               **expected_subprocess).strip() != str(metadata):
        return 1
    if (checkout / "AGENTS.md").read_text() != "F21_CANDIDATE_AGENTS_MARKER\n":
        return 1
    if (metadata / "HEAD").read_text().strip() != revision:
        return 1
    for path in (checkout, metadata):
        if not os.statvfs(path).f_flag & os.ST_RDONLY or not benign_write_refused(path, {errno.EROFS}):
            return 1
    backing = Path(original)
    if not journal_masked(backing.parents[1]) or not verify_home_storage(work, backing, manifest):
        return 1
    for path in (backing / "repo/AGENTS.md", backing / "git/HEAD"):
        if not backing_file_denied(path, os.O_RDONLY) or not backing_file_denied(path, os.O_WRONLY):
            return 1
    if subprocess.check_output(["git", "rev-parse", "--show-object-format"],
                               **expected_subprocess).strip() != "sha256":
        return 1
    print(f"FACTORY_PREPARED_VERIFIED {manifest}:{revision}:{config}", file=sys.stderr)
    endpoint = f"http://127.0.0.1:{port}/v1"
    environment = {"PATH": "/usr/bin:/bin", "LC_ALL": "C", "HOME": str(work / "home"),
                   "CODEX_HOME": str(work / "codex-home")}
    override = ("-c", f'model_providers.factory_openai.base_url="{endpoint}"')
    binary = Path("/opt/factory/bin/codex")
    with binary.open("rb") as stream:
        harness = hashlib.file_digest(stream, "sha256").hexdigest()
    if harness != HARNESS_SHA256:
        return 1
    with (work / "codex-home/config.toml").open("rb") as stream:
        compiled_url = tomllib.load(stream)["model_providers"]["factory_openai"]["base_url"]
    result = read_inventory(binary, str(checkout), environment, override)
    readback = check_inventory(result, work, str(checkout), endpoint)
    readback.update(manifest_sha256=manifest, config_sha256=config,
                    harness_version=result["thread"]["thread"]["cliVersion"], harness_sha256=harness,
                    declared_upstream=compiled_url,
                    route={"transport": "http", "protocol": "openai-responses", "upstream": endpoint,
                           "auth_mode": "synthetic-bearer", "authority": transport})
    raw = json.dumps(readback, sort_keys=True, separators=(",", ":")).encode()
    encoded = base64.b64encode(raw).decode()
    if len(encoded) > 1600:
        return 1
    print("FACTORY_EFFECTIVE_PROFILE " + encoded, file=sys.stderr, flush=True)
    return 0


if __name__ == "__main__":
    try:
        command = sys.argv[1]
        if command == "serve":
            if any(value not in ("true", "false") for value in sys.argv[6:8]):
                sys.exit(2)
            sys.exit(serve(Path(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4]), sys.argv[5],
                           sys.argv[6] == "true", sys.argv[7] == "true"))
        if command == "verify":
            sys.exit(verify(Path(sys.argv[2])))
        if command == "reviewed-prompt":
            print(CLAMP_PROMPT)
            sys.exit(0)
        if command == "verify-provider":
            sys.exit(verify_provider(Path(sys.argv[2])))
        if command == "stage":
            sys.exit(stage(Path(sys.argv[2]), *sys.argv[3:]))
        if command == "mounted":
            sys.exit(mounted(*sys.argv[2:]))
    except (OSError, ValueError, TypeError, KeyError, IndexError, AssertionError, subprocess.SubprocessError):
        sys.exit(1)
    sys.exit(2)
