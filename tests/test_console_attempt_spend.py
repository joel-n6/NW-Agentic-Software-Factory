"""Exercise the attempt spending fields in the shipped console script."""

import os
import shutil
import subprocess
import unittest
from pathlib import Path


class ConsoleAttemptSpendTest(unittest.TestCase):
    def test_exact_attempt_amounts_and_unknown_spend(self):
        node = shutil.which("node")
        if node is None:
            if os.environ.get("CI"):
                self.fail("Node is required for the attempt spending regression")
            self.skipTest("Node is not installed")
        script = Path(__file__).with_name("console_attempt_spend.mjs")
        subprocess.run([node, str(script)], check=True, timeout=60)
