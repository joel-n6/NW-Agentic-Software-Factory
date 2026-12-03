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
                {"Action": "pass", "Test": "TestParent/sub", **pkg},
                {"Action": "pass", "Test": "TestParent", **pkg},
                {"Action": "output", "Test": "TestNeedsGuest",
                 "Output": "    guest_test.go:52: <img src=unexpected>\n", **pkg},
                {"Action": "skip", "Test": "TestNeedsGuest", **pkg},
                {"Action": "fail", "Test": "TestFailed<script>", **pkg},
                {"Action": "fail", **pkg},
            ]
            (directory / "temporal.jsonl").write_text(
                "".join(json.dumps(event) + "\n" for event in events))
            (directory / "temporal.exit").write_text("1\n")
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
        self.assertIn("Installed release generation did not run.", output)
        self.assertIn("Package failed", output)
        self.assertIn("TestNeedsGuest", output)
        self.assertIn("guest_test.go:52", output)
        self.assertNotIn("<img", output)
        self.assertNotIn("<script>", output)
        self.assertIn("2 passed, 1 failed, 1 skipped", output)
        self.assertIn("a" * 40, output)
        self.assertIn("1" * 64, output)
        self.assertIn("https://github.com/example/factory/actions/runs/123/attempts/2", output)
        self.assertIn("https://github.com/example/factory/actions/runs/123/job/456", output)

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
            env = {
                **os.environ, "PATH": str(directory) + os.pathsep + os.environ["PATH"],
                "FACTORY_INTEGRATION_EVIDENCE": str(directory), "TEST_INVOCATIONS": str(calls),
            }
            result = subprocess.run(["make", "check-integration"], cwd=ROOT, env=env,
                                    capture_output=True, text=True, check=False)
            invocations = [json.loads(line) for line in calls.read_text().splitlines()]
            self.assertEqual([[
                "test", "-json", "-tags", "integration", "-count=1", "-timeout", "180s",
                "-skip", "^TestInstalledReleaseGeneration$", "-v", "./test/integration/...",
            ]], invocations)
            self.assertNotEqual(0, result.returncode)
            self.assertEqual("7", (directory / "temporal.exit").read_text().strip())
            self.assertFalse((directory / "release-generation.jsonl").exists())
            self.assertIn("| : :warning: :injected ## [error]", result.stdout)
            self.assertNotIn("\x1b", result.stdout)

    def test_green_package_without_selected_test_is_incomplete(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            (directory / "release-generation.jsonl").write_text(
                json.dumps({"Action": "pass", "Package": "example.com/integration"}) + "\n")
            (directory / "release-generation.exit").write_text("0\n")
            output = subprocess.check_output(
                [sys.executable, "-I", SCRIPT, "summary", directory], text=True)
        self.assertIn("Installed release generation reported zero named test outcomes.", output)


if __name__ == "__main__":
    unittest.main()
