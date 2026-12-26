"""Offline checks on disposable Git objects. No generated source runs here."""
import json
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

CHECK = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/check-trial-proposal.py"))
WORKER = CHECK["WORKER"]


@unittest.skipUnless(hasattr(os, "getuid") and os.getuid() != 0, "requires an unprivileged owner")
class ProposalReadbackTest(unittest.TestCase):
    def git(self, *args):
        return subprocess.check_output(["git", "-C", self.repo, "-c", "user.name=Fixture",
            "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
            "-c", "core.hooksPath=/dev/null", *args], stderr=subprocess.PIPE).decode().strip()

    def setUp(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.job, self.repo = root / "job", root / "base"
        self.repo.mkdir()
        self.job.mkdir(mode=0o700)
        self.git("init", "-q")
        self.target = self.repo / WORKER["TARGET"]
        self.target.parent.mkdir()
        self.before = b"# fixture\n"
        self.target.write_bytes(self.before)
        self.git("add", "--", WORKER["TARGET"])
        self.git("commit", "-qm", "base")
        self.base = self.git("rev-parse", "HEAD")
        self.issue = b"synthetic private input"
        self.scope = dict(file=WORKER["TARGET"], preimage_sha256=WORKER["sha"](self.before), base_revision=self.base)
        (self.job / "issue.txt").write_bytes(self.issue)
        (self.job / "scope.json").write_text(json.dumps(self.scope))
        self.pin = CHECK["QUEUE"]["fingerprint"](self.job, os.getuid())[0]
        self.folder = self.job / "attempt"
        self.proposal = WORKER["render"](self.before, "save(False)")
        self.enterContext(patch.dict(CHECK["verify"].__globals__, ROOT=self.repo))
        self.replay = Mock(return_value="")
        self.enterContext(patch.dict(WORKER, verify_base=Mock(), verify=self.replay))

    def build(self, first=None):
        build = WORKER["build"]
        replies = [self.proposal] if first is None else [first, self.proposal]
        outcomes = ["failed", ""] if isinstance(first, bytes) else [""]
        with patch.dict(build.__globals__, ROOT=self.repo, verify_base=Mock(),
                        generate=Mock(side_effect=replies), verify=Mock(side_effect=outcomes)):
            build(self.issue, self.before, self.scope, WORKER["sha"](self.issue), self.folder)
        self.commit_proposal()

    def commit_proposal(self):
        self.target.write_bytes(self.proposal)
        self.git("add", "--", WORKER["TARGET"])
        self.git("commit", "-qm", "synthetic")
        self.head = self.git("rev-parse", "HEAD")
        self.git("checkout", "-q", "--detach", self.base)

    def inspect(self):
        return CHECK["verify"](self.job, os.getuid(), self.pin, self.head)

    def test_exact_commit_and_redacted_receipt(self):
        self.build()
        receipt = self.inspect()
        self.assertEqual(receipt["candidate"], self.head)
        self.assertEqual(receipt["reported_attempts"], 1)
        self.assertEqual(receipt["credit_usage"], "unknown")
        self.assertNotIn("private input", json.dumps(receipt))
        self.assertNotIn(str(self.job), json.dumps(receipt))
        self.assertEqual(self.git("rev-parse", "HEAD"), self.base)
        self.assertEqual(self.target.read_bytes(), self.before)
        self.replay.return_value = "failed"
        with self.assertRaisesRegex(ValueError, "outcome"):
            self.inspect()

    def test_replay_both_proposals(self):
        first = WORKER["render"](self.before, "save(True)")
        self.build(first)
        self.replay.side_effect = ["failed", ""]
        self.assertEqual(self.inspect()["replayed_proposals"], 2)
        self.assertEqual([c.args[1] for c in self.replay.call_args_list], [first, self.proposal])

    def test_retained_syntax_failure_and_changed_history(self):
        self.build(SyntaxError())
        self.assertEqual(self.inspect()["replayed_proposals"], 1)
        self.replay.reset_mock()
        for name, data in (("attempt-3.json", b"{}"), ("attempt-1.json", b"{}"),
                           ("attempt-2.txt", self.before), ("proposal.txt", self.before),
                           ("builder.json", b'{"attempts":false,"elapsed_seconds":1}'),
                           ("request.json", b"{}")):
            path = self.folder / name
            old = path.read_bytes() if path.exists() else None
            path.write_bytes(data)
            with self.subTest(name=name), self.assertRaises(ValueError):
                self.inspect()
            if old is None:
                path.unlink()
            else:
                path.write_bytes(old)
        self.replay.assert_not_called()

    def test_other_tree_mode_and_parent_are_refused(self):
        self.build()
        exact = self.head
        self.git("read-tree", exact)
        self.git("update-index", "--chmod=+x", "--", WORKER["TARGET"])
        mode = self.git("write-tree")
        self.git("read-tree", exact)
        (self.repo / "unexpected").touch()
        self.git("add", "--", "unexpected")
        extra = self.git("write-tree")
        tree = self.git("rev-parse", exact + "^{tree}")
        for changed, parent in ((tree, exact), (mode, self.base), (extra, self.base)):
            self.head = self.git("commit-tree", changed, "-p", parent, "-m", "changed")
            with self.assertRaises(ValueError):
                self.inspect()
        self.head = exact[:8]
        with self.assertRaises(ValueError):
            self.inspect()
        self.replay.assert_not_called()

    def test_cancel_before_next_sandbox_launch(self):
        self.build()
        launches = []
        verify = WORKER["build"].__globals__["verify"]

        def sandbox(root, proposal, mutation, *, guard=None):
            if guard:
                guard()
            launches.append(mutation)
            (self.job / "cancel").touch()
            return mutation is None

        with patch.dict(WORKER, verify=verify), patch.dict(verify.__globals__, sandbox=sandbox):
            with self.assertRaisesRegex(ValueError, "cancelled"):
                self.inspect()
        self.assertEqual(launches, [None])

    def test_cancel_between_retained_proposals(self):
        self.build(WORKER["render"](self.before, "save(True)"))

        def cancel(*args, **kwargs):
            (self.job / "cancel").touch()
            return "failed"

        self.replay.side_effect = cancel
        with self.assertRaisesRegex(ValueError, "cancelled"):
            self.inspect()
        self.replay.assert_called_once()

    def test_cancel_or_replacement_during_readback(self):
        self.build()
        self.replay.side_effect = lambda *_, **kwargs: (self.job / "cancel").touch()
        with self.assertRaisesRegex(ValueError, "cancelled"):
            self.inspect()
        (self.job / "cancel").unlink()
        (self.job / "issue.txt").write_text("changed")
        with self.assertRaisesRegex(ValueError, "enrollment"):
            self.inspect()
        self.assertEqual(self.replay.call_count, 1)

    def single_run(self):
        runner = CHECK["ONCE"]
        criteria, preimage = WORKER["sha"](self.issue), WORKER["sha"](self.before)
        self.enterContext(patch.dict(runner, CRITERIA=criteria, PREIMAGE=preimage))
        factory = self.job.parent / "offline-factory"
        factory.write_bytes(b"synthetic")
        times = Mock(side_effect=["2024-01-01T00:00:00Z", "2024-01-01T00:01:00Z", "2024-01-01T00:02:00Z"])
        with patch.dict(runner["execute"].__globals__, CRITERIA=criteria, PREIMAGE=preimage,
                        ROOT=self.repo, timestamp=times, validate_epoch=Mock(),
                        time=Mock(time=Mock(return_value=1704067260), monotonic=Mock(return_value=1))), \
             patch.dict(runner["QUEUE"], console_user=os.getuid, ready=Mock(return_value=True)), \
             patch.dict(WORKER["build"].__globals__, ROOT=self.repo, verify_base=Mock(),
                        generate=Mock(return_value=self.proposal), verify=Mock(return_value="")):
            enrollment = runner["enroll"](self.job, factory, self.base, 24)
            result_pin = runner["execute"](self.job, factory, enrollment)
        self.commit_proposal()
        return enrollment, result_pin, json.loads((self.job / "result.json").read_bytes())

    def test_requires_separate_pins_and_final_success(self):
        enrollment, result_pin, result = self.single_run()
        verify = CHECK["verify"]
        args = self.job, os.getuid(), self.pin, self.head
        for pins in [(), (enrollment,), (None, result_pin), (result_pin, enrollment)]:
            with self.assertRaises(ValueError):
                verify(*args, *pins)
        path = self.job / "result.json"
        for change in [dict(state="held"), dict(proposal_sha256="a" * 64), dict(enrollment=self.pin),
                       dict(finished="2024-01-02T00:00:00Z"), dict(private_note="untrusted")]:
            path.unlink()
            other = CHECK["ONCE"]["record"](path, dict(result, **change))
            with self.assertRaises(ValueError):
                verify(*args, enrollment, other)
        path.unlink()
        with self.assertRaises(OSError):
            verify(*args, enrollment, result_pin)
        for name in ["claimed.json", "single-run.json"]:
            (self.job / name).unlink()
        with self.assertRaises(ValueError):
            self.inspect()
        self.replay.assert_not_called()

    def test_historical_result_and_replacement_during_replay(self):
        enrollment, result_pin, _ = self.single_run()
        args = self.job, os.getuid(), self.pin, self.head, enrollment, result_pin
        receipt = CHECK["verify"](*args)
        self.assertEqual(receipt["result_sha256"], result_pin)
        self.assertEqual(receipt["enrollment_sha256"], enrollment)
        self.assertEqual(receipt["state"], "candidate_reproduced")
        self.assertNotIn(str(self.repo), json.dumps(receipt))
        self.replay.side_effect = lambda *_, **kwargs: self.replace_result()
        with self.assertRaises(ValueError):
            CHECK["verify"](*args)

    def replace_result(self):
        (self.job / "result.json").write_bytes(b"{}")
        return ""
