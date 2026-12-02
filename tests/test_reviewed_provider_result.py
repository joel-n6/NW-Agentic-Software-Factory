import json
from pathlib import Path
import runpy
import unittest

fixture = runpy.run_path(str(Path(__file__).resolve().parents[1] / "internal/adapters/lima/native.py"))


class ReviewedProviderResultTest(unittest.TestCase):
    def setUp(self):
        raw = fixture["response"](gateway=True, observed_model=fixture["MODEL"],
                                  reply="def clamp_percent(value):\n    return max(0, min(100, value))\n")
        self.events = [json.loads(line[6:]) for line in raw.splitlines() if line.startswith(b"data: ")]

    def verify(self):
        stream = b"".join(b"data: " + json.dumps(event).encode() + b"\n\n" for event in self.events)
        return fixture["provider_response"](stream, ["req_fixture"])

    def test_unknown_usage_is_not_zero_usage(self):
        known = self.verify()
        self.assertEqual((known["native_provider_input"], known["native_provider_output"]), (12, 4))
        del self.events[-1]["response"]["usage"]
        unknown = self.verify()
        self.assertNotIn("native_provider_input", unknown)
        self.assertNotIn("native_provider_output", unknown)

    def test_refuses_tool_output_in_a_completed_stream(self):
        self.events[1]["item"]["type"] = "function_call"
        with self.assertRaises(ValueError):
            self.verify()

    def test_refuses_incomplete_stream_and_overage(self):
        completed = self.events.pop()
        with self.assertRaises(ValueError):
            self.verify()
        self.events.append(completed)
        completed["response"]["usage"].update(output_tokens=513, total_tokens=525)
        with self.assertRaises(ValueError):
            self.verify()
