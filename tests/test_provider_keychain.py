"""Old launch instructions must stop before touching funding, Keychain or a guest."""
from pathlib import Path
import subprocess
import sys
import unittest

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"


class RetiredProviderRoute(unittest.TestCase):
    def test_old_entry_points_direct_operators_to_the_broker(self):
        for script, command in (("provider_keychain.py", "enroll"), ("reviewed-provider-release.py", "activate"),
                                ("reviewed-provider-release.py", "reserve-funded-task")):
            with self.subTest(command=command):
                result = subprocess.run([sys.executable, "-I", SCRIPTS / script, command],
                                        stdin=subprocess.DEVNULL, capture_output=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(result.stdout, b"")
                self.assertIn(b"factory-credential-broker", result.stderr)
