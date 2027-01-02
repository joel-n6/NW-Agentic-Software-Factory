"""Offline tests. No inference or execution of generated Python on the host."""
import io
import json
import tempfile
from pathlib import Path
import runpy
from subprocess import CompletedProcess
import tarfile
import unittest
from unittest.mock import Mock, patch

ROOT = Path(__file__).resolve().parents[1]
J = runpy.run_path(str(ROOT / "scripts/journey_proposal.py"))
WORKER = J["WORKER"]
FIXTURE = runpy.run_path(str(ROOT / "tests/journey_fixture.py"))
BEFORE = FIXTURE["BEFORE"]
CONTROL = "verify(cases, events)"
PASS = CompletedProcess([], 0, b"", b".\nRan 1 test in 0.001s\n\nOK\n")
MISS = CompletedProcess([], 1, b"", b"AssertionError: ValueError not raised\n"
                        b"Ran 1 test in 0.001s\n\nFAILED (failures=1)\n")


class JourneyProposalTest(unittest.TestCase):
    def setUp(self):
        self.root = FIXTURE["prepare"](self, J)

    def test_real_worker_rejects_a_changed_preimage(self):
        (self.root / J["TARGET"]).write_bytes(BEFORE + b"\n")
        with self.assertRaisesRegex(ValueError, "journey fixture changed"):
            J["sources"](self.root)

    def test_render_only_adds_one_method(self):
        result = J["render"](BEFORE, CONTROL)
        self.assertEqual(result, BEFORE + J["PREFIX"] + b"        verify(cases, events)\n")
        for extra in ("import os", "self.skipTest('skip')", "verify.__globals__",
                      "events.clear()", "cases[0] = 1", "while True: pass",
                      "verify(cases, events) if True else 1", "(", "x" * 1024):
            with self.subTest(extra=extra), self.assertRaises(ValueError):
                J["render"](BEFORE, CONTROL + "\n" + extra)
        with self.assertRaisesRegex(ValueError, "missing control"):
            J["render"](BEFORE, "verify([], events)")

    def test_generation_requires_pins_and_guard(self):
        issue = b"offline brief"
        complete = Mock(return_value=CONTROL)
        propose = J["_generate"]
        with patch.dict(propose.__globals__, CRITERIA=J["digest"](issue)), patch.dict(WORKER, completion=complete):
            for task, source, remaining in ((issue, BEFORE, 0), (issue, BEFORE+b"x", 30), (b"other", BEFORE, 30)):
                with self.assertRaises(ValueError):
                    propose(task, source, guard=lambda: remaining)
            complete.assert_not_called()
            with self.assertRaisesRegex(ValueError, "expired"):
                propose(issue, BEFORE, guard=Mock(side_effect=[30, 0]))
            self.assertEqual(propose(issue, BEFORE, guard=lambda: 30), J["render"](BEFORE, CONTROL))
            self.assertEqual(complete.call_count, 2)

    def test_replay_reconstructs_bytes_before_launch(self):
        candidate = J["render"](BEFORE, CONTROL)
        with patch.dict(WORKER, bounded=Mock()) as worker:
            for altered in (candidate[1:], candidate + b"# comment\n", candidate + b"        import os\n"):
                with self.assertRaises(ValueError):
                    J["replay"](self.root, altered, guard=lambda: 30)
            worker["bounded"].assert_not_called()

    def test_replay_requires_precise_results(self):
        candidate = J["render"](BEFORE, CONTROL)
        for pair in ([MISS], [PASS, PASS], [PASS, CompletedProcess([], 125, b"", b"")],
                     [PASS, CompletedProcess([], 1, b"", b"Ran 1 test in 0s\nFAILED (errors=1)\n")],
                     [PASS, CompletedProcess([], 0, b"", b"Ran 1 test in 0s\nOK (skipped=1)\n")]):
            with patch.dict(WORKER, bounded=Mock(side_effect=pair)), self.assertRaises(ValueError):
                J["replay"](self.root, candidate, guard=lambda: 30)

    def test_only_checker_changes_between_replays(self):
        candidate = J["render"](BEFORE, CONTROL)
        launch = Mock(side_effect=[PASS, MISS])
        with patch.dict(WORKER, bounded=launch):
            report = J["replay"](self.root, candidate, guard=lambda: 30)
        self.assertEqual(report["sha256"], J["digest"](candidate))
        for index, call in enumerate(launch.call_args_list):
            command = call.args[0]
            for flag in ("--network=none", "--pull=never", "--read-only", WORKER["IMAGE"]):
                self.assertIn(flag, command)
            with tarfile.open(fileobj=io.BytesIO(call.kwargs["payload"])) as tar:
                self.assertCountEqual(tar.getnames(), J["PINS"])
                self.assertEqual(tar.extractfile(J["TARGET"]).read(), candidate)
                checker = tar.extractfile(J["CHECKER"]).read()
                self.assertEqual(checker.count(J["GUARD"]), 1 - index)

    def test_interruption_consumes_attempt(self):
        issue = b"offline brief"
        attempt = J["attempt"]
        complete = Mock(side_effect=TimeoutError)
        with tempfile.TemporaryDirectory() as tmp, patch.dict(attempt.__globals__, CRITERIA=J["digest"](issue)), \
                patch.dict(J["QUEUE"], ready=Mock(return_value=True)), patch.dict(WORKER, completion=complete):
            job = Path(tmp).resolve()
            args = dict(enrollment="a"*64, guard=lambda: 30)
            with self.assertRaises(TimeoutError):
                attempt(job, self.root, issue, **args)
            claim = json.loads((job / "claimed.json").read_bytes())
            self.assertEqual(claim["enrollment"], args["enrollment"])
            self.assertEqual(json.loads((job / "result.json").read_bytes())["state"], "held")
            with self.assertRaisesRegex(ValueError, "consumed"):
                attempt(job, self.root, issue, **args)
            complete.assert_called_once()

    def test_worker_holds_before_inference_and_retains_failed_proposal(self):
        issue = b"offline brief"
        attempt = J["attempt"]
        complete = Mock(return_value=CONTROL)
        ready = Mock(return_value=False)
        with tempfile.TemporaryDirectory() as tmp, patch.dict(attempt.__globals__, CRITERIA=J["digest"](issue)), \
                patch.dict(J["QUEUE"], ready=ready), patch.dict(WORKER, completion=complete, bounded=Mock(return_value=PASS)):
            job = Path(tmp).resolve()
            args = dict(enrollment="b"*64, guard=lambda: 30)
            with self.assertRaisesRegex(ValueError, "unavailable"):
                attempt(job, self.root, issue, **args)
            self.assertFalse(list(job.iterdir()))
            complete.assert_not_called()
            ready.return_value = True
            with self.assertRaisesRegex(ValueError, "missed"):
                attempt(job, self.root, issue, **args)
            self.assertTrue((job / "candidate.json").is_file())
            self.assertEqual(json.loads((job / "result.json").read_bytes())["state"], "held")
            complete.assert_called_once()

    def test_offline_attempt_links_claim_candidate_and_replay(self):
        issue = b"offline brief"
        attempt = J["attempt"]
        # Use an unrelated empty-map probe so this fixture does not supply the live test.
        body = CONTROL + "\nself.assertRaises(ValueError, verify, [], events)"
        with tempfile.TemporaryDirectory() as tmp, patch.dict(attempt.__globals__, CRITERIA=J["digest"](issue)), \
                patch.dict(J["QUEUE"], ready=Mock(return_value=True)), \
                patch.dict(WORKER, completion=Mock(return_value=body), bounded=Mock(side_effect=[PASS, MISS])):
            job = Path(tmp).resolve()
            candidate = attempt(job, self.root, issue, enrollment="c"*64, guard=lambda: 30)
            report = json.loads((job / "result.json").read_bytes())
            self.assertEqual(report["state"], "verified_local_proposal")
            self.assertEqual(report["claim"], J["digest"]((job / "claimed.json").read_bytes()))
            self.assertEqual(report["candidate"], J["digest"]((job / "candidate.json").read_bytes()))
            self.assertEqual(report["replay"]["sha256"], J["digest"](candidate))
