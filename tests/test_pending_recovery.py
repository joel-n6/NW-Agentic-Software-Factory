"""Checks on the disposable recovery drill before starting external services."""
import json
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import unittest

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
RESTORE = runpy.run_path(str(SCRIPTS / "check-postgres-restore.py"))
GATEWAY = runpy.run_path(str(SCRIPTS / "check-supervised-gateway.py"))


class PendingRecoveryTest(unittest.TestCase):
    def test_copies_are_independent_and_changed_backup_is_rejected(self):
        with TemporaryDirectory() as temp:
            root = Path(temp)
            original = root / "original"
            original.mkdir(mode=0o700)
            contents = original / "fixture.txt"
            contents.write_bytes(b"accepted")
            contents.chmod(0o400)
            expected, objects = RESTORE["private_store_inventory"](original)
            backup = root / "backup"
            copies = RESTORE["cold_copy_store"](original, backup, expected, objects)
            restored = root / "restored"
            RESTORE["cold_copy_store"](backup, restored, expected, objects | copies)
            self.assertEqual((restored / contents.name).read_bytes(), b"accepted")
            file = backup / contents.name
            file.chmod(0o600)
            file.write_bytes(b"replaced")
            file.chmod(0o400)
            refused = root / "refused"
            with self.assertRaisesRegex(RuntimeError, "source changed"):
                RESTORE["cold_copy_store"](backup, refused, expected, objects)
            self.assertFalse(refused.exists())

    def test_store_inventory_rejects_external_symlink(self):
        with TemporaryDirectory() as temp:
            root = Path(temp)
            external = root / "outside"
            external.write_text("fixture")
            store = root / "store"
            store.mkdir(mode=0o700)
            (store / "file").symlink_to(external)
            with self.assertRaisesRegex(RuntimeError, "link or a special file"):
                RESTORE["private_store_inventory"](store)

    def test_spdx_pin_must_be_unique(self):
        entry = {"fileName": "bin/factory", "checksums": [{"algorithm": "SHA256", "checksumValue": "a" * 64}]}
        inventory = {"spdxVersion": "SPDX-2.3", "files": [entry]}

        def pins():
            return RESTORE["recovery_program_pins"](json.dumps(inventory), ["factory"])

        self.assertEqual(pins(), {"factory": "a" * 64})
        inventory["files"].append(entry)
        with self.assertRaisesRegex(RuntimeError, "one SPDX file"):
            pins()
        inventory["files"].pop()
        entry["checksums"].append({"algorithm": "SHA256", "checksumValue": "b" * 64})
        with self.assertRaisesRegex(RuntimeError, "one SHA-256"):
            pins()
        entry["checksums"].clear()
        with self.assertRaisesRegex(RuntimeError, "one SHA-256"):
            pins()

    def test_staging_detects_program_changed_since_preview(self):
        with TemporaryDirectory() as temp:
            root = Path(temp)
            source, work = root / "bin", root / "staged"
            source.mkdir()
            work.mkdir()
            expected = {}
            for name in GATEWAY["RECOVERY_PROGRAMS"]:
                path = source / name
                path.write_bytes(name.encode())
                path.chmod(0o500)
                expected[name] = GATEWAY["program_digest"](path)
            changed = source / "factory-worker"
            changed.chmod(0o700)
            changed.write_bytes(b"replacement")
            with self.assertRaisesRegex(AssertionError, "packaged executable changed"):
                GATEWAY["stage_recovery_programs"](work, source, expected)
