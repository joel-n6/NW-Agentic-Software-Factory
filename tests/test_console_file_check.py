"""Runs the console's Claude file-check regression under Node.

The page script has no JavaScript test harness, so this runs a dependency-free
Node script against the marked region of internal/dashboard/web/console.js.
Hosted runners provide Node; a local run without it is skipped, but CI fails.
"""

import os
import shutil
import subprocess
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("console_file_check.mjs")


class ConsoleFileCheckTest(unittest.TestCase):
    def test_reply_orderings(self):
        node = shutil.which("node")
        if node is None:
            if os.environ.get("CI"):
                self.fail("Node is required in CI for the console file-check regression")
            self.skipTest("Node is not installed")
        result = subprocess.run([node, str(SCRIPT)], capture_output=True, text=True, timeout=60, check=False)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


if __name__ == "__main__":
    unittest.main()
