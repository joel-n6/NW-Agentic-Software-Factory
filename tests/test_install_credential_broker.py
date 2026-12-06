"""Verify root-install input handling using only disposable test artifacts."""
import hashlib
from io import BytesIO
from pathlib import Path
import platform
import plistlib
import runpy
import subprocess
import sys
import unittest
from types import SimpleNamespace
from unittest.mock import patch
from tempfile import TemporaryDirectory
from textwrap import dedent

REPO = Path(__file__).resolve().parents[1]
INSTALL = runpy.run_path(str(REPO / "scripts/install-credential-broker.py"))
AGENT = (REPO / "deploy/local" / INSTALL["AGENT"]).read_bytes()


def pin(data):
    return hashlib.sha256(data).hexdigest()


def frame(*values):
    return BytesIO(b"".join(f"{len(value)}\n".encode() + value for value in values))


class BrokerInstallerInputs(unittest.TestCase):
    def test_installer_selects_one_distinct_non_root_controller(self):
        for resolved, accepted in ((502, True), (501, False), (0, False)):
            with self.subTest(uid=resolved), patch("pwd.getpwnam", return_value=SimpleNamespace(pw_uid=resolved)):
                if accepted:
                    self.assertEqual(INSTALL["controller_uid"]("fixture", 501), resolved)
                else:
                    with self.assertRaisesRegex(ValueError, "non-root controller"):
                        INSTALL["controller_uid"]("fixture", 501)

    def test_documented_bootstrap_executes_only_the_pinned_inline_bytes(self):
        docs = (REPO / "docs" / "credential-broker.md").read_text()
        payload = docs.split("/usr/bin/python3 -I -S -c '\n", 1)[1].split("\n   '", 1)[0]
        bootstrap = dedent(payload)
        approved = b"print('fixture installer ran')\n"
        substituted = b"print('substituted installer ran')\n"
        for program, expected in ((approved, b"fixture installer ran\n"), (substituted, b"")):
            result = subprocess.run([sys.executable, "-I", "-S", "-c", bootstrap, pin(approved), "fixture", "fixture"],
                                    input=frame(program).getvalue(), capture_output=True)
            self.assertEqual(result.stdout, expected)
            self.assertEqual(result.returncode, 0 if expected else 1)

    def test_launch_agent_rejects_extra_duplicate_or_wrong_type(self):
        INSTALL["check_launch_agent"](AGENT)
        plist = plistlib.loads(AGENT)
        plist["EnvironmentVariables"] = {"EXTRA": "fixture"}
        with self.assertRaisesRegex(ValueError, "approved service definition"):
            INSTALL["check_launch_agent"](plistlib.dumps(plist))
        with self.assertRaisesRegex(ValueError, "duplicate LaunchAgent property"):
            INSTALL["check_launch_agent"](AGENT.replace(b"<key>Label</key>", b"<key>Label</key><string>fixture</string><key>Label</key>"))
        with self.assertRaisesRegex(ValueError, "approved service definition"):
            INSTALL["check_launch_agent"](AGENT.replace(b"<true/>", b"<integer>1</integer>"))

    def test_missing_or_mismatched_digest_fails_before_artifact_use(self):
        with TemporaryDirectory() as temp:
            stage = Path(temp)
            with self.assertRaisesRegex(ValueError, "approved digest"):
                INSTALL["stage_artifact"](frame(b"different bytes"), stage / "fixture", pin(b"reviewed bytes"), 1024)
            with self.assertRaisesRegex(ValueError, "installation limit"):
                INSTALL["stage_artifact"](frame(b"a" * 32), stage / "oversized", pin(b"a" * 32), 16)
            self.assertFalse((stage / "oversized").exists())


@unittest.skipUnless(sys.platform == "darwin", "native macOS signature and publication")
class MacBrokerInstaller(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        source = self.root / "test.c"
        source.write_text("int main(void) { return 0; }\n")
        self.binary = self.root / "built-broker"
        subprocess.run(["/usr/bin/clang", str(source), "-o", str(self.binary)], capture_output=True, check=True)
        self.unreviewed = self.binary.read_bytes()
        subprocess.run(["/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime", "--identifier",
                        INSTALL["LABEL"], str(self.binary)], capture_output=True, check=True)
        self.approved = self.binary.read_bytes()

    def test_checks_exact_copied_macos_artifacts_and_refuses_occupied_publish(self):
        stage = self.root / "stage"
        stage.mkdir(mode=0o700)
        INSTALL["stage_inputs"](frame(self.approved, AGENT), stage, pin(self.approved), pin(AGENT))
        target = self.root / "target"
        target.mkdir()
        incumbent = target / "incumbent"
        incumbent.write_bytes(b"retain this")
        with self.assertRaisesRegex(ValueError, "exclusive installation publication failed"):
            INSTALL["publish"](stage, target)
        self.assertEqual(incumbent.read_bytes(), b"retain this")
        destination = self.root / "free"
        INSTALL["publish"](stage, destination)
        self.assertEqual((destination / INSTALL["BINARY"]).read_bytes(), self.approved)
        self.assertEqual((destination / INSTALL["AGENT"]).read_bytes(), AGENT)

    def test_digest_approval_does_not_substitute_for_hardened_signature_or_plist_shape(self):
        for name, binary, agent, error in (
            ("not-hardened", self.unreviewed, AGENT, (ValueError, subprocess.CalledProcessError)),
            ("changed-plist", self.approved, AGENT.replace(b"<integer>30</integer>", b"<integer>31</integer>"), ValueError),
        ):
            with self.subTest(name=name):
                stage = self.root / name
                stage.mkdir()
                with self.assertRaises(error):
                    INSTALL["stage_inputs"](frame(binary, agent), stage, pin(binary), pin(agent))

    @unittest.skipUnless(platform.machine() == "arm64", "native broker build targets Apple Silicon")
    def test_build_requires_output_ancestry_protected_from_other_accounts(self):
        script = REPO / "scripts/build-credential-broker.sh"
        shared = self.root / "shared"
        shared.mkdir()
        private = shared / "private"
        private.mkdir(mode=0o700)
        shared.chmod(0o777)
        for parent in (shared, private):
            destination = parent / "broker"
            result = subprocess.run(["/bin/bash", str(script), str(destination)], capture_output=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(b"protected from other accounts", result.stderr)
            self.assertFalse(destination.exists())
        shared.chmod(0o700)
        subprocess.run(["/bin/chmod", "+a", "everyone allow add_file", str(shared)], check=True)
        result = subprocess.run(["/bin/bash", str(script), str(private / "broker")], capture_output=True, timeout=10)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"no extended allow permissions", result.stderr)
