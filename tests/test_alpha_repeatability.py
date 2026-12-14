import contextlib
import hashlib
import io
import json
from pathlib import Path
import runpy
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
CHECK = runpy.run_path(str(SCRIPTS / "check-alpha-repeatability.py"))
GATEWAY = runpy.run_path(str(SCRIPTS / "check-supervised-gateway.py"))
PROGRESS = GATEWAY["synthetic_progress"]


class RepeatabilityTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        self.args = SimpleNamespace(results=self.root / "trials", gateway=Path(__file__), revision="a"*64,
                                    sha256="b"*64, case="cold-a", lima_home=self.root,
                                    archive=self.root / "archive", retry=False, include_sha256=False, settings=None)
        self.archive_for(self.args.revision)
        self.enterContext(patch.dict(CHECK["run"].__globals__, checkout_revision=Mock(return_value=self.args.revision)))
        self.receipt = {"synthetic_only": True,
                        "distribution": {"source_revision": self.args.revision, "archive_sha256": self.args.sha256},
                        "delivery": {"git_object_format": "sha1", "independent_restore": True,
                                     "cold_restore_check": True, "installed_ownership": True,
                                     "enrolled_source_unchanged": True, "unenrolled_peer_unchanged": True,
                                     "redacted_owner_export": {"state": "SUCCEEDED", "kind": "delivery",
                                     "delivery": {"candidate_revision": hashlib.sha1(b"fixture").hexdigest(),
                                                  "recorded_verification_sha256": "d"*64,
                                                  "recorded_bundle_sha256": "e"*64}}}}

    def archive_for(self, revision):
        with tarfile.open(self.args.archive, "w:gz") as archive:
            member = tarfile.TarInfo("REVISION")
            payload = (revision + "\n").encode()
            member.size = len(payload)
            archive.addfile(member, io.BytesIO(payload))
        self.args.sha256 = hashlib.sha256(self.args.archive.read_bytes()).hexdigest()

    def test_settings_preference(self):
        paths = [self.root / "factory", self.root / "settings"]
        with patch("subprocess.run") as read:
            read.return_value.returncode = 0
            for config, expected in (({}, False), ({"include_git_sha256_trials": False}, False),
                                     ({"include_git_sha256_trials": True}, True)):
                read.return_value.stdout = json.dumps({"config": config})
                self.assertIs(CHECK["trial_preference"](paths), expected)
            read.return_value.stdout = '{"config":{"include_git_sha256_trials":"false"}}'
            with self.assertRaises(ValueError):
                CHECK["trial_preference"](paths)
            read.return_value.returncode = 1
            with self.assertRaises(ValueError):
                CHECK["trial_preference"](paths)

    def test_formats_are_opt_in_and_fixed_before_launch(self):
        for opt_in in (False, True):
            self.args.results = self.root / str(opt_in)
            self.args.include_sha256 = opt_in
            with patch.dict(CHECK["run"].__globals__, run_fixture=Mock()) as scope, contextlib.redirect_stdout(io.StringIO()):
                launch = scope["run_fixture"]
                for case in CHECK["CASES"]:
                    fmt = "sha256" if opt_in and case.endswith("-b") else "sha1"
                    self.args.case = case
                    delivery = self.receipt["delivery"]
                    delivery["git_object_format"] = fmt
                    delivery["redacted_owner_export"]["delivery"]["candidate_revision"] = hashlib.new(fmt, b"fixture").hexdigest()
                    launch.return_value = subprocess.CompletedProcess([], 0, json.dumps(self.receipt), b"")
                    self.assertEqual(CHECK["run"](self.args), 0)
                    command = launch.call_args.args[0]
                    self.assertEqual(command[command.index("--object-format") + 1], fmt)
                self.args.include_sha256 = not opt_in
                with self.assertRaisesRegex(ValueError, "trial inputs changed"):
                    CHECK["run"](self.args)
                self.assertEqual(launch.call_count, 4)

    def test_wrong_revision_or_archive_does_not_consume_an_attempt(self):
        revision = self.args.revision
        self.args.revision = revision[:7]
        with self.assertRaisesRegex(ValueError, "checkout revision"):
            CHECK["run"](self.args)
        self.args.revision = revision
        self.archive_for("b" * len(revision))
        with self.assertRaisesRegex(ValueError, "archive revision differs"):
            CHECK["run"](self.args)
        self.args.archive.write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "archive digest"):
            CHECK["run"](self.args)
        self.assertEqual(list(self.args.results.iterdir()), [])

    def test_setup_failure_resets_prior_builder_progress(self):
        stderr = io.StringIO("SYNTHETIC_PROGRESS upstream\n")
        stderr.seek(0, 2)
        flow = Mock()
        flow.task_for_attempt.side_effect = ValueError("missing prior artifact")
        with contextlib.redirect_stderr(stderr), self.assertRaisesRegex(ValueError, "missing prior artifact"):
            GATEWAY["builder_input"](flow, {"call": {"attempt": 2}}, diagnostic=True)
        self.assertEqual(CHECK["stages"](stderr.getvalue().encode()), ["upstream", "launch_unconfirmed"])

    def test_timeout_checks_group_even_after_driver_exits(self):
        with patch("subprocess.Popen") as spawn, patch("os.killpg") as stop:
            driver = spawn.return_value.__enter__.return_value
            driver.communicate.side_effect = [subprocess.TimeoutExpired("fixture", 1), (b"", b"")]
            with self.assertRaises(subprocess.TimeoutExpired):
                CHECK["run_fixture"](["fixture"])
            stop.assert_called_once_with(driver.pid, CHECK["signal"].SIGKILL)

    def test_skip_cold_or_interrupted_predecessor_never_launches(self):
        call = Mock()
        with patch.dict(CHECK["run"].__globals__, run_fixture=call):
            self.args.case = "warm-a"
            with self.assertRaisesRegex(ValueError, "plan order"):
                CHECK["run"](self.args)
            (self.args.results / "cold-a-1.start.json").write_text("{}")
            with self.assertRaisesRegex(ValueError, "plan order"):
                CHECK["run"](self.args)
            call.assert_not_called()

    def test_timeout_retry_and_safe_projection(self):
        message = b"other private output\nSYNTHETIC_PROGRESS files_verified\n"
        timeout = subprocess.TimeoutExpired("synthetic", 900, stderr=message)
        success = subprocess.CompletedProcess([], 0, json.dumps(self.receipt), message)
        call = Mock(side_effect=[timeout, success])
        with patch.dict(CHECK["run"].__globals__, run_fixture=call), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(CHECK["run"](self.args), 1)
            with self.assertRaises(FileExistsError):
                CHECK["run"](self.args)
            self.args.retry = True
            self.assertEqual(CHECK["run"](self.args), 0)
            self.assertEqual(call.call_count, 2)
            self.assertIn("--public-task-delivery", call.call_args.args[0])
        first = (self.args.results / "cold-a-1.json").read_text()
        self.assertNotIn("private", first)
        self.assertEqual(json.loads(first)["stages"], ["files_verified"])
        self.assertEqual(json.loads(first)["outcome"], "timeout")
        self.assertEqual(json.loads((self.args.results / "cold-a-2.json").read_bytes())["outcome"], "passed")

    def test_stalled_fixture_flushes_progress_and_runs_cleanup(self):
        marker = self.root / "closed"
        code = """
import pathlib, sys, time
try:
    print("SYNTHETIC_PROGRESS upstream", file=sys.stderr, flush=True)
    print("SYNTHETIC_PROGRESS launch_unconfirmed", file=sys.stderr, flush=True)
    time.sleep(30)
finally:
    pathlib.Path(sys.argv[1]).touch()
"""
        with self.assertRaises(subprocess.TimeoutExpired) as caught:
            CHECK["run_fixture"]([sys.executable, "-I", "-c", code, str(marker)], timeout=2, grace=5)
        self.assertTrue(marker.exists())
        self.assertEqual(CHECK["stages"](caught.exception.stderr), ["upstream", "launch_unconfirmed"])

    def test_require_exact_restored_delivery(self):
        for key in ("cold_restore_check", "independent_restore", "installed_ownership"):
            with patch.dict(self.receipt["delivery"], {key: False}), self.assertRaises(ValueError):
                CHECK["projection"](self.receipt, self.args.sha256, self.args.revision, "sha1")
        with self.assertRaises(ValueError):
            CHECK["projection"](self.receipt, self.args.sha256, "f"*64, "sha1")

    def test_progress_marks_last_observed_boundary(self):
        self.assertEqual(PROGRESS({}, {}), "launch_unconfirmed")
        receipt = {"observation": {"native": {"files_verified": True}}}
        self.assertEqual(PROGRESS(receipt, {}), "files_verified")
        receipt["observation"]["native"]["effective_profile"] = {"verified": True}
        self.assertEqual(PROGRESS(receipt, {}), "profile_verified")
        self.assertEqual(PROGRESS(receipt, {"review_request": True}), "review")
        self.assertEqual(PROGRESS(receipt, {"received": 1}), "upstream")
