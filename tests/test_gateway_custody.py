"""Fail-closed checks shared by synthetic and approved gateway setup."""

from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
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

    def test_changed_guest_seal_refuses_under_optimization(self):
        effects = []
        gateway = custody["Compartment"](
            lambda *args: b"foreign-digest route.yaml\n", effects.append,
            {"route.yaml": "reviewed-digest"}, True,
        )
        with self.assertRaisesRegex(ValueError, "seal changed"):
            gateway.verify()
        self.assertEqual(effects, ["verify"])
