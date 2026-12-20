"""Offline checks for the local proposal boundary. Never run generated code here."""
import hashlib
import json
import subprocess
import sys
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import Mock, patch


ROOT = Path(__file__).resolve().parents[1]
WORKER = runpy.run_path(str(ROOT / "scripts/build-trial-test.py"))
BEFORE = b"import unittest\n"


def checkout(tmp):
    root = Path(tmp).resolve() / "source"
    target = root / WORKER["TARGET"]
    target.parent.mkdir(parents=True)
    target.write_bytes(BEFORE)
    return root


class TrialTestBuilderTest(unittest.TestCase):
    def test_rejects_unsupported_code(self):
        for body in ("import os", "open('file')", "self.fail()", "while True: pass", "save = 3",
                     "launch.call_count = 42", "x = __builtins__", "x = self.__class__", "x" * 1801):
            with self.subTest(body=body[:32]), self.assertRaises(ValueError):
                WORKER["render"](BEFORE, body)

    def test_exact_append(self):
        result = WORKER["render"](BEFORE, 'save(False)\nattempt("cold-a")')
        self.assertTrue(result.startswith(BEFORE))
        self.assertLessEqual(len(result), 8192)
        compile(result, "proposal", "exec")
        with self.assertRaisesRegex(ValueError, "unexpected target"):
            WORKER["render"](result, "save(False)")

    def test_keychain_subscription_only(self):
        execute = WORKER["completion"]
        run = Mock()
        with tempfile.TemporaryDirectory() as tmp, patch.dict(execute.__globals__, bounded=run):
            root = Path(tmp).resolve()
            binary = root / "cli"
            binary.write_bytes(b"test")
            with patch.dict(execute.__globals__, CODEX=binary, PROFILE=root,
                            DIGEST=hashlib.sha256(b"test").hexdigest()):
                binary.write_bytes(b"changed")
                with self.assertRaisesRegex(ValueError, "pin mismatch"):
                    execute("synthetic")
                binary.write_bytes(b"test")
                (root / "auth.json").touch()
                with self.assertRaisesRegex(ValueError, "private factory"):
                    execute("synthetic")
                run.assert_not_called()
                (root / "auth.json").unlink()
                run.return_value = subprocess.CompletedProcess([], 0, b"", b"Logged in using an API key")
                with self.assertRaisesRegex(ValueError, "Keychain sign-in"):
                    execute("synthetic")
                self.assertEqual(run.call_count, 1)
                login = subprocess.CompletedProcess([], 0, b"", b"Logged in using ChatGPT")
                run.side_effect = [login, subprocess.CompletedProcess([], 0, b"proposal", b""), login]
                self.assertEqual(execute("synthetic"), "proposal")
                request = run.call_args_list[-2]
                self.assertEqual(set(request.kwargs["env"]), {"HOME", "CODEX_HOME", "PATH"})
                for flag in ('forced_login_method="chatgpt"', 'cli_auth_credentials_store="keyring"',
                             "--ignore-user-config", "--ephemeral", "read-only"):
                    self.assertIn(flag, request.args[0])
                run.side_effect = [login, subprocess.CompletedProcess([], 1, b"", b"limit")]
                with self.assertRaisesRegex(ValueError, "unavailable"):
                    execute("synthetic")

    def test_scope_and_bounded_repair(self):
        issue = b"synthetic"
        criteria = WORKER["sha"](issue)
        scope = dict(file=WORKER["TARGET"], preimage_sha256=WORKER["sha"](BEFORE), base_revision="base")
        build = WORKER["build"]
        generate = Mock(return_value=WORKER["render"](BEFORE, "save(False)"))
        verify = Mock(return_value="failed")
        with tempfile.TemporaryDirectory() as tmp, patch.dict(build.__globals__, ROOT=checkout(tmp), verify_base=Mock(), generate=generate, verify=verify):
            out = Path(tmp) / "job"
            for changed in (dict(file="elsewhere"), dict(preimage_sha256="stale")):
                with self.assertRaises(ValueError):
                    build(issue, BEFORE, scope | changed, criteria, out)
            with self.assertRaises(ValueError):
                build(b"changed", BEFORE, scope, criteria, out)
            generate.assert_not_called()
            with self.assertRaisesRegex(ValueError, "twice"):
                build(issue, BEFORE, scope, criteria, out)
            self.assertEqual(generate.call_count, 2)
            self.assertFalse((out / "proposal.txt").exists())
            with self.assertRaises(FileExistsError):
                build(issue, BEFORE, scope, criteria, out)
            verify.side_effect = ["failed", ""]
            build(issue, BEFORE, scope, criteria, out.with_name("second"))
            self.assertEqual(json.loads((Path(tmp) / "second/builder.json").read_text())["attempts"], 2)

    def test_series_allows_only_optional_disabled_warm_b(self):
        check = WORKER["_assert_series"]
        required = [("cold-a", False, "initial"), ("warm-a", True, "initial"),
                    ("warm-a", False, "initial"), ("cold-b", False, "edited")]
        complete = required + [("warm-b", False, "edited")]
        check(self, required, 3)
        check(self, complete, 4)
        for events, launches in (
            (required[:-1], 2), (required, 4), (complete, 3), (complete + complete[-1:], 5),
            (required + [("cold-b", False, "edited")], 4),
            (required + [("warm-b", True, "edited")], 4),
        ):
            with self.subTest(events=events, launches=launches), self.assertRaises(AssertionError):
                check(self, events, launches)

        for i, (case, flag, label) in enumerate(required):
            for replacement in (("warm-b", flag, label), (case, not flag, label),
                                (case, flag, "initial" if i == 3 else "edited")):
                with self.subTest(i=i, replacement=replacement), self.assertRaises(AssertionError):
                    check(self, complete[:i] + [replacement] + complete[i+1:], 4)

    def test_each_sandbox_challenge_is_required(self):
        verify = WORKER["verify"]
        candidate = WORKER["render"](BEFORE, 'save(False)\nattempt("cold-a")')
        expected = [True, True, False, False, False, False]
        for index in range(len(expected)):
            outcomes = expected.copy()
            outcomes[index] = not outcomes[index]
            sandbox = Mock(side_effect=outcomes)
            with self.subTest(index=index), patch.dict(verify.__globals__, sandbox=sandbox):
                self.assertTrue(verify(ROOT, candidate))
                self.assertEqual(sandbox.call_count, index + 1)
        with patch.dict(verify.__globals__, sandbox=Mock(side_effect=expected)):
            self.assertEqual(verify(ROOT, candidate), "")

    def test_revoked_queue_never_repairs_after_logout(self):
        build = WORKER["build"]
        generate = Mock(return_value=WORKER["render"](BEFORE, "save(False)"))
        scope = dict(file=WORKER["TARGET"], preimage_sha256=WORKER["sha"](BEFORE), base_revision="base")
        guard = Mock(side_effect=[None, ValueError("logged out")])
        with tempfile.TemporaryDirectory() as tmp, patch.dict(build.__globals__, ROOT=checkout(tmp), verify_base=Mock(), generate=generate,
                                                             verify=Mock(return_value="failed")):
            output = Path(tmp) / "attempt"
            with self.assertRaisesRegex(ValueError, "logged out"):
                build(b"synthetic", BEFORE, scope, WORKER["sha"](b"synthetic"), output, guard=guard)
            generate.assert_called_once()
            self.assertTrue(output.exists())
            self.assertFalse((output / "proposal.txt").exists())

    def test_stale_base_or_modified_source_stops_before_generation(self):
        with patch.dict(WORKER["verify_base"].__globals__, bounded=Mock(return_value=subprocess.CompletedProcess([], 0, b"head\n"))):
            with self.assertRaisesRegex(ValueError, "stale"):
                WORKER["verify_base"]({"base_revision": "other"})
            with self.assertRaisesRegex(ValueError, "inputs changed"):
                WORKER["verify_base"]({"base_revision": "head"})

    def test_direct_build_rejects_stale_checkout_before_generation(self):
        scope = dict(file=WORKER["TARGET"], preimage_sha256=WORKER["sha"](BEFORE), base_revision="stale")
        build = WORKER["build"]
        generate = Mock()
        with tempfile.TemporaryDirectory() as tmp, patch.dict(build.__globals__, generate=generate):
            out = Path(tmp) / "job"
            with patch.dict(build.__globals__, bounded=Mock(return_value=subprocess.CompletedProcess([], 0, b"current\n"))), self.assertRaisesRegex(ValueError, "stale"):
                build(b"test", BEFORE, scope, WORKER["sha"](b"test"), out)
            generate.assert_not_called()
            self.assertFalse(out.exists())

    def test_bounded_collection(self):
        collect = WORKER["bounded"]
        exact = collect([sys.executable, "-c", "print('abc', end='')"], limit=3, timeout=5)
        self.assertEqual(exact.stdout, b"abc")
        for fd in (1, 2):
            child = f"import os,time; os.write({fd}, b'x'*70000); time.sleep(30)"
            with self.assertRaisesRegex(ValueError, "output limit"):
                collect([sys.executable, "-c", child], timeout=5)
        with self.assertRaises(subprocess.TimeoutExpired):
            collect([sys.executable, "-c", "import time; time.sleep(5)"], timeout=0.2)
