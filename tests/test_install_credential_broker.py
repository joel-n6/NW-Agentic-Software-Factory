"""Verify root-install input handling using only disposable test artifacts."""
import hashlib
import os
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
DAEMON = (REPO / "deploy/local" / (INSTALL["LABEL"] + ".system.plist")).read_bytes()


def pin(data):
    return hashlib.sha256(data).hexdigest()


def frame(*values):
    return BytesIO(b"".join(f"{len(value)}\n".encode() + value for value in values))


class BrokerInstallerInputs(unittest.TestCase):
    def test_identity_transition_requires_direction_team_and_separate_service(self):
        check = INSTALL["check_transition"]
        team = "TEAM123456"
        rules = {"legacy": b'designated => cdhash H"abcdef"',
                 "new": ("designated => " + INSTALL["TEAM_RULE"] + team).encode()}
        with patch.dict(check.__globals__, broker_requirement=rules.__getitem__):
            check("legacy", "new", "adopt", team)
            check("new", "legacy", "rollback", team)
            for args in [("legacy", "legacy", "adopt", team), ("new", "new", "rollback", team),
                         ("new", "legacy", "adopt", team), ("legacy", "new", "rollback", team),
                         ("legacy", "new", "adopt", "TEAM654321"), ("legacy", "new", "other", team)]:
                with self.subTest(args=args), self.assertRaises(ValueError):
                    check(*args)
            rules["new"] = rules["new"].replace(b".developer-id", b"")
            with self.assertRaises(ValueError):
                check("legacy", "new", "adopt", team)

    def test_team_quoting_is_normalized_before_comparing_requirements(self):
        check = INSTALL["check_transition"]
        prefix = ("designated => " + INSTALL["TEAM_RULE"]).encode()
        legacy = b'# designated => cdhash H"abcdef"'
        team = "1TEAM23456"
        raw = team.encode()
        quoted = b'"' + raw + b'"'

        def codesign(command, **kwargs):
            if "-r-" in command:
                return SimpleNamespace(stdout=legacy if command[-1] == "legacy" else prefix + value)
            self.assertIn('-R=', command[-2])
            self.assertTrue(command[-2].endswith(quoted.decode()))

        with patch.dict(check.__globals__, verify_signature=lambda *args: None), patch("subprocess.run", codesign):
            for value in (quoted, raw):
                check("legacy", "new", "adopt", team)
                check("new", "legacy", "rollback", team)
                with self.assertRaises(ValueError):
                    check("legacy", "new", "adopt", "1TEAM65432")
            for value in (quoted[1:], quoted[:-1], b'"' + quoted + b'"', quoted + b" or true", b'""'):
                with self.subTest(value=value), self.assertRaisesRegex(ValueError, "invalid Developer ID team"):
                    check("legacy", "new", "adopt", team)

    def test_identity_recovery_binds_team_and_direction(self):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            base, guard, launch, stage = [root / name for name in ("Broker", "guard", "daemon", "stage")]
            for path in (base, guard, launch, stage, base / "state", base / "run", base / "run/502"):
                path.mkdir(mode=0o700)
            agent, helper, binary = (INSTALL[k] for k in ("AGENT", "CONNECT", "BINARY"))
            (base / "controller.uid").write_bytes(b"502\n")
            (base / "keychain.mode").write_bytes(b"system\n")
            (base / binary).write_bytes(b"legacy")
            (launch / agent).write_bytes(DAEMON)
            for folder in (stage, base):
                (folder / agent).write_bytes(DAEMON)
                (folder / helper).write_bytes(b"prompt")
            (stage / binary).write_bytes(b"team")
            pins = [pin(b"legacy"), pin(DAEMON), pin(b"prompt"), pin(DAEMON)]
            upgrade = INSTALL["replace_offline"]
            args = (stage, 502, os.getuid(), pins)
            identity = ("adopt", "TEAM123456")
            with patch.dict(upgrade.__globals__, BASE=base, GUARD=guard, DAEMONS=launch,
                            stopped_service=lambda: None, checked_install_file=Path.read_bytes,
                            inspect_funding=lambda *args: b"", sync_installation=lambda: None,
                            check_launch_agent=lambda raw, system, legacy: self.assertEqual(raw, DAEMON)), patch("subprocess.run"):
                (stage / helper).write_bytes(b"changed")
                with self.assertRaisesRegex(ValueError, "must preserve"):
                    upgrade(*args, transition=identity)
                (stage / helper).write_bytes(b"prompt")
                with patch.dict(upgrade.__globals__, check_transition=lambda *args: self.fail("unexpected migration")):
                    with self.assertRaisesRegex(ValueError, "must preserve"):
                        upgrade(*args, remount=("15", None), transition=identity)
                self.assertFalse((base / "upgrade.pending").exists())
                replace = os.replace
                def interrupt(src, dest):
                    if dest == base / helper:
                        raise OSError("interrupted")
                    replace(src, dest)
                with patch.dict(upgrade.__globals__, check_transition=lambda *args: self.assertEqual(args[2:], identity)):
                    with patch("os.replace", interrupt), self.assertRaisesRegex(OSError, "interrupted"):
                        upgrade(*args, transition=identity)
                self.assertFalse((base / binary).exists())
                for wrong in (None, ("rollback", identity[1]), ("adopt", "TEAM654321")):
                    with self.assertRaises(ValueError):
                        upgrade(*args, transition=wrong)
                upgrade(*args, transition=identity)
                self.assertEqual((base / binary).read_bytes(), b"team")
                self.assertFalse((base / "upgrade.pending").exists())

    def test_remount_requires_exact_device_and_checkpoint(self):
        check = INSTALL["checked_remount"]
        data = (b'{"previous_device":15,"checkpoint_sha256":"' + b"a"*64 +
                b'","mapping":{"format":"apfs-v1"}}\n')
        with patch("builtins.print"):
            self.assertIsNone(check(data, "15", None))
        self.assertEqual(check(data, "15", pin(data)), b'{"format":"apfs-v1"}\n')
        for raw, device in [(b"", "15"), (data, "16"), (data.replace(b"a"*64, b"b"*64), "15")]:
            with self.assertRaises(ValueError):
                check(raw, device, pin(data))

    def test_offline_upgrade_resumes_without_replacing_budget_or_identity(self):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            base, guard, launch, stage = [root / name for name in ("Broker", "guard", "daemon", "stage")]
            for path in (base, guard, launch, stage, base / "state", base / "run", base / "run/502"):
                path.mkdir(mode=0o700)
            retained = {base / "controller.uid": b"502\n", base / "keychain.mode": b"system\n",
                        base / "state/ledger": b"reserved", guard / "witness": b"original"}
            for path, data in retained.items():
                path.write_bytes(data)
            identities = {path: path.stat().st_ino for path in retained}
            agent, helper, binary = (INSTALL[k] for k in ("AGENT", "CONNECT", "BINARY"))
            old = DAEMON.replace(b"serve-system", b"serve")
            for path, data in [(base / binary, b"original"), (base / helper, b"prompt"),
                               (base / agent, old), (launch / agent, old)]:
                path.write_bytes(data)
            pins = list(map(pin, [b"original", old, b"prompt", old]))
            def prepare():
                for name, data in [(binary, b"new"), (helper, b"new prompt"), (agent, DAEMON)]:
                    (stage / name).write_bytes(data)
            prepare()
            upgrade = INSTALL["replace_offline"]
            with patch.dict(upgrade.__globals__, BASE=base, GUARD=guard, DAEMONS=launch,
                            stopped_service=lambda: None, checked_install_file=Path.read_bytes,
                            check_continuity=lambda current, candidate: None,
                            inspect_funding=lambda stage, uid: b'{"synthetic":true}\n', publish=os.rename,
                            check_launch_agent=lambda raw, system, legacy: self.assertEqual(raw, old)), \
                    patch("subprocess.run"):
                with self.assertRaisesRegex(ValueError, "controller"):
                    upgrade(stage, 503, os.getuid(), pins)
                with self.assertRaisesRegex(ValueError, "incumbent"):
                    upgrade(stage, 502, os.getuid(), ["0" * 64, *pins[1:]])
                self.assertEqual((base / binary).read_bytes(), b"original")
                def incompatible(current, candidate):
                    self.assertEqual((current, candidate), (base / binary, stage / binary))
                    raise ValueError("signing requirement changed")
                with patch.dict(upgrade.__globals__, check_continuity=incompatible):
                    for remount in (None, ("15", None), ("15", "0" * 64)):
                        with self.assertRaisesRegex(ValueError, "signing requirement changed"):
                            upgrade(stage, 502, os.getuid(), pins, remount)
                        self.assertFalse((base / "upgrade.pending").exists())
                        self.assertEqual((base / binary).read_bytes(), b"original")
                        self.assertEqual((base / agent).read_bytes(), old)
                        self.assertEqual((base / helper).read_bytes(), b"prompt")
                plan = (b'{"previous_device":15,"checkpoint_sha256":"' + b"a"*64 +
                        b'","mapping":{"synthetic":true}}\n')
                with patch.dict(upgrade.__globals__, inspect_funding=lambda *args: plan), patch("builtins.print"):
                    upgrade(stage, 502, os.getuid(), pins, ("15", None))
                    with self.assertRaisesRegex(ValueError, "approved remount plan"):
                        upgrade(stage, 502, os.getuid(), pins, ("15", "0"*64))
                    self.assertFalse((base / "upgrade.pending").exists())
                    self.assertFalse((base / "broker-directories.json").exists())
                    self.assertEqual((base / binary).read_bytes(), b"original")
                replace = os.replace
                def interrupted(src, dest):
                    if dest == launch / agent:
                        raise OSError("simulated interruption")
                    replace(src, dest)
                with patch("os.replace", interrupted), self.assertRaisesRegex(OSError, "interruption"):
                    upgrade(stage, 502, os.getuid(), pins)
                self.assertFalse((base / binary).exists())
                mapping = base / "broker-directories.json"
                self.assertEqual(mapping.read_bytes(), b'{"synthetic":true}\n')
                self.assertEqual(mapping.stat().st_mode & 0o777, 0o444)
                original_inode = mapping.stat().st_ino
                prepare()
                with self.assertRaisesRegex(ValueError, "pending upgrade"):
                    upgrade(stage, 502, os.getuid(), ["a" * 64, *pins[1:]])
                with patch.dict(upgrade.__globals__, inspect_funding=lambda stage, uid: b"changed"):
                    with self.assertRaisesRegex(ValueError, "original funding proof"):
                        upgrade(stage, 502, os.getuid(), pins)
                upgrade(stage, 502, os.getuid(), pins)
                self.assertEqual(mapping.stat().st_ino, original_inode)
                self.assertFalse((base / "upgrade.pending").exists())
            self.assertEqual((base / binary).read_bytes(), b"new")
            self.assertEqual((base / helper).read_bytes(), b"new prompt")
            for path in (base / agent, launch / agent):
                self.assertEqual(path.read_bytes(), DAEMON)
            for path, data in retained.items():
                self.assertEqual(path.read_bytes(), data)
                self.assertEqual(path.stat().st_ino, identities[path])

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
        with self.assertRaisesRegex(ValueError, "duplicate launch service property"):
            INSTALL["check_launch_agent"](AGENT.replace(b"<key>Label</key>", b"<key>Label</key><string>fixture</string><key>Label</key>"))
        with self.assertRaisesRegex(ValueError, "approved service definition"):
            INSTALL["check_launch_agent"](AGENT.replace(b"<true/>", b"<integer>1</integer>"))

    def test_upgrade_accepts_only_the_two_reviewed_system_incumbents(self):
        check = INSTALL["check_launch_agent"]
        for service in (DAEMON, DAEMON.replace(b"serve-system", b"serve")):
            check(service, True, legacy=True)
            with self.assertRaisesRegex(ValueError, "approved service definition"):
                check(service.replace(b"nwfactorybroker", b"root"), True, legacy=True)
        with self.assertRaisesRegex(ValueError, "approved service definition"):
            check(AGENT, True, legacy=True)

    def test_boot_service_requires_its_exact_unprivileged_account(self):
        INSTALL["check_launch_agent"](DAEMON, system_keychain=True)
        for service, system_keychain in ((AGENT, True), (DAEMON, False),
                                         (DAEMON.replace(b"serve-system", b"serve"), True),
                                         (DAEMON.replace(b"nwfactorybroker", b"root"), True)):
            with self.subTest(system_keychain=system_keychain, service=service):
                with self.assertRaisesRegex(ValueError, "approved service definition"):
                    INSTALL["check_launch_agent"](service, system_keychain=system_keychain)

    def test_boot_service_rejects_encodings_the_broker_cannot_parse(self):
        utf16 = DAEMON.decode("utf-8").replace('encoding="UTF-8"', 'encoding="UTF-16"').encode("utf-16")
        self.assertEqual(plistlib.loads(utf16, fmt=plistlib.FMT_XML)["ProgramArguments"][-1],
                         "serve-system")
        for service in (utf16, b"\xef\xbb\xbf" + DAEMON,
                        DAEMON.replace(b'encoding="UTF-8"', b'encoding="ISO-8859-1"')):
            with self.subTest(service=service[:64]):
                with self.assertRaisesRegex(ValueError, "UTF-8 XML"):
                    INSTALL["check_launch_agent"](service, system_keychain=True)

    @unittest.skipUnless(sys.platform == "darwin", "macOS plutil is the installed parser")
    def test_boot_service_rejects_plist_mac_os_cannot_parse(self):
        spaced_integer = DAEMON.replace(b"<integer>30</integer>", b"<integer> 30 </integer>")
        self.assertEqual(plistlib.loads(spaced_integer, fmt=plistlib.FMT_XML)["ThrottleInterval"], 30)
        with self.assertRaisesRegex(ValueError, "macOS rejected"):
            INSTALL["check_launch_agent"](spaced_integer, system_keychain=True)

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

    def test_same_identifier_does_not_preserve_ad_hoc_identity(self):
        candidate = self.root / "incoming"
        candidate.write_bytes(self.approved)
        INSTALL["check_continuity"](self.binary, candidate)
        source = self.root / "test.c"
        source.write_text("int main(void) { return 1; }")
        subprocess.run(["/usr/bin/clang", str(source), "-o", str(candidate)], check=True)
        subprocess.run(["/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime",
                        "--identifier", INSTALL["LABEL"], str(candidate)], capture_output=True, check=True)
        with self.assertRaisesRegex(ValueError, "signing requirement changed"):
            INSTALL["check_continuity"](self.binary, candidate)
        self.assertEqual(self.binary.read_bytes(), self.approved)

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

    def test_boot_service_uses_the_exact_reviewed_artifacts(self):
        helper = self.root / "synthetic-helper"
        helper.write_bytes(self.approved)
        subprocess.run(["/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime", "--identifier",
                        INSTALL["CONNECT_LABEL"], str(helper)], capture_output=True, check=True)
        approved_helper = helper.read_bytes()
        stage = self.root / "boot"
        stage.mkdir()
        result = INSTALL["stage_inputs"](frame(self.approved, DAEMON, approved_helper), stage,
                                         pin(self.approved), pin(DAEMON), pin(approved_helper))
        self.assertEqual(result, (stage / INSTALL["AGENT"]).read_bytes())
        self.assertEqual((stage / INSTALL["CONNECT"]).read_bytes(), approved_helper)
        mismatch = self.root / "wrong-helper"
        mismatch.mkdir()
        with self.assertRaisesRegex(ValueError, "identifier and hardened runtime"):
            INSTALL["stage_inputs"](frame(self.approved, DAEMON, self.approved), mismatch,
                                     pin(self.approved), pin(DAEMON), pin(self.approved))

    def test_boot_service_publication_preserves_an_incumbent(self):
        publish = INSTALL["publish_boot_service"]
        directory = self.root / "LaunchDaemons"
        directory.mkdir()
        target = directory / INSTALL["AGENT"]
        target.write_bytes(b"incumbent service")
        with patch.dict(publish.__globals__, {"DAEMONS": directory}):
            with self.assertRaisesRegex(ValueError, "exclusive installation publication failed"):
                publish(DAEMON)
            self.assertEqual(target.read_bytes(), b"incumbent service")
            target.unlink()
            publish(DAEMON)
        self.assertEqual(target.read_bytes(), DAEMON)
        self.assertEqual(target.stat().st_mode & 0o777, 0o644)
        self.assertEqual(list(directory.iterdir()), [target])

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
