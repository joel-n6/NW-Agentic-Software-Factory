"""Fail-closed checks shared by synthetic and approved gateway setup."""

import hashlib
import json
from pathlib import Path
import runpy
import subprocess
from tempfile import TemporaryDirectory
import time
import unittest

custody = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/check-supervised-linux-gateway.py"))
BOOT = b"11111111-1111-1111-1111-111111111111\n"
OTHER_BOOT = b"22222222-2222-2222-2222-222222222222\n"


class GatewayCustodyTest(unittest.TestCase):
    def check_before_transfer(self, builder_boot, gateway_boot, mount_data, diagnostic):
        calls = []

        def builder(*args, **kwargs):
            calls.append(("builder", args, kwargs))
            return builder_boot

        def gateway(*args, **kwargs):
            calls.append(("gateway", args, kwargs))
            if args[0] == "cat":
                return gateway_boot
            if args[0] == "findmnt":
                return mount_data
            if args[0] == "id":
                return b"0\n"
            return b""

        with TemporaryDirectory() as path:
            directory = Path(path)
            with self.assertRaisesRegex(ValueError, diagnostic):
                with custody["supervised_linux"](
                    directory, builder, directory, directory / "absent-binary", "relay",
                    12345, {}, {}, None, None, custodian=(gateway, directory, 12344),
                ):
                    self.fail("unexpected activation")
        self.assertTrue(all(not kwargs.get("data") and args[0] != "/bin/bash" for _, args, kwargs in calls))

    def test_same_guest_or_unsupported_mount_refuse_before_staging(self):
        self.check_before_transfer(BOOT, BOOT, b"tmpfs\n", "same boot identity")
        self.check_before_transfer(BOOT, OTHER_BOOT, b"tmpfs\nvirtiofs\n", "host mount")
        self.check_before_transfer(BOOT, OTHER_BOOT, b"ext4\n", "measured /run tmpfs")

    def test_invalid_uid_fails_before_staging(self):
        self.check_before_transfer(BOOT, OTHER_BOOT, b"/run tmpfs\n", "distinct unprivileged")
        for bad in (b"", b"0", b"65534", b"4294967295"):
            with self.subTest(uid=bad), self.assertRaisesRegex(ValueError, "unprivileged"):
                custody["relay_uid"](lambda *args, **kwargs: bad)

    def test_approved_release_refuses_unverified_builder_before_transfer(self):
        calls = []

        def builder(*args, **kwargs):
            calls.append(args)
            self.assertFalse(kwargs.get("data"))
            raise subprocess.CalledProcessError(1, args[:2])

        def untouched(*args, **kwargs):
            self.fail("custodian contacted before builder storage was verified")

        assets = {"route.yaml": b"fixture route", "issuer.pem": b"fixture CA",
                  "upstream.token": b"fixture-key-not-a-real-secret\n"}
        release = dict(zip(("host_route_sha256", "tls_peer_policy_sha256", "upstream_credential_sha256"),
                           (hashlib.sha256(value).hexdigest() for value in assets.values()), strict=True))
        with self.assertRaisesRegex(ValueError, "tmpfs and inactive guest swap"):
            with custody["supervised_linux"](
                Path("/unused"), builder, None, None, "relay", None, {}, {}, None, None,
                custodian=(untouched, None, None), approved=release, lease_expiry=int(time.time()) + 30,
                approved_assets=assets,
            ):
                self.fail("an unsafe builder activated")
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][:2], ("/bin/bash", "-c"))
        self.assertIn("/run/credentials", calls[0][2])
        self.assertIn("/proc/swaps", calls[0][2])

    def test_approved_trace_retains_only_typed_correlation_and_usage(self):
        synthetic_secret = b"fixture-key-not-a-real-secret"
        approved = {"model": "reviewed-model", "observed_model": "actually-served-model"}
        good = {"factory.dispatch_id": "a" * 64, "factory.provider_request_id": "req_test",
                "gen_ai.request.model": "reviewed-model", "gen_ai.response.model": "actually-served-model",
                "gen_ai.usage.input_tokens": 12, "gen_ai.usage.output_tokens": 0}
        unsafe = [
            {**good, "headers": {"Authorization": synthetic_secret.decode()}},
            {**good, "factory.provider_request_id": "req_" + synthetic_secret.decode()},
            {**good, "factory.provider_request_id": "req_wrong_model", "gen_ai.response.model": "wrong"},
            {**good, "factory.dispatch_id": "not-a-digest"},
            {**good, "factory.provider_request_id": "req_wrong_usage_type", "gen_ai.usage.input_tokens": True},
        ]
        raw = synthetic_secret + b"\n" + b"\n".join(json.dumps(row).encode() for row in unsafe)
        result = custody["approved_trace"](raw, approved, synthetic_secret + b"\n")
        self.assertNotIn(synthetic_secret, result)
        rows = [json.loads(line) for line in result.splitlines()]
        self.assertEqual(rows[0], good)
        self.assertEqual(rows[1]["factory.provider_request_id"], "req_wrong_usage_type")
        self.assertNotIn("gen_ai.usage.input_tokens", rows[1])
        self.assertEqual(len(rows), 2)

    def test_approved_route_requires_an_absolute_bounded_lease_before_guest_contact(self):
        def untouched(*args, **kwargs):
            self.fail("invalid approved lease contacted a guest")

        now = int(time.time())
        for expiry in (None, now - 1, now + 601, True):
            with self.subTest(expiry=expiry), self.assertRaisesRegex(ValueError, "expiry|ten minutes"):
                with custody["supervised_linux"](
                    Path("/unused"), untouched, None, None, "relay", None,
                    {}, {}, None, None, custodian=(untouched, None, None), approved={}, lease_expiry=expiry,
                ):
                    self.fail("an invalid release activated")

    def test_only_gone_owner_at_lease_expiry_allows_missing_trace(self):
        def missing(operation):
            self.assertEqual(operation, "logs")
            raise subprocess.CalledProcessError(3, "original guest owner")

        now = int(time.time())
        expired = custody["Compartment"](None, missing, {}, True, now - 1)
        self.assertEqual(expired.logs(), b"")
        active = custody["Compartment"](None, missing, {}, True, now + 15)
        with self.assertRaises(subprocess.CalledProcessError):
            active.logs()

    def test_changed_guest_seal_refuses_under_optimization(self):
        effects = []
        gateway = custody["Compartment"](
            lambda *args: b"foreign-digest route.yaml\n", effects.append,
            {"route.yaml": "reviewed-digest"}, True, int(time.time()) + 20,
        )
        with self.assertRaisesRegex(ValueError, "seal changed"):
            gateway.verify()
        self.assertEqual(effects, ["verify"])
