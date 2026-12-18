import hashlib
import os
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import Mock, patch


QUEUE = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/subscription-queue.py"))


class SubscriptionQueueTest(unittest.TestCase):
    def setUp(self):
        self.directory = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        (self.directory / "issue.txt").write_text("synthetic")
        (self.directory / "scope.json").write_text("{}")
        self.console = Mock(return_value=0)
        self.ready = Mock(return_value=True)
        self.boot = Mock(return_value="ab12")
        self.build = Mock()
        self.uid = os.getuid()
        if self.uid == 0:
            self.skipTest("queue requires an unprivileged user")
        self.pin = QUEUE["fingerprint"](self.directory, self.uid)[0]
        self.enterContext(patch.dict(QUEUE["dispatch"].__globals__, console_user=self.console,
                                    boot_id=self.boot, ready=self.ready))
        self.enterContext(patch("runpy.run_path", return_value={
            "verify_base": Mock(), "TARGET": "Makefile", "sha": lambda b: hashlib.sha256(b).hexdigest(), "build": self.build}))

    def tick(self, role="worker"):
        return QUEUE["dispatch"](role, self.directory, self.uid, self.pin)

    def test_waits_for_same_boot_login_and_dependencies(self):
        self.assertEqual(self.tick(), "waiting for controller or login")
        self.assertEqual(self.tick("controller"), "queued")
        self.assertEqual(self.tick(), "waiting for controller or login")
        self.console.return_value = self.uid + 1
        self.tick()
        self.console.return_value = self.uid
        self.boot.return_value = "ab13"
        self.tick()
        self.ready.assert_not_called()
        self.tick("controller")
        self.ready.return_value = False
        self.assertEqual(self.tick(), "waiting for subscription or verifier")
        self.build.assert_not_called()
        self.ready.return_value = True
        self.build.side_effect = lambda *a, **kw: a[4].mkdir()
        self.assertEqual(self.tick(), "proposal verified")
        self.assertEqual(self.tick(), "already claimed")
        self.build.assert_called_once()

    def test_refuses_drift_and_cancellation(self):
        self.tick("controller")
        (self.directory / "issue.txt").write_text("other")
        with self.assertRaisesRegex(ValueError, "changed"):
            self.tick()
        (self.directory / "cancel").touch()
        self.assertEqual(self.tick(), "cancelled")
        self.build.assert_not_called()

    def test_logout_before_dispatch_blocks_work(self):
        self.tick("controller")
        self.console.side_effect = [self.uid, self.uid + 1]
        with self.assertRaisesRegex(ValueError, "session changed"):
            self.tick()
        self.build.assert_not_called()

    def test_refuse_oversized_or_streaming_inputs(self):
        for name, size in (("issue.txt", 4096), ("scope.json", 16384)):
            path = self.directory / name
            original = path.read_bytes()
            path.write_bytes(b"x" * (size + 1))
            with self.assertRaisesRegex(ValueError, "oversized"):
                self.tick("controller")
            path.unlink()
            os.mkfifo(path)
            with self.assertRaisesRegex(ValueError, "invalid"):
                self.tick("worker")
            path.unlink()
            path.write_bytes(original)
        self.ready.assert_not_called()
