from contextlib import nullcontext
from io import StringIO
from pathlib import Path
import runpy
from types import SimpleNamespace
import subprocess
import sys
import unittest
from unittest.mock import Mock, call, patch


RELAY = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/broker-worker-relay.py"))
GLOBALS = RELAY["main"].__globals__
LEASE = "a" * 64
UNIT_TOKEN = "factory-" + "b" * 64 + ".service.token"


class BrokerWorkerRelayTest(unittest.TestCase):
    def builder(self):
        return SimpleNamespace(guest=Mock(), action=Mock(), env={},
                               forward=lambda: nullcontext(["mock-ssh"]))

    def arguments(self, command, *rest):
        return ["broker-worker-relay.py", "--lima", "/tmp/lima-bin", "--lima-sha256", "0" * 64,
                "--builder-home", "/tmp/lima-state", command, *rest]

    def test_stage_requires_runtime_preflight_and_returns_only_digest(self):
        builder = self.builder()
        digest = "c" * 64
        builder.action.return_value = (digest + "\n").encode()
        output = StringIO()
        events = Mock(preflight=Mock(), stage=builder.action)
        with patch.dict(GLOBALS, {"Builder": Mock(return_value=builder), "LINUX": {
                "verify_builder_runtime": events.preflight}}), \
                patch.object(sys, "argv", self.arguments("stage", UNIT_TOKEN)), \
                patch.object(sys, "stdout", output):
            RELAY["main"]()
        self.assertEqual(output.getvalue(), digest + "\n")
        self.assertEqual(events.mock_calls, [call.preflight(builder.guest), call.stage("stage", UNIT_TOKEN)])

    def test_unsafe_token_name_stops_before_any_guest_access(self):
        connect = Mock()
        with patch.dict(GLOBALS, {"Builder": connect}), \
                patch.object(sys, "argv", self.arguments("retire", "../foreign.service.token")), \
                self.assertRaisesRegex(ValueError, "exact factory"):
            RELAY["main"]()
        connect.assert_not_called()

    def test_relay_checks_its_lease_and_releases_only_its_sealed_socket(self):
        builder = self.builder()
        builder.action.side_effect = [b"", b"31:42\n", b""]
        process = Mock()
        process.poll.return_value = None
        with patch.dict(GLOBALS, {"verify_host_socket": Mock()}), patch("subprocess.Popen", return_value=process):
            with RELAY["relay"](builder, LEASE) as active:
                self.assertIs(active, process)
        process.terminate.assert_called_once_with()
        self.assertEqual(builder.action.call_args_list, [call("claim", LEASE), call("ready", LEASE),
                                                          call("release", LEASE + "/31:42")])

    def test_overlapping_relay_does_not_remove_incumbent_socket(self):
        builder = self.builder()
        builder.action.side_effect = subprocess.CalledProcessError(1, ["existing-lease"])
        with patch.dict(GLOBALS, {"verify_host_socket": Mock()}), patch("subprocess.Popen") as launch, \
                self.assertRaises(subprocess.CalledProcessError):
            with RELAY["relay"](builder, LEASE):
                self.fail("overlapping relay was started")
        launch.assert_not_called()
        builder.action.assert_called_once_with("claim", LEASE)
