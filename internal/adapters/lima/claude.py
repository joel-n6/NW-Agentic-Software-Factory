"""Run one pinned Claude Code turn against a private synthetic Messages server."""

import hashlib
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
from threading import Event, Thread
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlsplit


BINARY = Path("/opt/factory/bin/claude")
BINARY_SHA256 = "50c305fcb8912851ce774429131d94ed6f84edbe3d8d0ed7a59dade5d893acc0"
VERSION = "2.1.332"
MODEL = "claude-sonnet-4-6"
ROLE = "FACTORY_CLAUDE_REVIEWED_ROLE. No tools or repository work are authorized."
PROMPT = "Produce the fixed fixture text."
ANSWER = "fixture-answer"
AMBIENT = b"FACTORY_CLAUDE_AMBIENT_MARKER"
SYNTHETIC_KEY = "factory-claude-fixture-only"
MAX_OUTPUT_TOKENS = 256
INPUT_TOKENS = 11
OUTPUT_TOKENS = 4
BUILTIN_PLUGINS = 3
REQUEST_LIMIT = 256 * 1024
CLI_OUTPUT_LIMIT = 64 * 1024


class FixtureError(Exception):
    """A diagnostic that can be reported without printing harness or wire data."""


def event(kind, **values):
    return f"event: {kind}\ndata: {json.dumps(dict(type=kind, **values))}\n\n".encode()


def response_stream():
    return b"".join((
        event("message_start", message={
            "id": "msg_factory_fixture", "type": "message", "role": "assistant",
            "model": MODEL, "content": [], "stop_reason": None, "stop_sequence": None,
            "usage": {"input_tokens": INPUT_TOKENS, "output_tokens": 1,
                      "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
        }),
        event("content_block_start", index=0, content_block={"type": "text", "text": ""}),
        event("content_block_delta", index=0, delta={"type": "text_delta", "text": ANSWER}),
        event("content_block_stop", index=0),
        event("message_delta", delta={"stop_reason": "end_turn", "stop_sequence": None},
              usage={"output_tokens": OUTPUT_TOKENS}),
        event("message_stop"),
    ))


class MessagesFixture(HTTPServer):
    def __init__(self, deadline, delay):
        self.deadline = deadline
        self.delay = delay
        self.done = Event()
        self.request_count = 0
        self.valid_request_count = 0
        super().__init__(("127.0.0.1", 0), MessagesHandler)

    def handle_error(self, *_):
        # Keep unexpected request parse errors and disconnects out of evidence.
        pass


class MessagesHandler(BaseHTTPRequestHandler):
    timeout = 3

    def log_message(self, *_):
        pass

    def send_data(self, status, content_type, payload):
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(payload)))
        self.send_header("request-id", "req_factory_fixture")
        self.end_headers()
        self.wfile.write(payload)

    def send_error(self, code, message=None, explain=None):
        self.send_data(code, "application/json",
                       b'{"type":"error","error":{"type":"invalid_request_error","message":"fixture"}}')

    def parse_request(self):
        self.server.request_count += 1
        return super().parse_request()

    def do_POST(self):
        if self.server.request_count != 1 or not self.valid_projection():
            self.send_error(400)
            return
        self.server.valid_request_count += 1
        # Tests can hold the actual native request in flight for supervisor stop.
        print("Claude fixture: request accepted", file=sys.stderr, flush=True)
        delay = min(self.server.delay, max(0.0, self.server.deadline - time.time()))
        if self.server.done.wait(delay) or time.time() >= self.server.deadline:
            return
        self.send_data(200, "text/event-stream", response_stream())

    def valid_projection(self):
        url = urlsplit(self.path)
        if (
            url.path != "/v1/messages" or url.query not in ("", "beta=true")
            or self.headers.get_all("x-api-key") != [SYNTHETIC_KEY]
            or self.headers.get_all("anthropic-version") != ["2023-06-01"]
            or self.headers.get("Authorization") is not None
        ):
            return False
        try:
            length, = self.headers.get_all("Content-Length") or []
            length = int(length)
            if not 0 < length <= REQUEST_LIMIT:
                return False
            raw = self.rfile.read(length)
            body = json.loads(raw)
        except (ValueError, OSError):
            return False
        if len(raw) != length or not isinstance(body, dict) or AMBIENT in raw:
            return False
        messages = body.get("messages")
        return (
            body.get("model") == MODEL and body.get("stream") is True
            and type(body.get("max_tokens")) is int and body["max_tokens"] == MAX_OUTPUT_TOKENS
            and body.get("tools", []) == [] and contains_text(body.get("system"), ROLE)
            and isinstance(messages, list)
            and any(isinstance(message, dict) and message.get("role") == "user"
                    and contains_text(message.get("content"), PROMPT) for message in messages)
        )


def contains_text(blocks, value):
    if isinstance(blocks, str):
        return value in blocks
    return isinstance(blocks, list) and any(
        isinstance(block, dict) and block.get("type") == "text"
        and isinstance(block.get("text"), str) and value in block["text"]
        for block in blocks
    )


def run_cli(server, deadline):
    home = os.environ["HOME"]
    remaining = deadline - time.time()
    if remaining <= 0:
        raise FixtureError("deadline elapsed before CLI launch")
    cli_env = {
        "PATH": "/usr/bin:/bin", "LC_ALL": "C", "TERM": "dumb", "HOME": home,
        "TMPDIR": home, "CLAUDE_CODE_TMPDIR": home, "CLAUDE_CONFIG_DIR": home + "/settings",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "DISABLE_AUTOUPDATER": "1",
        "ANTHROPIC_BASE_URL": f"http://127.0.0.1:{server.server_port}",
        "ANTHROPIC_API_KEY": SYNTHETIC_KEY, "CLAUDE_CODE_MAX_RETRIES": "0",
        "CLAUDE_CODE_MAX_OUTPUT_TOKENS": str(MAX_OUTPUT_TOKENS),
        "API_TIMEOUT_MS": str(min(65000, max(1, int(remaining * 1000)))),
    }
    command = (
        str(BINARY), "--bare", "-p", PROMPT, "--tools", "", "--setting-sources", "",
        "--strict-mcp-config", "--mcp-config", '{"mcpServers":{}}',
        "--append-system-prompt", ROLE, "--output-format", "stream-json", "--verbose",
        "--max-turns", "1", "--model", MODEL, "--no-session-persistence", "--disable-slash-commands",
    )
    # The supervised unit applies a per-file write limit. Read an even smaller
    # bounded window and keep raw CLI streams out of the guest receipt.
    with tempfile.TemporaryFile(dir=home) as stdout, tempfile.TemporaryFile(dir=home) as stderr:
        result = subprocess.run(command, env=cli_env, stdin=subprocess.DEVNULL,
                                stdout=stdout, stderr=stderr, timeout=remaining, check=False)
        if result.returncode:
            raise FixtureError("native CLI did not complete")
        stdout.seek(0)
        output = stdout.read(CLI_OUTPUT_LIMIT + 1)
    if len(output) > CLI_OUTPUT_LIMIT:
        raise FixtureError("native result exceeded the parsing limit")
    return output


def report(output):
    events = [json.loads(line) for line in output.splitlines()]
    if not events or any(not isinstance(item, dict) for item in events):
        raise FixtureError("native CLI output is missing its event stream")
    starts = [item for item in events if item.get("type") == "system" and item.get("subtype") == "init"]
    results = [item for item in events if item.get("type") == "result"]
    if len(starts) != 1 or len(results) != 1 or results[0] is not events[-1]:
        raise FixtureError("native CLI output is missing a unique terminal event")
    initial, terminal = starts[0], results[0]
    plugins = initial.get("plugins")
    if (
        initial.get("model") != MODEL or initial.get("claude_code_version") != VERSION
        or initial.get("apiKeySource") != "ANTHROPIC_API_KEY"
        or initial.get("tools") != [] or initial.get("mcp_servers") != [] or initial.get("skills") != []
        or not isinstance(plugins, list) or len(plugins) != BUILTIN_PLUGINS
        or any(not isinstance(plugin, dict) or plugin.get("path") != "builtin" for plugin in plugins)
        or terminal.get("subtype") != "success" or terminal.get("is_error") is not False
        or terminal.get("result") != ANSWER
    ):
        raise FixtureError("native CLI events do not match the pinned fixture")
    observed = terminal.get("usage")
    usage = None
    if observed is not None:
        expected = {"input_tokens": INPUT_TOKENS, "output_tokens": OUTPUT_TOKENS}
        if not isinstance(observed, dict) or any(
            type(observed.get(field)) is not int or observed[field] != count
            for field, count in expected.items()
        ):
            raise FixtureError("native CLI reported unexpected synthetic usage")
        usage = {field: observed[field] for field in expected}
    return {
        "artifact_sha256": hashlib.sha256(terminal["result"].encode()).hexdigest(),
        "harness_version": initial["claude_code_version"], "harness_sha256": BINARY_SHA256,
        "model": initial["model"], "protocol": "anthropic-messages", "request_count": 1,
        "tool_count": len(initial["tools"]), "mcp_server_count": len(initial["mcp_servers"]),
        "skill_count": len(initial["skills"]), "builtin_plugin_count": len(plugins),
        "max_output_tokens": MAX_OUTPUT_TOKENS, "usage": usage,
    }


def main():
    deadline, delay = (int(arg) for arg in sys.argv[1:])
    if os.getuid() == 0 or {name for _, name in socket.if_nameindex()} != {"lo"}:
        raise FixtureError("isolated unprivileged loopback is unavailable")
    # The root-side preflight verifies the binary and file ownership before this
    # unit starts. ProtectSystem=strict keeps the pin immutable for the child.
    with MessagesFixture(deadline, delay) as server:
        thread = Thread(target=server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        thread.start()
        try:
            output = run_cli(server, deadline)
        finally:
            server.done.set()
            server.shutdown()
            thread.join()
    if server.request_count != 1 or server.valid_request_count != 1:
        raise FixtureError("native CLI did not issue exactly one approved Messages request")
    print(json.dumps(report(output), separators=(",", ":")))


if __name__ == "__main__":
    try:
        main()
    except FixtureError as failure:
        sys.exit(f"Claude fixture: {failure}")
    except (ValueError, OSError, subprocess.TimeoutExpired):
        sys.exit("Claude fixture: native result unavailable")
