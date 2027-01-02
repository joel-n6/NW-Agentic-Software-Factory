"""Offline worker protocol checks. Never call a provider or the installed service."""
import base64
import json
from pathlib import Path
import runpy
import socket
import tempfile
import threading
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
W = runpy.run_path(str(ROOT / "scripts/journey_worker.py"))
D = W["D"]


class JourneyExchangeTest(unittest.TestCase):
    def test_dispatch_needs_exact_controller_and_live_guard(self):
        raw = b"offline manifest"
        pin = D["digest"](raw)
        for mode in ("admitted", "wrong", "revoked", "claimed"):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as tmp:
                job = Path(tmp)
                left, right = socket.socketpair()
                left.settimeout(3)
                right.settimeout(3)
                seen = []

                def controller():
                    with right, right.makefile("rwb", buffering=0) as stream:
                        seen.append(stream.readline())
                        if mode == "wrong":
                            stream.write(b"dispatch wrong\n")
                            return
                        stream.write(f"dispatch {pin}\n".encode())
                        seen.append(stream.readline())
                        if mode == "revoked":
                            return
                        stream.write(b"continue\n")
                        seen.append(stream.readline())

                def fake(directory, root, expected, *, authorize):
                    if not authorize(expected):
                        raise ValueError("held")
                    for name in ("claimed", "candidate", "result"):
                        (directory / (name + ".json")).write_bytes(name.encode())
                    return "claimed" if mode == "claimed" else "verified_local_proposal"

                thread = threading.Thread(target=controller)
                thread.start()
                with left, left.makefile("rwb") as stream, patch.dict(D, dispatch=fake):
                    if mode == "admitted":
                        W["exchange"](stream, job, ROOT, raw)
                    else:
                        with self.assertRaises(ValueError):
                            W["exchange"](stream, job, ROOT, raw)
                thread.join(4)
                self.assertFalse(thread.is_alive())
                self.assertEqual(seen[0], raw + b"\n")
                if mode == "admitted":
                    self.assertEqual(seen[1], f"guard {pin}\n".encode())
                    self.assertEqual(base64.b64decode(json.loads(seen[2])["claim"]), b"claimed")
                else:
                    self.assertFalse(any(line.startswith(b"{") for line in seen))


class HeadReplayTest(unittest.TestCase):
    def test_exact_head_and_paths_before_container(self):
        module = runpy.run_path(str(ROOT / "scripts/replay-journey-head.py"))
        checker = module["J"]
        base, head = "base", "head"
        candidate = b"opaque candidate"
        replies = [b"base\n", b"head\n", checker["TARGET"].encode() + b"\0",
                   b"100644 blob candidate", str(len(candidate)).encode(), candidate]
        for mode in ("ok", "changed", "extra", "symlink", "huge"):
            data = list(replies)
            if mode == "changed":
                data[1] = b"other"
            if mode == "extra":
                data[2] += b"extra\0"
            if mode == "symlink":
                data[3] = b"120000 blob candidate"
            if mode == "huge":
                data[4] = b"65536"
            with self.subTest(mode=mode), patch("subprocess.check_output", side_effect=data), \
                    patch("subprocess.run") as pull, patch.dict(checker["QUEUE"]), \
                    patch.dict(checker, replay=unittest.mock.Mock(return_value={})), patch("builtins.print"):
                if mode == "ok":
                    module["main"](base, head)
                    pull.assert_called_once()
                    self.assertEqual(checker["replay"].call_args.args, (ROOT, candidate))
                else:
                    with self.assertRaises(ValueError):
                        module["main"](base, head)
                    pull.assert_not_called()
                    checker["replay"].assert_not_called()
