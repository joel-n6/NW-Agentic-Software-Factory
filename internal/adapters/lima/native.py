"""Synthetic one-request Responses fixture. There is no upstream client."""
import hashlib
import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import sys
import time

MODEL = "gpt-6.2-sol"
PROMPT = "Reply with FACTORY_SMOKE_OK and nothing else."
REPLY = "FACTORY_SMOKE_OK"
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


def accepted(body):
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
            if value == PROMPT:
                user_prompts += 1
            elif value.startswith("<environment_context>") and value.endswith("</environment_context>") and PROMPT not in value:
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
    return b"FACTORY_CANDIDATE_AGENTS_MARKER" not in body and b"factory-candidate-skill-marker" not in body


def response():
    item = {"type": "message", "role": "assistant", "id": MESSAGE_ID, "status": "completed",
            "content": [{"type": "output_text", "text": REPLY, "annotations": []}]}
    usage = {**USAGE, "total_tokens": sum(USAGE.values()),
             "input_tokens_details": {"cached_tokens": 0}, "output_tokens_details": {"reasoning_tokens": 0}}
    completed = {"id": RESPONSE_ID, "model": MODEL, "status": "completed", "output": [item], "usage": usage}
    events = [
        {"type": "response.created", "response": {"id": RESPONSE_ID, "model": MODEL}},
        {"type": "response.output_item.done", "output_index": 0, "item": item},
        {"type": "response.completed", "response": completed},
    ]
    return "".join("data: " + json.dumps(event, separators=(",", ":")) + "\n\n" for event in events).encode()


class Gate(BaseHTTPRequestHandler):
    def setup(self):
        self.request.settimeout(3)
        super().setup()

    def log_message(self, *_):
        pass

    def do_POST(self):
        if self.path != "/v1/responses" or self.headers.get_all("Authorization") != [AUTHORIZATION]:
            self.send_error(403)
            return
        if self.headers.get("Transfer-Encoding") or self.headers.get_content_type() != "application/json":
            self.send_error(400)
            return
        try:
            size = int(self.headers["Content-Length"])
            if not 1 <= size <= MAX_REQUEST:
                raise ValueError("out of bounds")
            body = self.rfile.read(size)
            if len(body) != size or not accepted(body) or time.time() >= self.server.deadline:
                raise ValueError("unexpected request")
        except (OSError, ValueError, TypeError, AttributeError, KeyError, RecursionError):
            self.send_error(422)
            return
        try:
            with (self.server.record / "native-served").open("x") as permit:
                permit.write("synthetic-response-v1\n")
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
        stream = response()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(stream)))
        self.end_headers()
        self.wfile.write(stream)


def serve(record, deadline, delay):
    if time.time() >= deadline:
        return 124
    with HTTPServer(("127.0.0.1", 0), Gate) as gate:
        gate.timeout = 0.2
        gate.deadline, gate.record, gate.delay = deadline, record, delay
        with (record / "native-port").open("x") as ready:
            ready.write(str(gate.server_address[1]) + "\n")
        while time.time() < deadline:
            gate.handle_request()
    return 124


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


if __name__ == "__main__":
    base = Path(sys.argv[2])
    try:
        sys.exit(serve(base, int(sys.argv[3]), int(sys.argv[4])) if sys.argv[1] == "serve" else verify(base))
    except (OSError, ValueError, TypeError, KeyError, IndexError):
        sys.exit(1)
