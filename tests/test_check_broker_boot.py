"""Exercise reboot evidence comparisons without rebooting the host."""
import hashlib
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
