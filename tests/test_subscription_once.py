"""Synthetic enrollment inputs only. Never call Codex, Keychain or Docker."""
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch


ROOT = Path(__file__).resolve().parents[1]


class SingleRunTest(unittest.TestCase):
    def setUp(self):
        if os.getuid() == 0:
            self.skipTest("single-run enrollment requires an unprivileged user")
        self.lab = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.job = self.lab / "private"
        self.job.mkdir(mode=0o700)
        self.factory = self.lab / "factory"
        self.factory.write_bytes(b"fake")
        self.ns = runpy.run_path(str(ROOT / "scripts/subscription-once.py"))
        self.run_once = self.ns["execute"]
        self.worker = self.ns["WORKER"]
        self.queue = self.ns["QUEUE"]
        self.sha = self.ns["sha"]
        self.before = b"import unittest\n"
        source = self.lab / "source"
        self.target = source / self.ns["TARGET"]
        self.target.parent.mkdir(parents=True)
        self.target.write_bytes(self.before)
        self.scope = dict(base_revision="synthetic", file=self.ns["TARGET"], preimage_sha256=self.sha(self.before))
        (self.job / "issue.txt").write_bytes(b"offline test")
        (self.job / "scope.json").write_text(json.dumps(self.scope))
        self.generate = Mock(return_value=b"synthetic proposal")
        self.verify = Mock(return_value="")
        self.ready = Mock(return_value=True)
        self.enterContext(patch.dict(self.worker["build"].__globals__, ROOT=source, generate=self.generate, verify=self.verify,
                                     verify_base=Mock()))
        self.enterContext(patch.dict(self.worker, verify_base=Mock()))
        self.enterContext(patch.dict(self.queue, console_user=os.getuid, ready=self.ready))
        self.enterContext(patch.dict(self.run_once.__globals__, CRITERIA=self.sha(b"offline test"),
                                     ROOT=source, PREIMAGE=self.sha(self.before), validate_epoch=Mock()))

    def enroll(self):
        return self.ns["enroll"](self.job, self.factory, "synthetic", 24)

    def execute(self, pin):
        return self.run_once(self.job, self.factory, pin)

    def test_repair_and_replay(self):
        pin = self.enroll()
        data = json.loads((self.job / "single-run.json").read_bytes())
        window = datetime.fromisoformat(data["expires"]) - datetime.fromisoformat(data["issued"])
        self.assertEqual(window.total_seconds(), 86400)
        self.verify.side_effect = ["try again", ""]
        digest = self.execute(pin)
        self.assertEqual(digest, self.sha((self.job / "result.json").read_bytes()))
        self.assertEqual(json.loads((self.job / "attempt/builder.json").read_bytes())["attempts"], 2)
        for action in (self.enroll, lambda: self.execute(pin)):
            with self.assertRaises(ValueError):
                action()
        self.assertEqual(self.generate.call_count, 2)

    def test_concurrent_claim(self):
        pin = self.enroll()

        def try_once(_):
            try:
                return self.execute(pin)
            except (FileExistsError, ValueError):
                return None

        with ThreadPoolExecutor(2) as pool:
            self.assertEqual(sum(bool(x) for x in pool.map(try_once, range(2))), 1)
        self.generate.assert_called_once()

    def test_rejected_before_claim(self):
        pin = self.enroll()
        for path in ("issue.txt", "scope.json", "single-run.json"):
            target = self.job / path
            old = target.read_bytes()
            target.write_bytes(old + b" ")
            with self.assertRaises(ValueError):
                self.execute(pin)
            target.write_bytes(old)
        with self.assertRaises(ValueError):
            self.execute("wrong")
        self.factory.write_bytes(b"replaced")
        with self.assertRaises(ValueError):
            self.execute(pin)
        self.ready.assert_not_called()
        self.generate.assert_not_called()
        self.assertFalse((self.job / "claimed.json").exists())

    def test_changed_source_stops_before_claim(self):
        pin = self.enroll()
        self.target.write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "unexpected test file"):
            self.execute(pin)
        self.generate.assert_not_called()
        self.assertFalse((self.job / "claimed.json").exists())

    def test_scope_and_issue_at_enrollment(self):
        for key in self.scope:
            (self.job / "scope.json").write_text(json.dumps(dict(self.scope, **{key: "changed"})))
            with self.assertRaises(ValueError):
                self.enroll()
        (self.job / "scope.json").write_text(json.dumps(self.scope))
        (self.job / "issue.txt").write_bytes(b"other task")
        with self.assertRaises(ValueError):
            self.enroll()

    def test_clock_before_enrollment(self):
        pin = self.enroll()
        with patch("time.time", side_effect=[0, 0]):
            with self.assertRaisesRegex(ValueError, "expired"):
                self.execute(pin)
        self.ready.assert_not_called()
        self.generate.assert_not_called()

    def test_expiry_during_verification(self):
        pin = self.enroll()
        with patch("time.time", return_value=datetime.now().timestamp()) as clock:
            def expire(*args, **kwargs):
                clock.return_value += 86401
                return "retry"
            self.verify.side_effect = expire
            with self.assertRaisesRegex(ValueError, "expired"):
                self.execute(pin)
        self.generate.assert_called_once()
        self.assertTrue((self.job / "attempt/attempt-1.json").exists())
        self.assertFalse((self.job / "attempt/proposal.txt").exists())
        with self.assertRaisesRegex(ValueError, "claimed"):
            self.execute(pin)

    def test_cancel_before_result_and_duplicate_queue(self):
        pin = self.enroll()
        with self.assertRaisesRegex(ValueError, "single-run"):
            self.queue["dispatch"]("controller", self.job, os.getuid(), "unused")
        def cancel(*args, **kwargs):
            (self.job / "cancel").touch()
            return ""
        self.verify.side_effect = cancel
        with self.assertRaisesRegex(ValueError, "cancelled"):
            self.execute(pin)
        self.assertEqual(json.loads((self.job / "result.json").read_bytes())["state"], "held")
        self.assertFalse((self.job / "attempt/proposal.txt").exists())

    def test_two_rejections_consume_claim(self):
        pin = self.enroll()
        self.generate.side_effect = SyntaxError()
        with self.assertRaisesRegex(ValueError, "twice"):
            self.execute(pin)
        self.assertEqual(self.generate.call_count, 2)
        for n in (1, 2):
            self.assertTrue((self.job / f"attempt/attempt-{n}.json").exists())
        with self.assertRaisesRegex(ValueError, "claimed"):
            self.execute(pin)

    def test_interruption_is_terminal(self):
        pin = self.enroll()
        self.generate.side_effect = TimeoutError()
        with self.assertRaises(TimeoutError):
            self.execute(pin)
        with self.assertRaisesRegex(ValueError, "claimed"):
            self.execute(pin)
        self.generate.assert_called_once()

    def test_readiness_rechecks_expiry_before_subscription(self):
        ready = runpy.run_path(str(ROOT / "scripts/subscription-queue.py"))["ready"]
        guard = Mock(side_effect=[1, ValueError("expired")])
        status = Mock(returncode=0, stdout=b"Logged in using ChatGPT", stderr=b"")

        def launch(command, *, guard, **kwargs):
            guard()
            return status

        bounded = Mock(side_effect=launch)
        with patch.dict(self.worker["check_subscription"].__globals__, bounded=bounded,
                        subscription_environment=Mock(return_value={})):
            self.assertFalse(ready(dict(self.worker, bounded=bounded), guard=guard))
        self.assertEqual(guard.call_count, 2)
        self.assertEqual(bounded.call_args_list[0].args[0][1:3], ["image", "inspect"])
        self.assertEqual(bounded.call_args_list[1].args[0][-2:], ["login", "status"])

    def test_completion_guards_both_status_checks_and_generation(self):
        guard = Mock(return_value=1)
        bounded = Mock(return_value=Mock(returncode=0, stdout=b"Logged in using ChatGPT", stderr=b""))
        with patch.dict(self.worker["completion"].__globals__, bounded=bounded,
                        subscription_environment=Mock(return_value={})):
            self.worker["completion"]("synthetic", guard=guard)
        self.assertEqual([call.kwargs["guard"] for call in bounded.call_args_list], [guard] * 3)

    def test_expiry_during_readiness(self):
        pin = self.enroll()
        with patch("time.time", return_value=datetime.now().timestamp()) as clock:
            def expire(worker, *, guard):
                clock.return_value += 86401
                return True
            self.ready.side_effect = expire
            with self.assertRaisesRegex(ValueError, "expired"):
                self.execute(pin)
        self.assertFalse((self.job / "claimed.json").exists())
        self.generate.assert_not_called()

    def test_old_builders_cannot_dispatch_reserved_brief(self):
        build = self.worker["build"]
        digest = self.sha(b"offline test")
        with patch.dict(build.__globals__, ISSUE_40=digest):
            for guard in (None, lambda: None):
                with self.assertRaisesRegex(ValueError, "single-run"):
                    build(b"offline test", self.before, self.scope, digest, self.job / "attempt", guard=guard)
        self.generate.assert_not_called()

    def test_missing_operator_or_unavailable_subscription(self):
        pin = self.enroll()
        with patch.dict(self.queue, console_user=lambda: -1), self.assertRaisesRegex(ValueError, "session"):
            self.execute(pin)
        self.ready.return_value = False
        with self.assertRaisesRegex(ValueError, "unavailable"):
            self.execute(pin)
        self.assertFalse((self.job / "claimed.json").exists())
        self.generate.assert_not_called()

    def test_wrong_job_path_and_edited_window(self):
        pin = self.enroll()
        other = self.lab / "other"
        self.job.rename(other)
        with self.assertRaisesRegex(ValueError, "inputs changed"):
            self.run_once(other, self.factory, pin)
        other.rename(self.job)
        path = self.job / "single-run.json"
        grant = json.loads(path.read_bytes())
        grant["expires"] = "2099-01-01T00:00:00Z"
        path.write_text(json.dumps(grant))
        with self.assertRaisesRegex(ValueError, "digest changed"):
            self.execute(pin)
        self.ready.assert_not_called()

    def test_deadline_limits_child(self):
        command = [sys.executable, "-c", "import time; time.sleep(10)"]
        with self.assertRaises(subprocess.TimeoutExpired):
            self.worker["bounded"](command, guard=lambda: 0.1, timeout=5)
        with patch("subprocess.Popen") as spawn, self.assertRaisesRegex(ValueError, "expired"):
            self.worker["bounded"](command, guard=lambda: 0, timeout=5)
        spawn.assert_not_called()
