"""Exercise reboot evidence comparisons without rebooting the host."""
import hashlib
import json
import subprocess
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import patch

CHECK = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts" / "check-broker-boot.py"))


class BrokerBootEvidence(unittest.TestCase):
    def test_verify_entire_artifact_on_command_line_tools_python(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory).resolve() / "artifact"
            data = b"x" * (256 * 1024) + b"end"
            expected = hashlib.sha256(data).hexdigest()
            path.write_bytes(data)
            with patch.object(hashlib, "file_digest", None, create=True):
                self.assertEqual(CHECK["verify_file"](path, expected), expected)
                path.write_bytes(data[:-1] + b"!")
                with self.assertRaisesRegex(ValueError, "differs"):
                    CHECK["verify_file"](path, expected)

    def test_comparison_requires_a_new_boot_and_exact_same_artifacts(self):
        baseline = {
            "schema_version": 1, "broker_gui_domain_absent": True, "local_status": "keychain-readable",
            "stage": "before", "boot_session": "00000000-0000-0000-0000-000000000001",
            "broker_uid": 502, "controller_uid": 501, "settings_revision": "settings", "connection": "openai",
            "artifacts": {"broker": "digest"}, "launch": {"pid": 202, "runs": 2},
        }
        current = {**baseline, "boot_session": "00000000-0000-0000-0000-000000000002",
                   "launch": {"pid": 303, "runs": 1}}
        CHECK["compare"](baseline, current)
        for update in (
            {"boot_session": baseline["boot_session"]},
            {"settings_revision": "different-settings"},
            {"artifacts": {"broker": "different-broker"}},
            {"controller_uid": 2000},
            {"launch": {"pid": 303, "runs": 2}},
        ):
            with self.subTest(update=update), self.assertRaises(ValueError):
                CHECK["compare"](baseline, {**current, **update})

        proof = {"count": 2, "projects": 2, "sha256": "a" * 64}
        paired = {**baseline, "review_handoffs": proof}
        reboot = {**current, "review_handoffs": proof}
        CHECK["compare"](paired, reboot)
        for old, new in ((baseline, reboot), (paired, current),
                         (paired, {**reboot, "review_handoffs": {**proof, "sha256": "b" * 64}}),
                         (paired, {**reboot, "review_handoffs": {**proof, "count": 1}})):
            with self.assertRaises(ValueError):
                CHECK["compare"](old, new)

    def test_handoffs_require_distinct_approved_runs_and_hide_private_details(self):
        inspect = CHECK["reviewed_handoffs"]
        paths = [Path("/private/fixture") / str(i) for i in range(5)]

        def record(name):
            run = {"workflow_id": "delivery", "run_id": name}
            decision = {"action": "approve", "run": run, "findings_sha256": "e" * 64}
            return {"scope": {"project_id": name}, "run": run, "state": "SUCCEEDED", "delivery": {
                "state": "SUCCEEDED", "call": {"stage": "handoff", "decision": decision}}}

        def inspect_pair(*rows):
            replies = iter(json.dumps(row) for row in rows)
            with patch.dict(inspect.__globals__, {"read_command": lambda *args: next(replies)}):
                return inspect(Path("/factory"), [paths] * len(rows))

        first, second = record("private-first"), record("private-second")
        result = inspect_pair(first, second)
        self.assertEqual(set(result), {"count", "projects", "sha256"})
        self.assertEqual(result["count"], 2)
        self.assertEqual(result["projects"], 2)
        self.assertEqual(inspect_pair(first, {**second, "scope": first["scope"]})["projects"], 1)
        self.assertEqual(result, inspect_pair(second, first))
        self.assertNotIn("private", json.dumps(result))
        second["delivery"]["call"]["decision"]["findings_sha256"] = "f" * 64
        self.assertNotEqual(result, inspect_pair(first, second))
        for rows in ((), (first, first), ({"state": "SUCCEEDED"},), ({**first, "state": "FAILED"},)):
            with self.assertRaises(ValueError):
                inspect_pair(*rows)
        with patch.dict(inspect.__globals__, {"read_command": lambda *args: self.fail("relative input opened")}):
            with self.assertRaises(ValueError):
                inspect(Path("/factory"), [[Path("relative")] * 5])

        def timeout(*args):
            raise subprocess.TimeoutExpired(["private-path"], 12)
        with patch.dict(inspect.__globals__, {"read_command": timeout}):
            with self.assertRaisesRegex(ValueError, "^could not verify a distinct retained review and handoff$"):
                inspect(Path("/factory"), [paths])

    def test_launch_readback_checks_the_live_process_owner(self):
        launch = "\n".join([
            "system/broker = {",
            "\tpath = " + str(CHECK["DAEMON"]),
            "\ttype = LaunchDaemon",
            "\tstate = running",
            "\tprogram = " + str(CHECK["BROKER"]),
            "\tdomain = system",
            "\tusername = nwfactorybroker",
            "\tpid = 707",
            "\truns = 1",
            "}",
        ])
        inspect = CHECK["current_launch"]
        with patch.dict(inspect.__globals__, {"read_command": lambda *args: f"502 {CHECK['BROKER']}"}):
            self.assertEqual(inspect(launch, 502), {"pid": 707, "runs": 1})
            with self.assertRaisesRegex(ValueError, "identity differs"):
                inspect(launch, 501)
            with self.assertRaisesRegex(ValueError, "running system broker"):
                inspect(launch.replace("state = running", "state = stopped"), 502)


if __name__ == "__main__":
    unittest.main()
