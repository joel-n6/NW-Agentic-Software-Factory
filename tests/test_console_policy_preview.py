"""Exercise the release policy preview in the shipped console script."""

import os
import shutil
import subprocess
import unittest
from pathlib import Path


class ConsolePolicyPreviewTest(unittest.TestCase):
    def test_scope_and_invalidation(self):
        node = shutil.which("node")
        if node is None:
            if os.environ.get("CI"):
                self.fail("Node is required for the policy preview regression")
            self.skipTest("Node is not installed")
        script = Path(__file__).with_name("console_policy_preview.mjs")
        subprocess.run([node, str(script)], check=True, timeout=60)
