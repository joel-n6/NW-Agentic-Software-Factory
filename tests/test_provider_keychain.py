"""Credential enrollment and Mac Keychain custody use disposable values only."""
import contextlib
import ctypes as C
import getpass
import hashlib
import io
import os
from pathlib import Path
import runpy
import secrets
import sys
import tempfile
import unittest
from unittest.mock import patch
import warnings

MODULE = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/provider_keychain.py"))
MAIN = MODULE["main"]
GLOBALS = MAIN.__globals__


class Enrollment(unittest.TestCase):
    def test_input_format(self):
        for invalid in (b"A" * 32, b"sk-short", b"sk-" + b"A" * 498,
                        b"sk-" + b"A" * 20 + b"\n", b"sk-" + b"\0" * 32):
            with self.subTest(length=len(invalid)), self.assertRaisesRegex(ValueError, "Unsupported"):
                MODULE["validate_key"](invalid)
        for length in (16, 500):
            canary = b"sk-" + b"A" * (length - 3)
            self.assertEqual(MODULE["validate_key"](canary), canary)

    def test_echo_fallback_stops_before_enrollment(self):
        def failed_tty(_prompt):
            warnings.warn("echo fallback", getpass.GetPassWarning)
            self.fail("input read after failed no-echo setup")

        with patch.dict(GLOBALS, {"Keychain": FakeStore, "disable_core_dumps": lambda: None}), \
                patch("getpass.getpass", failed_tty), self.assertRaises(getpass.GetPassWarning):
            MAIN(["enroll"])

    def test_unexpected_arguments_are_never_echoed(self):
        output = io.StringIO()
        with contextlib.redirect_stdout(output), self.assertRaisesRegex(ValueError, "^Usage:") as failure:
            MAIN(["enroll", "synthetic-private-argument"])
        self.assertNotIn("synthetic-private-argument", str(failure.exception))
        self.assertFalse(output.getvalue())

    def test_only_pin_printed(self):
        canary = "sk-" + secrets.token_hex(32)
        output = io.StringIO()
        with patch.dict(GLOBALS, {"Keychain": FakeStore, "disable_core_dumps": lambda: None}), \
                patch("getpass.getpass", return_value=canary), contextlib.redirect_stdout(output):
            MAIN(["enroll"])
        self.assertTrue(output.getvalue() == hashlib.sha256(canary.encode()).hexdigest() + "\n")


class FakeStore:
    def default(self):
        return contextlib.nullcontext(None)

    def enroll(self, _keychain, value):
        return hashlib.sha256(value).hexdigest()


@unittest.skipUnless(sys.platform == "darwin" and os.environ.get("FACTORY_TEST_MACOS_KEYCHAIN") == "1",
                     "opt-in macOS disposable Keychain integration")
class MacKeychain(unittest.TestCase):
    def test_native_enroll_read_duplicate_conflict_and_locked_denial(self):
        store = MODULE["Keychain"]()
        api = store.security
        ptr = C.c_void_p
        api.SecKeychainCreate.argtypes = [C.c_char_p, C.c_uint32, ptr, C.c_ubyte, ptr, C.POINTER(ptr)]
        api.SecKeychainDelete.argtypes = [ptr]
        api.SecKeychainLock.argtypes = [ptr]
        with tempfile.TemporaryDirectory() as folder, store.unattended():
            name = os.fsencode(Path(folder) / "disposable.keychain")
            unlock = secrets.token_hex(32).encode()
            keychain = ptr()
            self.assertEqual(api.SecKeychainCreate(name, len(unlock), unlock, False, None, C.byref(keychain)), 0)
            try:
                canary = b"sk-" + secrets.token_hex(32).encode()
                pin = hashlib.sha256(canary).hexdigest()
                with self.assertRaisesRegex(ValueError, "missing, locked or inaccessible"):
                    store.read(keychain)
                for _ in range(2):
                    self.assertTrue(store.enroll(keychain, canary) == pin)
                with self.assertRaisesRegex(ValueError, "different key"):
                    store.enroll(keychain, b"sk-" + secrets.token_hex(32).encode())
                with patch.object(store, "default", return_value=contextlib.nullcontext(keychain)), \
                        patch.dict(GLOBALS, {"Keychain": lambda: store}):
                    self.assertTrue(MODULE["read_openai_key"]() == canary)
                self.assertEqual(api.SecKeychainLock(keychain), 0)
                with self.assertRaisesRegex(ValueError, "missing, locked or inaccessible"):
                    store.read(keychain)
                for file in Path(folder).iterdir():
                    if file.is_file():
                        self.assertFalse(canary in file.read_bytes(), "canary appeared in Keychain files")
            finally:
                try:
                    self.assertEqual(api.SecKeychainDelete(keychain), 0)
                finally:
                    store.release(keychain)
