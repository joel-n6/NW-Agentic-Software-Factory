import hashlib
import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("service_identity", ROOT / "scripts/verify-service-identity.py")
identity = importlib.util.module_from_spec(spec)
spec.loader.exec_module(identity)


class TestServiceIdentity(unittest.TestCase):
    def test_independent_namespaces(self):
        ids = {identity.identifier(role) for role in identity.ROLES}
        self.assertEqual(len(ids), 4)
        for role in identity.ROLES:
            req = identity.requirement(role, "AB12345678")
            self.assertIn(identity.identifier(role), req)
            self.assertIn("anchor apple generic", req)
            self.assertIn("1.2.840.113635.100.6.1.13", req)
            self.assertIn("AB12345678", req)
        for role in ("factory-acceptance", "factory-review-service"):
            self.assertIn('"' + identity.identifier(role) + '"',
                          (ROOT / "internal/brokervault/vault_darwin.h").read_text())
        for team in ("", "AB12345678 or true", "ab12345678"):
            with self.assertRaises(ValueError):
                identity.requirement("factoryd", team)

    def test_reject_unrecognized_commands_before_signing(self):
        for role in ("factory", "factory-credential-broker", "../factoryd", "factory-owner"):
            result = subprocess.run(["/bin/bash", str(ROOT / "scripts/build-credential-broker.sh"),
                                     "--service", role, "/invalid/output"],
                                    env={}, capture_output=True)
            self.assertIn(b"Unknown service role", result.stderr)
            self.assertNotEqual(result.returncode, 0)

    def test_refuse_drift(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "service"
            path.write_bytes(b"current")
            digest = hashlib.sha256(b"current").hexdigest()
            link = path.with_suffix(".link")
            link.symlink_to(path)
            with patch.object(identity.subprocess, "run") as check:
                for source, pin in ((link, digest), (path, "a" * 64)):
                    with self.assertRaises(ValueError):
                        identity.verify(source, "factoryd", "AB12345678", pin)
                check.assert_not_called()
                for output, entitlements in (("", b""), ("CodeDirectory flags=0x10000(runtime)", b"extra")):
                    with patch.object(identity.subprocess, "check_output", side_effect=[output, entitlements]):
                        with self.assertRaises(ValueError):
                            identity.verify(path, "factoryd", "AB12345678", digest)

    def test_changed_requirement_stops_replacement(self):
        with patch("sys.argv", ["verify", "factoryd", "AB12345678", "/new", "new",
                                "--previous", "/old", "old"]), \
             patch.object(identity, "verify", side_effect=["current", "previous"]):
            with self.assertRaisesRegex(ValueError, "requirement changed"):
                identity.main()

    def test_private_settings_only(self):
        spec = importlib.util.spec_from_file_location("settings", ROOT / "scripts/service-signing-settings.py")
        settings = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(settings)
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp).resolve()
            repo = folder / "checkout"
            repo.mkdir(mode=0o700)
            path = folder / "settings"
            valid = '{"team_id":"AB12345678","certificate_sha1":"' + "B" * 40 + '"}'
            path.write_text(valid)
            path.chmod(0o600)
            self.assertEqual(settings.selectors(path, repo), ("AB12345678", "B" * 40))
            with self.assertRaises(ValueError):
                settings.selectors(path, folder)
            link = folder / "link"
            link.symlink_to(path)
            with self.assertRaises(OSError):
                settings.selectors(link, repo)
            path.chmod(0o644)
            with self.assertRaises(ValueError):
                settings.selectors(path, repo)
            path.chmod(0o600)
            for bad in ("{}", valid.replace("AB12345678", "invalid"),
                        valid[:-1] + ',"team_id":"AB12345678"}', valid[:-1] + ',"password":"x"}'):
                path.write_text(bad)
                with self.assertRaises(ValueError):
                    settings.selectors(path, repo)
