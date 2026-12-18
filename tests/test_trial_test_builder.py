"""Offline checks for the local proposal boundary. Never run generated code here."""
import json
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import Mock, patch


ROOT = Path(__file__).resolve().parents[1]
WORKER = runpy.run_path(str(ROOT / "scripts/build-trial-test.py"))
BEFORE = (ROOT / WORKER["TARGET"]).read_bytes()


class TrialTestBuilderTest(unittest.TestCase):
    def test_rejects_unsupported_code(self):
        for body in ("import os", "open('file')", "self.fail()", "while True: pass", "save = 3",
                     "launch.call_count = 42", "x = __builtins__", "x = self.__class__", "x" * 1801):
            with self.subTest(body=body[:32]), self.assertRaises(ValueError):
                WORKER["render"](BEFORE, body)

    def test_exact_append(self):
        result = WORKER["render"](BEFORE, 'save(False)\nattempt("cold-a")')
        self.assertTrue(result.startswith(BEFORE))
        self.assertLessEqual(len(result), 8192)
        compile(result, "proposal", "exec")

    def test_model_pin_and_truncation(self):
        local = Mock(return_value={"models": []})
        with patch.dict(WORKER["generate"].__globals__, local=local):
            with self.assertRaisesRegex(ValueError, "pin mismatch"):
                WORKER["generate"]("test", BEFORE)
            self.assertEqual(local.call_count, 1)
            tags = {"models": [{"name": WORKER["MODEL"], "digest": WORKER["DIGEST"]}]}
            local.side_effect = [tags, {"model": WORKER["MODEL"], "done": False}, tags]
            with self.assertRaisesRegex(ValueError, "incomplete"):
                WORKER["generate"]("test", BEFORE)

    def test_scope_and_bounded_repair(self):
        issue = b"synthetic"
        criteria = WORKER["sha"](issue)
        scope = dict(file=WORKER["TARGET"], preimage_sha256=WORKER["sha"](BEFORE), base_revision="base")
        build = WORKER["build"]
        generate = Mock(return_value=WORKER["render"](BEFORE, "save(False)"))
        verify = Mock(return_value="failed")
        with tempfile.TemporaryDirectory() as tmp, patch.dict(build.__globals__, generate=generate, verify=verify):
            out = Path(tmp) / "job"
            for changed in (dict(file="elsewhere"), dict(preimage_sha256="stale")):
                with self.assertRaises(ValueError):
                    build(issue, BEFORE, scope | changed, criteria, out)
            with self.assertRaises(ValueError):
                build(b"changed", BEFORE, scope, criteria, out)
            generate.assert_not_called()
            with self.assertRaisesRegex(ValueError, "twice"):
                build(issue, BEFORE, scope, criteria, out)
            self.assertEqual(generate.call_count, 2)
            self.assertFalse((out / "proposal.txt").exists())
            with self.assertRaises(FileExistsError):
                build(issue, BEFORE, scope, criteria, out)
            verify.side_effect = ["failed", ""]
            build(issue, BEFORE, scope, criteria, out.with_name("second"))
            self.assertEqual(json.loads((Path(tmp) / "second/builder.json").read_text())["attempts"], 2)

    def test_each_sandbox_challenge_is_required(self):
        verify = WORKER["verify"]
        candidate = WORKER["render"](BEFORE, 'save(False)\nattempt("cold-a")')
        expected = [True, True, False, False, False, False]
        for index in range(len(expected)):
            outcomes = expected.copy()
            outcomes[index] = not outcomes[index]
            sandbox = Mock(side_effect=outcomes)
            with self.subTest(index=index), patch.dict(verify.__globals__, sandbox=sandbox):
                self.assertTrue(verify(ROOT, candidate))
                self.assertEqual(sandbox.call_count, index + 1)
        with patch.dict(verify.__globals__, sandbox=Mock(side_effect=expected)):
            self.assertEqual(verify(ROOT, candidate), "")
