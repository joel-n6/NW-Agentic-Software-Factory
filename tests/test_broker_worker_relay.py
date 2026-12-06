from contextlib import nullcontext
from io import StringIO
import hashlib
import json
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, call, patch


RELAY = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/broker-worker-relay.py"))
GLOBALS = RELAY["main"].__globals__
LEASE = "a" * 64
UNIT = "factory-" + "b" * 64 + ".service"
BOOT = "00000000-0000-0000-0000-000000000001"
ENROLLMENT = "d" * 64
REQUEST = "e" * 64
BINDING = ENROLLMENT + ":" + REQUEST


class BrokerWorkerRelayTest(unittest.TestCase):
    def builder(self):
        session = SimpleNamespace(action=Mock(), forward=Mock(), master=Mock())
        builder = SimpleNamespace(connection=lambda: nullcontext(session), prepared=Mock(return_value=UNIT),
                                  identity={"runner_id": "test-builder", "boot_id": BOOT})
        return builder, session

    def arguments(self, command, *rest):
        return ["broker-worker-relay.py", "--enrollment", "/tmp/enrollment.json", "--enrollment-sha256", ENROLLMENT,
                "--ssh-agent-socket", "/tmp/agent.socket", command, *rest]

    def test_stage_reports_only_exact_prepared_identity_and_digest(self):
        builder, session = self.builder()
        digest = "c" * 64
        session.action.return_value = (digest + "\n").encode()
        output = StringIO()
        with patch.dict(GLOBALS, {"Builder": Mock(return_value=builder)}), \
                patch.object(sys, "argv", self.arguments("stage", "--request", "/tmp/request.json",
                                                         "--request-sha256", REQUEST)), \
                patch.object(sys, "stdout", output):
            RELAY["main"]()
        self.assertEqual(json.loads(output.getvalue()), {"schema_version": 1, "boot_id": BOOT,
                         "builder_enrollment_sha256": ENROLLMENT, "credential_sha256": digest,
                         "prepared_request_sha256": REQUEST, "runner_id": "test-builder", "unit_name": UNIT})
        builder.prepared.assert_called_once_with(Path("/tmp/request.json"), REQUEST)
        session.action.assert_called_once_with("stage", UNIT + ".token", BINDING)

    def test_wrong_launch_boot_stops_before_guest_access(self):
        builder, session = self.builder()
        builder.prepared.side_effect = ValueError("prepared request differs from the reviewed builder identity")
        with patch.dict(GLOBALS, {"Builder": Mock(return_value=builder)}), \
                patch.object(sys, "argv", self.arguments("retire", "--request", "/tmp/request.json",
                                                         "--request-sha256", REQUEST)), \
                self.assertRaisesRegex(ValueError, "reviewed builder identity"):
            RELAY["main"]()
        session.action.assert_not_called()

    def test_prepared_bytes_are_verified_before_computing_the_unit(self):
        launch = {"runner_id": "test-builder", "boot_id": BOOT, "kind": "codex-public-task-responses"}
        unmarked = json.dumps(launch).encode()
        data = json.dumps({**launch, "credential_broker": True}).encode()
        with tempfile.TemporaryDirectory() as directory:
            request = Path(directory) / "request.json"
            request.write_bytes(data)
            builder = object.__new__(RELAY["Builder"])
            builder.identity = {"runner_id": "test-builder", "boot_id": BOOT}
            builder.env = {}
            with patch("subprocess.run", return_value=SimpleNamespace(stdout=(UNIT + "\n").encode())) as unit:
                with self.assertRaisesRegex(ValueError, "independently reviewed digest"):
                    builder.prepared(request, "0" * 64)
                request.write_bytes(unmarked)
                with self.assertRaisesRegex(ValueError, "independent cancellation"):
                    builder.prepared(request, hashlib.sha256(unmarked).hexdigest())
                unit.assert_not_called()
                request.write_bytes(data)
                self.assertEqual(builder.prepared(request, hashlib.sha256(data).hexdigest()), UNIT)
                self.assertEqual(unit.call_args.kwargs["input"], data)
                self.assertEqual(unit.call_args.args[0], [RELAY["BROKER"], "unit"])

    def test_remote_operations_can_only_use_the_authenticated_master(self):
        builder = SimpleNamespace(endpoint=("-p", "12345", "-l", "guest", "127.0.0.1"),
                                  env={}, identity={"boot_id": BOOT})
        session = RELAY["SSHSession"](Path("/tmp/control"), Mock(), builder)
        with patch("subprocess.run", return_value=SimpleNamespace(stdout=b"")) as execute:
            session.action("stage", UNIT + ".token", BINDING)
            argv = execute.call_args.args[0]
            self.assertEqual(argv[:7], ["/usr/bin/ssh", "-F", "/dev/null", "-S", "/tmp/control",
                                       "-o", "ProxyCommand=/usr/bin/false"])
            self.assertIn(BOOT, argv[-1])
            self.assertIn(BINDING, argv[-1])
            self.assertNotIn("limactl", str(argv))

    def test_relay_checks_the_guest_before_forwarding_and_releases_its_socket(self):
        _, session = self.builder()
        session.action.side_effect = [b"", b"31:42\n", b""]
        order = Mock(action=session.action, forward=session.forward)
        with patch.dict(GLOBALS, {"verify_host_socket": Mock()}):
            with RELAY["relay"](session, LEASE) as active:
                self.assertIs(active, session.master)
        self.assertEqual(order.mock_calls, [call.action("claim", LEASE), call.forward("forward"),
                                           call.action("ready", LEASE), call.forward("cancel"),
                                           call.action("release", LEASE + "/31:42")])

    def test_overlapping_relay_does_not_remove_incumbent_socket(self):
        _, session = self.builder()
        session.action.side_effect = subprocess.CalledProcessError(1, ["existing-lease"])
        with patch.dict(GLOBALS, {"verify_host_socket": Mock()}), self.assertRaises(subprocess.CalledProcessError):
            with RELAY["relay"](session, LEASE):
                self.fail("overlapping relay was started")
        session.forward.assert_not_called()
        session.action.assert_called_once_with("claim", LEASE)
