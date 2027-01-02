import json
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

ROOT = Path(__file__).resolve().parents[1]
D = runpy.run_path(str(ROOT / "scripts/journey_dispatch.py"))
J = D["J"]
Q = D["QUEUE"]


class DispatchIdentityTest(unittest.TestCase):
    def test_root_cannot_enroll(self):
        with self.assertRaisesRegex(ValueError, "incomplete admission"):
            D["identity"](ROOT, ROOT, "base", 0, "boot", "revision",
                          "2027-01-15T08:00:00Z", "2027-01-16T08:00:00Z")


@unittest.skipUnless(hasattr(os, "getuid") and os.getuid() != 0, "requires an unprivileged owner")
class DispatchTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.job = Path(tmp.name).resolve()
        self.issue = b"offline brief"
        (self.job / "issue.txt").write_bytes(self.issue)
        self.uid = os.getuid()
        self.root = runpy.run_path(str(ROOT / "tests/journey_fixture.py"))["prepare"](self, J)
        git = ["git", "-C", str(self.root)]
        subprocess.run([*git, "init", "--quiet"], check=True)
        subprocess.run([*git, "add", "--", *J["PINS"]], check=True)
        subprocess.run([*git, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                        "commit", "-qm", "Journey baseline", "--no-gpg-sign"], check=True)
        self.base = subprocess.check_output([*git, "rev-parse", "HEAD"], text=True).strip()
        self.attempt = Mock()
        self.authorize = Mock(return_value=True)
        self.ready = Mock(return_value=True)
        self.enterContext(patch.dict(J, CRITERIA=D["digest"](self.issue), attempt=self.attempt))
        self.enterContext(patch.dict(Q, boot_id=lambda:"boot", console_user=lambda:self.uid, ready=self.ready))
        self.enterContext(patch("time.time", return_value=1800000001))
        self.enterContext(patch("time.monotonic", return_value=100))
        self.grant = D["identity"](self.job, self.root, self.base, self.uid, "boot", "revision",
                                   "2027-01-15T08:00:00Z", "2027-01-16T08:00:00Z")

    def dispatch(self):
        raw = json.dumps(self.grant).encode()
        (self.job / "admission.json").write_bytes(raw)
        return D["dispatch"](self.job, self.root, D["digest"](raw), authorize=self.authorize)

    def test_wait_before_login_or_when_offline(self):
        with patch.dict(Q, console_user=lambda:0):
            self.assertEqual(self.dispatch(),"waiting")
        self.ready.assert_not_called()
        self.ready.return_value = False
        self.assertEqual(self.dispatch(),"waiting")
        self.attempt.assert_not_called()
        self.ready.return_value = True
        self.assertEqual(self.dispatch(),"verified_local_proposal")
        self.attempt.assert_called_once()
        (self.job/"claimed.json").touch()
        self.assertEqual(self.dispatch(),"claimed")
        self.attempt.assert_called_once()

    def test_changed_base_during_readiness_stops_before_generation(self):
        def advance(*args, **kwargs):
            subprocess.run(["git", "-C", str(self.root), "-c", "user.name=Fixture",
                            "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty",
                            "--no-gpg-sign", "-qm", "Changed base"], check=True)
            return True

        self.ready.side_effect = advance
        with self.assertRaisesRegex(ValueError, "stale checkout"):
            self.dispatch()
        self.attempt.assert_not_called()
        self.assertFalse((self.job / "claimed.json").exists())

    def test_changed_inputs(self):
        for key, value in [("boot","another"), ("base","stale"), ("attempts",2),
                           ("target","other.py"), ("provider","api"), ("worker",{}),
                           ("issued","2027-01-15T07:59:59Z"), ("expires","2027-01-15T08:00:01Z")]:
            with self.subTest(key=key), patch.dict(self.grant,{key:value}), self.assertRaises(ValueError):
                self.dispatch()
        self.attempt.assert_not_called()

    def test_hold_on_stop_or_expired_clock(self):
        for change in ("stop","expire","deny","session"):
            def interrupt(*args, **kwargs):
                if change=="stop":
                    (self.job/"cancel").touch()
                elif change=="expire":
                    D["time"].monotonic.return_value += 86401
                elif change=="deny":
                    self.authorize.return_value = False
                else:
                    Q["console_user"] = lambda:0
            self.attempt.side_effect = interrupt
            with self.subTest(change=change), self.assertRaises(ValueError):
                self.dispatch()
            (self.job/"cancel").unlink(missing_ok=True)
            self.authorize.return_value = True
        self.assertEqual(self.attempt.call_count,4)
