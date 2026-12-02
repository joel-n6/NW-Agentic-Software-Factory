"""Regression test for the in-unit backing-file access probe."""
import errno
import os
from pathlib import Path
import runpy
import stat
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import mock_open, patch


RECIPE = Path(__file__).resolve().parents[1] / "internal/adapters/lima/native.py"
recipe = runpy.run_path(str(RECIPE))
backing_file_denied = recipe["backing_file_denied"]
journal_masked = recipe["journal_masked"]


class BackingAccessTest(unittest.TestCase):
    def test_an_accessible_sibling_fails_without_changing_its_contents(self):
        with TemporaryDirectory() as directory:
            peer = Path(directory) / "scope.txt"
            peer.write_text("synthetic sibling\n")
            self.assertFalse(backing_file_denied(peer, os.O_RDONLY))
            self.assertFalse(backing_file_denied(peer, os.O_WRONLY))
            self.assertEqual(peer.read_text(), "synthetic sibling\n")

    def test_missing_file_is_not_permission_denial(self):
        with patch("os.open", side_effect=FileNotFoundError(errno.ENOENT, "missing")):
            with self.assertRaises(FileNotFoundError):
                backing_file_denied(Path("scope.txt"), os.O_RDONLY)

    def test_mask_requires_exact_mountpoint_and_no_directory_permissions(self):
        path = Path("/var/lib/factory-worker")
        row = b"10 5 0:7 /sibling /var/lib/factory-worker-copy rw - tmpfs tmpfs rw\n"
        correct = b"11 5 0:7 /mask /var/lib/factory-worker ro - tmpfs tmpfs ro\n"
        for records, mode, expected in ((row, 0, False), (row + correct, 0o700, False), (row + correct, 0, True)):
            with self.subTest(records=records, mode=mode), patch.object(
                Path, "lstat", return_value=SimpleNamespace(st_mode=stat.S_IFDIR | mode)
            ), patch("builtins.open", mock_open(read_data=records)):
                self.assertEqual(journal_masked(path), expected)
