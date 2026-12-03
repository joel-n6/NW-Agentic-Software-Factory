"""Regression checks for measuring the installed programs rather than the launchers."""

import hashlib
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import Mock


SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
VERIFY = runpy.run_path(str(SCRIPTS / "check_installed_pair.py"))["verify_installed_pair"]


class InstalledPairTest(unittest.TestCase):
    def setUp(self):
        scratch = TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name).resolve()
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.installation_id = "1" * 64
        self.generation = "2" * 64
        self.content = {name: f"packaged {name}\n".encode() for name in ("factory", "factoryd")}
        self.pins = {name: hashlib.sha256(data).hexdigest() for name, data in self.content.items()}
        self.install = {"installation_id": self.installation_id,
                        **{name: str(self.bin / name) for name in self.content}}

    @staticmethod
    def executable(path, data):
        path.write_bytes(data)
        path.chmod(0o700)

    def flat_layout(self):
        for name, data in self.content.items():
            payload = f"{name}-{self.installation_id}-{self.pins[name]}"
            self.executable(self.bin / payload, data)
            (self.bin / name).symlink_to(payload)

    def generation_layout(self):
        self.install["generation_sha256"] = self.generation
        selected = self.bin / "releases" / self.generation
        selected.mkdir(parents=True)
        (self.bin / "current").symlink_to(Path("releases") / self.generation)
        for name, data in self.content.items():
            self.executable(self.bin / name, f"launcher for {name}\n".encode())
            self.executable(selected / (name + "-v2"), data)
        status = {"installation_id": self.installation_id, "generation_sha256": self.generation,
                  **{name + "_sha256": digest for name, digest in self.pins.items()}}
        return selected, status

    def test_legacy_signed_aliases_are_measured_without_generation_status(self):
        self.flat_layout()
        result = Mock()
        self.assertEqual(VERIFY(self.root, self.install, self.pins, result), (self.pins, None))
        result.assert_not_called()
        target = (self.bin / "factory").readlink()
        flat_alias = self.bin / "factory"
        flat_alias.unlink()
        flat_alias.symlink_to(self.bin / target)
        with self.assertRaisesRegex(ValueError, "flat installation alias"):
            VERIFY(self.root, self.install, self.pins, result)

    def test_generation_measures_payload_and_queries_normal_launcher(self):
        selected, status = self.generation_layout()
        result = Mock(return_value=status)
        self.assertNotEqual((self.bin / "factory").read_bytes(), (selected / "factory-v2").read_bytes())
        self.assertEqual(VERIFY(self.root, self.install, self.pins, result),
                         (self.pins, {**status, "selection_target": f"releases/{self.generation}"}))
        result.assert_called_once_with(self.bin / "factory", "release", "status", "--root", self.root)

    def test_rejects_wrong_paths_selection_and_payload(self):
        selected, status = self.generation_layout()
        result = Mock(return_value=status)
        with self.assertRaisesRegex(ValueError, "unexpected launcher path"):
            VERIFY(self.root, {**self.install, "factory": str(selected / "factory-v2")}, self.pins, result)
        current = self.bin / "current"
        current.unlink()
        current.symlink_to(selected)
        with self.assertRaisesRegex(ValueError, "current release path differs"):
            VERIFY(self.root, self.install, self.pins, result)
        current.unlink()
        current.symlink_to(Path("releases") / self.generation)
        program = selected / "factory-v2"
        program.rename(selected / "other")
        program.symlink_to("other")
        with self.assertRaisesRegex(ValueError, "regular installed executable"):
            VERIFY(self.root, self.install, self.pins, result)
        program.unlink()
        self.executable(program, b"changed selected binary")
        with self.assertRaisesRegex(ValueError, "installed executable differs"):
            VERIFY(self.root, self.install, self.pins, result)
        result.assert_not_called()

    def test_rejects_wrong_release_status(self):
        _, status = self.generation_layout()
        wrong = "3" * 64
        for field, message in (("installation_id", "selected release differs"),
                               ("generation_sha256", "selected release differs"),
                               ("factoryd_sha256", "release status differs")):
            with self.subTest(field=field), self.assertRaisesRegex(ValueError, message):
                VERIFY(self.root, self.install, self.pins, Mock(return_value={**status, field: wrong}))

    def test_gateway_refuses_conflicting_packaged_sources_before_fixture_setup(self):
        check = runpy.run_path(str(SCRIPTS / "check-supervised-gateway.py"))["check"]
        missing = Path("/missing")
        with self.assertRaisesRegex(AssertionError, "select one packaged program source"):
            check(missing, missing, recovery_programs=(missing, {}), verified_distribution=(missing, "0" * 64))
