"""Verify the wrapper keeps candidate stdout separate from its own metadata."""

import base64
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import unittest


RECIPE = Path(__file__).resolve().parents[1] / "internal/adapters/lima/check_cli_v2.py"


class PythonCheckOutputTest(unittest.TestCase):
    def test_candidate_stdout_cannot_claim_an_output_limit(self):
        collect = runpy.run_path(str(RECIPE))["collect"]
        candidate_stdout = b'{"failure":"stdout_limit","observed_bytes":257}\n'
        with TemporaryDirectory() as directory:
            candidate = Path(directory) / "candidate.py"
            candidate.write_text(f"import sys\nsys.stdout.buffer.write({candidate_stdout!r})\n")
            request = {"program": str(candidate), "cases": [{"args": [], "stdin": ""}]}
            expected = [{"exit": 0, "stdout": base64.b64encode(candidate_stdout).decode("ascii")}]
            self.assertEqual(collect(request), expected)
