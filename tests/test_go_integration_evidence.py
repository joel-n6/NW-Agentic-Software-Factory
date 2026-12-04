import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "go-integration-evidence.py"


class GoIntegrationEvidenceTest(unittest.TestCase):
    def test_reports_named_outcomes_and_missing_suite_in_priority_order(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            pkg = {"Package": "example.com/integration"}
            events = [
                {"Action": "run", "Test": "TestParent/sub", **pkg},
                {"Action": "pass", "Test": "TestParent/sub", **pkg},
                {"Action": "pass", "Test": "TestParent", **pkg},
                {"Action": "output", "Test": "TestNeedsGuest",
                 "Output": "    guest_test.go:52: <img src=unexpected>\n", **pkg},
                {"Action": "skip", "Test": "TestNeedsGuest", **pkg},
                {"Action": "output", "Test": "TestFailed<script>", "OutputType": "error",
                 "Output": "    assertion_test.go:17: expected evidence\n", **pkg},
                {"Action": "output", "Test": "TestFailed<script>",
                 "Output": "    cleanup_test.go:99: cleanup completed\n", **pkg},
                {"Action": "fail", "Test": "TestFailed<script>", **pkg},
                {"Action": "run", "Test": "TestInterrupted", **pkg},
                {"Action": "output", "Test": "TestInterrupted", "Output": "    interrupted_test.go:13: running\n", **pkg},
                {"Action": "fail", **pkg},
            ]
            (directory / "temporal.jsonl").write_text(
                "".join(json.dumps(event) + "\n" for event in events))
            (directory / "temporal.exit").write_text("1 complete\n")
            (directory / "checkout").write_text("1" * 64 + "\n")
            env = {
                **os.environ, "PR_CANDIDATE": "a" * 40, "GITHUB_SERVER_URL": "https://github.com",
                "GITHUB_REPOSITORY": "example/factory", "GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "2",
                "CI_CHECK_RUN_ID": "456",
            }
            output = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True, env=env)
        self.assertLess(output.index("Failures and missing results"), output.index("Skipped tests"))
        self.assertLess(output.index("Skipped tests"), output.index("Observed tests and subtests"))
        self.assertIn("Installed release generation execution could not be confirmed", output)
        self.assertIn("Cold draft repair restore execution could not be confirmed", output)
        self.assertIn("Package failed", output)
        self.assertIn("No result for `TestInterrupted` (`integration`)", output)
        self.assertNotIn("No result for `TestParent/sub`", output)
        self.assertIn("TestNeedsGuest", output)
        self.assertIn("assertion_test.go:17", output)
        self.assertNotIn("cleanup_test.go:99", output)
        self.assertNotIn("interrupted_test.go:13", output)
        self.assertNotIn("guest_test.go:52", output)
        self.assertNotIn("img src=unexpected", output)
        self.assertIn("`TestFailed<script>`", output)
        self.assertIn("2 passed, 1 failed, 1 skipped", output)
        self.assertIn("a" * 40, output)
        self.assertIn("1" * 64, output)
        self.assertIn("https://github.com/example/factory/actions/runs/123/attempts/2", output)
        self.assertIn("https://github.com/example/factory/actions/runs/123/job/456", output)

    def test_display_keeps_distinct_unicode_names_and_makes_controls_visible(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            package = "example.com/integration"
            events = [
                {"Action": "fail", "Test": "TestReview/café", "Package": package},
                {"Action": "skip", "Test": "TestReview/cafè", "Package": package},
                {"Action": "skip", "Test": "TestReview/actual\u202Econtrol", "Package": package},
                {"Action": "skip", "Test": r"TestReview/literal\u{202E}control", "Package": package},
                {"Action": "skip", "Test": "TestReview/variation\u180bmark", "Package": package},
                {"Action": "fail", "Test": "TestReview/" + "a" * 128 + "one", "Package": package},
                {"Action": "skip", "Test": "TestReview/" + "a" * 128 + "two", "Package": package},
            ]
            (directory / "temporal.jsonl").write_text(
                "".join(json.dumps(event) + "\n" for event in events))
            (directory / "temporal.exit").write_text("1 complete\n")
            summary = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
            failed, skipped = summary.split("**Skipped tests**", 1)
            self.assertIn("TestReview/café", failed)
            self.assertIn("TestReview/cafè", skipped)
            self.assertIn(r"TestReview/actual\u{202E}control", skipped)
            self.assertIn(r"TestReview/literal\\u{202E}control", skipped)
            self.assertNotIn("\u202E", summary)
            self.assertIn(r"TestReview/variation\u{180B}mark", skipped)
            self.assertNotIn("\u180b", summary)
            labels = [line for line in summary.splitlines() if "TestReview/aaa" in line]
            self.assertEqual(2, len(set(labels)))

    def test_make_keeps_test_selection_and_stops_after_a_failed_command(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            fake = directory / "go"
            fake.write_text(
                "#!" + sys.executable + "\n"
                "import json, os, sys\n"
                "print(json.dumps({'Action': 'output', 'Output': "
                "'\\u001b[32m::warning::injected ##[error]\\n'}))\n"
                "with open(os.environ['TEST_INVOCATIONS'], 'a') as calls:\n"
                "    calls.write(json.dumps(sys.argv[1:]) + '\\n')\n"
                "sys.exit(7)\n",
                encoding="utf-8",
            )
            fake.chmod(0o700)
            calls = directory / "calls"
            evidence = directory / "fresh-evidence"
            evidence.mkdir()
            env = {
                **os.environ, "PATH": str(directory) + os.pathsep + os.environ["PATH"],
                "FACTORY_INTEGRATION_EVIDENCE": str(evidence), "TEST_INVOCATIONS": str(calls),
            }
            result = subprocess.run(["make", "check-integration"], cwd=ROOT, env=env,
                                    capture_output=True, text=True, check=False)
            invocations = [json.loads(line) for line in calls.read_text().splitlines()]
            self.assertEqual([[
                "test", "-json", "-tags", "integration", "-count=1", "-timeout", "180s",
                "-skip", "^(TestColdDraftRepairRestore|TestInstalledReleaseGeneration)$", "./test/integration/...",
            ]], invocations)
            self.assertNotEqual(0, result.returncode)
            self.assertEqual("7 complete", (evidence / "temporal.exit").read_text().strip())
            self.assertFalse((evidence / "release-generation.jsonl").exists())
            self.assertFalse((evidence / "draft-repair-restore.jsonl").exists())
            self.assertIn("| : :warning: :injected ## [error]", result.stdout)
            self.assertNotIn("\x1b", result.stdout)

            earlier_calls = calls.read_text()
            reuse = subprocess.run(["make", "check-integration"], cwd=ROOT, env=env,
                                   capture_output=True, text=True, check=False)
            self.assertNotEqual(0, reuse.returncode)
            self.assertIn("requires a fresh directory", reuse.stderr)
            self.assertEqual(earlier_calls, calls.read_text())
            self.assertEqual("7 complete", (evidence / "temporal.exit").read_text().strip())

    def test_output_cap_keeps_draining_and_preserves_process_status(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            fake = directory / "go"
            fake.write_text(
                "#!" + sys.executable + "\n"
                "import json, sys\n"
                "for content in ('a'*640, 'b'*640, 'tail still in the full log'):\n"
                "    print(json.dumps({'Action': 'output', 'Package': 'example.com/fixture', "
                "'Output': content}))\n"
                "sys.exit(7)\n",
                encoding="utf-8",
            )
            fake.chmod(0o700)
            env = {**os.environ, "PATH": str(directory) + os.pathsep + os.environ["PATH"]}
            runner = (
                "import runpy, sys; from pathlib import Path; "
                "record = runpy.run_path(sys.argv[1])['record']; "
                "record.__globals__['MAX_EVIDENCE_BYTES'] = 800; "
                "sys.exit(record(Path(sys.argv[2]), 'temporal', []))"
            )
            result = subprocess.run([sys.executable, "-I", "-c", runner, SCRIPT, directory],
                                    env=env, capture_output=True, text=True, check=False)
            self.assertEqual(7, result.returncode)
            self.assertEqual("7 incomplete\n", (directory / "temporal.exit").read_text())
            self.assertLessEqual((directory / "temporal.jsonl").stat().st_size, 800)
            self.assertIn("tail still in the full log", result.stdout)
            summary = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
            self.assertIn("exited unsuccessfully (`7`)", summary)
            self.assertIn("has incomplete retained output", summary)

    def test_existing_event_file_cannot_be_used_for_a_new_exit_status(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            (directory / "temporal.jsonl").write_text(
                json.dumps({"Action": "fail", "Test": "TestPriorRun", "Package": "example/old"}) + "\n")
            (directory / "temporal.exit").write_text("0 complete\n")
            fake = directory / "go"
            fake.write_text("#!/bin/sh\nexit 7\n")
            fake.chmod(0o700)
            env = {**os.environ, "PATH": str(directory) + os.pathsep + os.environ["PATH"]}
            result = subprocess.run([sys.executable, "-I", SCRIPT, "record", directory, "temporal"],
                                    env=env, capture_output=True, text=True, check=False)
            self.assertEqual(7, result.returncode)
            self.assertEqual("7 unavailable\n", (directory / "temporal.exit").read_text())
            for exists in (True, False):
                with self.subTest(events_exist=exists):
                    if not exists:
                        (directory / "temporal.jsonl").unlink()
                    summary = subprocess.check_output(
                        [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
                    self.assertIn("exited unsuccessfully (`7`)", summary)
                    self.assertIn("has no event stream for this recording", summary)
                    self.assertNotIn("TestPriorRun", summary)
                    self.assertNotIn("Temporal integration did not run", summary)

    def test_nested_non_event_does_not_abort_recording_or_summary(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            fake = directory / "go"
            fake.write_text(
                "#!" + sys.executable + "\n"
                "import json, sys\n"
                "print('['*4000 + ']'*4000, file=sys.stderr)\n"
                "print(json.dumps({'Action': 'fail', 'Package': 'example/current', "
                "'Test': 'TestCurrent'}))\n"
                "sys.exit(9)\n"
            )
            fake.chmod(0o700)
            env = {**os.environ, "PATH": str(directory) + os.pathsep + os.environ["PATH"]}
            result = subprocess.run([sys.executable, "-I", SCRIPT, "record", directory, "temporal"],
                                    env=env, capture_output=True, text=True, check=False)
            self.assertEqual(9, result.returncode)
            summary = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
            self.assertIn("exited unsuccessfully (`9`)", summary)
            self.assertIn("1 unrecognized event or log lines", summary)
            self.assertIn("TestCurrent", summary)

    def test_read_errors_keep_other_suites_and_any_known_exit_status(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            (directory / "temporal.exit").mkdir()
            (directory / "draft-repair-restore.exit").write_text("7 complete\n")
            (directory / "draft-repair-restore.jsonl").mkdir()
            (directory / "release-generation.exit").write_text("0 complete\n")
            (directory / "release-generation.jsonl").write_text(json.dumps({
                "Action": "pass", "Package": "example/integration", "Test": "TestInstalledReleaseGeneration",
            }) + "\n")
            summary = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
            self.assertIn("Temporal integration execution could not be confirmed", summary)
            self.assertIn("Cold draft repair restore exited unsuccessfully (`7`)", summary)
            self.assertIn("Cold draft repair restore has no readable event stream", summary)
            self.assertIn("Installed release generation — 1 passed", summary)

    def test_requires_recording_state_and_reports_missing_package_exit(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            package = "example.com/integration"
            events = [
                {"Action": "start", "Package": package},
                {"Action": "run", "Test": "TestOne", "Package": package},
                {"Action": "pass", "Test": "TestOne", "Package": package},
                {"Action": "skip", "Test": "TestMissingStart", "Package": package},
            ]
            (directory / "temporal.jsonl").write_text(
                "".join(json.dumps(event) + "\n" for event in events))
            status = directory / "temporal.exit"
            for contents in ("0\n", "0 complete", "0 complete\n"):
                with self.subTest(status=contents):
                    status.write_text(contents)
                    summary = subprocess.check_output(
                        [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
                    if contents.endswith("complete\n"):
                        self.assertIn("started 1 packages without a recorded outcome", summary)
                        self.assertIn("reported 1 test outcomes without a recorded start", summary)
                        self.assertIn("1 passed, 0 failed, 1 skipped", summary)
                    else:
                        self.assertIn("invalid exit status", summary)
                        self.assertNotIn("TestMissingStart", summary)

    def test_bound_invalid_event_files_without_losing_other_results(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            (directory / "temporal.exit").write_text("0 complete\n")
            (directory / "release-generation.exit").write_text("0 complete\n")
            release = "example.com/integration"
            (directory / "release-generation.jsonl").write_text("".join(
                json.dumps(event) + "\n" for event in (
                    {"Action": "start", "Package": release},
                    {"Action": "run", "Package": release, "Test": "TestInstalledReleaseGeneration"},
                    {"Action": "pass", "Package": release, "Test": "TestInstalledReleaseGeneration"},
                    {"Action": "pass", "Package": release},
                )
            ))
            events = directory / "temporal.jsonl"
            for case in ("symlink", "fifo", "long line", "oversized file"):
                with self.subTest(case=case):
                    if case == "fifo" and not hasattr(os, "mkfifo"):
                        continue
                    if case == "symlink":
                        events.symlink_to("release-generation.jsonl")
                    elif case == "fifo":
                        os.mkfifo(events)
                    elif case == "long line":
                        events.write_bytes(b"x" * ((1 << 20) + 1))
                    else:
                        with events.open("wb") as stream:
                            stream.truncate((16 << 20) + 1)
                    try:
                        summary = subprocess.check_output(
                            [sys.executable, "-I", SCRIPT, "summary", directory], text=True, timeout=8)
                        self.assertIn("Temporal integration has no readable event stream", summary)
                        self.assertIn("Installed release generation — 1 passed", summary)
                    finally:
                        events.unlink()

    def test_partial_observations_require_the_current_recording(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            package = "example.com/integration"
            events = [
                {"Action": "start", "Package": package},
                {"Action": "run", "Test": "TestObservedFailure", "Package": package},
                {"Action": "fail", "Test": "TestObservedFailure", "Package": package},
                {"Action": "run", "Test": "TestObservedSkip", "Package": package},
                {"Action": "skip", "Test": "TestObservedSkip", "Package": package},
            ]
            subprocess.check_call([sys.executable, "-I", SCRIPT, "begin", directory])
            (directory / "temporal.jsonl").write_text(
                "".join(json.dumps(event) + "\n" for event in events))
            command = [sys.executable, "-I", SCRIPT, "summary", directory]
            output = subprocess.check_output(command, text=True)
            self.assertIn("Temporal integration execution could not be confirmed", output)
            self.assertIn("TestObservedFailure", output)
            self.assertIn("TestObservedSkip", output)
            (directory / "recording").unlink()
            unbound = subprocess.check_output(command, text=True)
            self.assertIn("Temporal integration execution could not be confirmed", unbound)
            self.assertNotIn("TestObservedFailure", unbound)
            self.assertNotIn("TestObservedSkip", unbound)

    def test_green_package_without_selected_test_is_incomplete(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            (directory / "release-generation.jsonl").write_text(
                json.dumps({"Action": "pass", "Package": "example.com/integration"}) + "\n")
            (directory / "release-generation.exit").write_text("0 complete\n")
            output = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
        self.assertIn("Installed release generation reported zero named test outcomes.", output)

    def test_many_failed_tests_cannot_hide_a_missing_suite(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            events = [
                {"Action": "fail", "Test": f"TestFailed{number:02d}", "Package": "example.com/integration"}
                for number in range(17)
            ]
            events.append({"Action": "run", "Test": "TestMissingResult", "Package": "example.com/integration"})
            (directory / "temporal.jsonl").write_text("".join(json.dumps(event) + "\n" for event in events))
            (directory / "temporal.exit").write_text("1 complete\n")
            output = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
        self.assertLess(output.index("Installed release generation execution could not be confirmed"), output.index("TestFailed00"))
        self.assertIn("TestFailed14", output)
        self.assertNotIn("TestFailed15", output)
        self.assertIn("3 more entries in the job log", output)
        self.assertIn("started 1 tests or subtests without a recorded outcome", output)
        self.assertNotIn("TestMissingResult", output)

    def test_build_events_identify_the_dependency(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            events = [
                {"Action": "build-output", "ImportPath": "example.com/dependency", "Output": "build error"},
                {"Action": "build-fail", "ImportPath": "example.com/dependency"},
            ]
            (directory / "temporal.jsonl").write_text("".join(json.dumps(event) + "\n" for event in events))
            (directory / "temporal.exit").write_text("1 complete\n")
            output = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
        self.assertIn("could not build `example.com/dependency`.", output)
        self.assertNotIn("unrecognized event", output)


if __name__ == "__main__":
    unittest.main()
