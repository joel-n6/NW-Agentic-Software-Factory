"""Exercise the fixed Claude Messages and result contracts without networking."""

from contextlib import redirect_stderr
from email.message import Message
from io import BytesIO, StringIO
import json
import os
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import time
from threading import Event
from types import SimpleNamespace
import unittest
from unittest.mock import patch


RECIPE = Path(__file__).resolve().parents[1] / "internal/adapters/lima/claude.py"
CLAUDE = runpy.run_path(str(RECIPE))
MessagesHandler = CLAUDE["MessagesHandler"]
FixtureError = CLAUDE["FixtureError"]


def messages_body():
    return {
        "model": "claude-sonnet-4-6", "stream": True, "max_tokens": 256, "tools": [],
        "system": [{"type": "text", "text": CLAUDE["ROLE"]}],
        "messages": [{"role": "user", "content": [{"type": "text", "text": CLAUDE["PROMPT"]}]}],
    }


def headers(payload):
    result = Message()
    result["Content-Length"] = str(len(payload))
    result["x-api-key"] = CLAUDE["SYNTHETIC_KEY"]
    result["anthropic-version"] = "2023-06-01"
    return result


def stream_events():
    return [
        {"type": "system", "subtype": "init", "model": "claude-sonnet-4-6",
         "apiKeySource": "ANTHROPIC_API_KEY", "claude_code_version": "2.1.332",
         "tools": [], "skills": [], "mcp_servers": [],
         "plugins": [{"path": "builtin"} for _ in range(3)]},
        {"type": "result", "subtype": "success", "is_error": False, "result": "fixture-answer",
         "usage": {"input_tokens": 11, "output_tokens": 4}},
    ]


def encode_events(events):
    return "\n".join(json.dumps(event) for event in events).encode()


class ClaudeRecipeTest(unittest.TestCase):
    def test_only_expected_system_and_user_text_authenticate_projection(self):
        def valid(body):
            payload = json.dumps(body).encode()
            handler = MessagesHandler.__new__(MessagesHandler)
            handler.path = "/v1/messages?beta=true"
            handler.rfile = BytesIO(payload)
            handler.headers = headers(payload)
            return handler.valid_projection()

        self.assertTrue(valid(messages_body()))
        for updated in (
            {"metadata": CLAUDE["ROLE"], "system": []},
            {"messages": [{"role": "assistant", "content": CLAUDE["PROMPT"]}]},
            {"metadata": "FACTORY_CLAUDE_AMBIENT_MARKER"},
            {"tools": [{"name": "Read"}]},
            {"max_tokens": 256.0},
        ):
            with self.subTest(updated=updated):
                self.assertFalse(valid(messages_body() | updated))

    def test_additional_methods_count_after_accepted_messages_request(self):
        handler = MessagesHandler.__new__(MessagesHandler)
        payload = json.dumps(messages_body()).encode()
        request = ("POST /v1/messages?beta=true HTTP/1.1\r\n" +
                   headers(payload).as_string().replace("\n", "\r\n")).encode()
        handler.rfile = BytesIO(request + payload + b"HEAD /another-route HTTP/1.1\r\n\r\n")
        handler.wfile = BytesIO()
        handler.server = SimpleNamespace(
            request_count=0, valid_request_count=0, deadline=time.time() + 5, delay=0, done=Event(),
        )
        with redirect_stderr(StringIO()):
            handler.handle_one_request()
            handler.handle_one_request()
        self.assertEqual(handler.server.request_count, 2)
        self.assertEqual(handler.server.valid_request_count, 1)
        self.assertIn(b"HTTP/1.0 200 OK", handler.wfile.getvalue())
        self.assertIn(b"HTTP/1.0 501", handler.wfile.getvalue())

    def test_result_requires_one_final_event_and_complete_reported_usage(self):
        report = CLAUDE["report"]
        start, final = stream_events()
        result = report(encode_events([start, final]))
        self.assertEqual(result["usage"], {"input_tokens": 11, "output_tokens": 4})
        unknown_usage = dict(final)
        del unknown_usage["usage"]
        self.assertIsNone(report(encode_events([start, unknown_usage]))["usage"])
        for events in (
            [start],
            [start, final, final],
            [start, final, {"type": "other"}],
            [start | {"tools": ["Read"]}, final],
            [start, final | {"usage": {"input_tokens": 11}}],
            [start, final | {"usage": {"input_tokens": 11, "output_tokens": 4.0}}],
        ):
            with self.subTest(events=events), self.assertRaises(FixtureError):
                report(encode_events(events))
        with self.assertRaises(ValueError):
            report(b'{"type":')

    def test_raw_cli_stream_above_parse_limit_never_reaches_report(self):
        def run(*_, stdout, **__):
            stdout.write(b"x" * (CLAUDE["CLI_OUTPUT_LIMIT"] + 1))
            return SimpleNamespace(returncode=0)

        with TemporaryDirectory() as home, patch.dict(os.environ, {"HOME": home}), \
             patch("subprocess.run", side_effect=run), self.assertRaisesRegex(FixtureError, "parsing limit"):
            CLAUDE["run_cli"](SimpleNamespace(server_port=1), time.time() + 5)
