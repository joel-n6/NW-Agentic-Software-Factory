import hashlib
import json
import os
from pathlib import Path
import runpy
import subprocess
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import Mock, patch


ROOT = Path(__file__).resolve().parents[1]
fixture = runpy.run_path(str(ROOT / "scripts/check-supervised-gateway.py"))
load_preview = fixture["load_reviewed_preview"]
model = fixture["native_fixture"]["MODEL"]


def sha(data):
    return hashlib.sha256(data).hexdigest()


class PublicTaskQuoteFixtureTest(unittest.TestCase):
    def setUp(self):
        directory = self.enterContext(TemporaryDirectory())
        self.work = Path(directory).resolve()
        self.task = self.work / "task.json"
        self.basis = self.work / "basis.json"
        self.task.write_text(json.dumps({"task": {}, "preimage": '$record "x"\n', "model": ""}))
        self.prompt = "Keep the exact `$record` value and café.\n"
        self.common = {"input": [{"type": "message", "role": "user", "content": [{"type": "input_text", "text": self.prompt}]}],
                       "model": model, "parallel_tool_calls": False, "tool_choice": "none", "tools": []}
        self.generation = fixture["canonical_body"]({**self.common, "max_output_tokens": 512,
                                                    "service_tier": "default", "store": False, "stream": True})
        self.count = fixture["canonical_body"](self.common)
        self.prices = {"model": model, "projected_request_sha256": sha(self.generation), "max_input_tokens": 101,
                       "input_micro_usd_per_million": 400_000, "cache_write_micro_usd_per_million": 500_000,
                       "output_micro_usd_per_million": 1_600_000, "notes": "retained only as raw basis evidence"}
        self.basis.write_text(json.dumps(self.prices, indent=2) + "\n")

    def authorizer(self, *args):
        self.assertEqual(args[:3], (self.work / "factory-spend-authz", "public-task-projection", "--input"))
        self.assertEqual(args[3].read_bytes(), self.task.read_bytes())
        if args[4:] == ("--format", "generation"):
            return self.generation
        if args[4:] == ("--format", "input-tokens"):
            return self.count
        self.assertEqual(args[4:], ())
        return json.dumps({"binding": {"prompt_sha256": sha(self.prompt.encode())},
                           "request_sha256": sha(self.generation)}).encode()

    def test_uses_exact_go_projection_and_raw_price_evidence(self):
        with patch.dict(load_preview.__globals__, run=self.authorizer):
            result = load_preview(self.work, self.task, self.basis)
        self.assertEqual(result["prompt"], self.prompt)
        self.assertEqual(result["task"]["model"], "")
        self.assertEqual(result["model"], model)
        self.assertEqual(result["input_tokens_sha256"], sha(self.count))
        self.assertEqual(result["price_sha256"], sha(self.basis.read_bytes()))
        self.assertEqual(result["amount_micro_usd"], 870)
        self.assertNotIn("notes", result)
        self.assertEqual(result["projection"]["request_sha256"], sha(self.generation))

    def test_rejects_mismatched_generation_and_count(self):
        mismatches = (
            ({"projected_request_sha256": "0" * 64}, self.count, ValueError, "exact reviewed Sol generation"),
            ({}, fixture["canonical_body"]({**self.common, "tools": None}), AssertionError, "fixture condition failed"),
        )
        for price, count, error, message in mismatches:
            with self.subTest(price=price, count=count):
                (self.work / "reviewed-preview-task.json").unlink(missing_ok=True)
                self.basis.write_text(json.dumps({**self.prices, **price}))
                self.count = count
                with patch.dict(load_preview.__globals__, run=self.authorizer):
                    with self.assertRaisesRegex(error, message):
                        load_preview(self.work, self.task, self.basis)

    def test_rejects_unsupported_amounts_and_authority_fields(self):
        for change in ({"max_input_tokens": True}, {"output_micro_usd_per_million": 1.5},
                       {"input_micro_usd_per_million": 0}, {"cache_write_micro_usd_per_million": (1 << 63) - 1},
                       {"model": "gpt-6-luna"}, {"max_output_tokens": 1024}, {"permit": True}, {"source": {}}):
            with self.subTest(change=change):
                self.basis.write_text(json.dumps({**self.prices, **change}))
                with patch.dict(load_preview.__globals__, run=Mock()) as environment:
                    with self.assertRaises(ValueError):
                        load_preview(self.work, self.task, self.basis)
                    environment["run"].assert_not_called()

    def test_rejects_aliases_and_malformed_input_files(self):
        alias = self.work / "alias.json"
        os.link(self.task, alias)
        with self.assertRaisesRegex(ValueError, "distinct files"):
            load_preview(self.work, self.task, alias)
        symlink = self.work / "pointer.json"
        symlink.symlink_to(self.task)
        with self.assertRaisesRegex(ValueError, "bounded regular"):
            load_preview(self.work, symlink, self.basis)
        for contents in (b"\xff", b'{"model":"one","model":"two"}', b" " * 65537):
            self.basis.write_bytes(contents)
            with self.assertRaisesRegex(ValueError, "bounded regular"):
                load_preview(self.work, self.task, self.basis)

    def test_failed_go_validation_does_not_print_task(self):
        failure = subprocess.CalledProcessError(1, ["synthetic"], stderr=b"private source sentinel")
        with patch.dict(load_preview.__globals__, run=Mock(side_effect=failure)):
            with self.assertRaisesRegex(ValueError, "^reviewed public task could not be projected$"):
                load_preview(self.work, self.task, self.basis)
