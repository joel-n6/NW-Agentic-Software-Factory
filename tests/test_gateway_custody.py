"""Fail-closed checks shared by synthetic and approved gateway setup."""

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
