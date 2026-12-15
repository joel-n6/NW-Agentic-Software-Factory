"""Provision the approved broker on macOS from an unprivileged artifact stream."""
import ctypes
import fcntl
import hashlib
import json
import os
from pathlib import Path
import plistlib
import pwd
import re
import stat
import subprocess
import sys
import tempfile

SUPPORT = Path("/Library/Application Support")
PARENT = SUPPORT / "NW Agentic Software Factory"
BASE = PARENT / "Broker"
GUARD = Path("/private/var/db/nw-agentic-factory-broker")
DAEMONS = Path("/Library/LaunchDaemons")
LABEL = "org.nwagentic.software-factory.credential-broker"
BINARY = "factory-credential-broker"
CONNECT = "factory-openai-connect"
TEAM_LABEL = LABEL + ".developer-id"
TEAM_RULE = (f'identifier "{TEAM_LABEL}" and anchor apple generic and '
             'certificate 1[field.1.2.840.113635.100.6.2.6] /* exists */ and '
             'certificate leaf[field.1.2.840.113635.100.6.1.13] /* exists */ and '
             'certificate leaf[subject.OU] = ')
CONNECT_LABEL = "org.nwagentic.software-factory.openai-connect"
AGENT = LABEL + ".plist"
RENAME_EXCL = 0x4


class UniqueKeys(dict):
    def __setitem__(self, key, value):
        if key in self:
            raise ValueError("duplicate launch service property")
        super().__setitem__(key, value)


def check_ancestors(path):
    for component in reversed((path, *path.parents)):
        info = component.lstat()
        listing = subprocess.check_output(["/bin/ls", "-lde", str(component)]).splitlines()[1:]
        if (not stat.S_ISDIR(info.st_mode) or info.st_uid != 0 or info.st_mode & 0o022
                or any(not re.fullmatch(rb"\s*\d+: (?:user|group):[^ \t]+ deny [a-z_,]+", row)
                       for row in listing)):
            raise ValueError("unsafe installation directory ownership or ACL")


def stage_artifact(stream, path, pin, limit):
    header = stream.readline(16)
    if not re.fullmatch(rb"[1-9][0-9]{0,8}\n", header) or not re.fullmatch(r"[a-f0-9]{64}", pin):
        raise ValueError("invalid artifact length or approved digest")
    length = int(header)
    if length > limit:
        raise ValueError("artifact exceeds installation limit")
    data = stream.read(length)
    with path.open("xb") as out:
        out.write(data)
        out.flush()
        os.fsync(out.fileno())
    digest = hashlib.sha256()
    with path.open("rb") as copied:
        for chunk in iter(lambda: copied.read(1024 * 1024), b""):
            digest.update(chunk)
    if len(data) != length or digest.hexdigest() != pin:
        raise ValueError("protected staging copy differs from the approved digest")
    subprocess.run(["/bin/chmod", "-N", str(path)], check=True)
    return data


def check_launch_agent(raw, system_keychain=False, *, legacy=False):
    if not raw.startswith(b'<?xml version="1.0" encoding="UTF-8"?>'):
        raise ValueError("launch service must use UTF-8 XML")
    try:
        raw.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise ValueError("launch service must use UTF-8 XML") from exc
    expected = {"Label": LABEL, "ProgramArguments": [str(BASE / BINARY), "serve"],
                "RunAtLoad": True, "KeepAlive": {"SuccessfulExit": False}, "ThrottleInterval": 30}
    if system_keychain:
        expected["UserName"] = "nwfactorybroker"
        if not legacy:
            expected["ProgramArguments"][1] = "serve-system"
    value = plistlib.loads(raw, fmt=plistlib.FMT_XML, dict_type=UniqueKeys)
    if legacy and system_keychain and isinstance(value, dict) and value.get("ProgramArguments") == [str(BASE / BINARY), "serve-system"]:
        # An incumbent may already use the System-only command but still
        # carry device-based pins. New installations always require it.
        expected["ProgramArguments"][1] = "serve-system"
    if plistlib.dumps(value) != plistlib.dumps(expected):
        raise ValueError("launch service differs from the approved service definition")
    if sys.platform == "darwin":
        parsed = subprocess.run(["/usr/bin/plutil", "-lint", "-"], input=raw,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                env={"PATH": "/usr/bin:/bin", "HOME": "/var/empty", "LC_ALL": "C"},
                                timeout=5)
        if parsed.returncode != 0:
            raise ValueError("macOS rejected the approved launch service")


def stage_inputs(stream, stage, binary_pin, agent_pin, helper_pin=None):
    stage_artifact(stream, stage / BINARY, binary_pin, 80 * 1024 * 1024)
    manifest = stage_artifact(stream, stage / AGENT, agent_pin, 4096)
    if helper_pin is not None:
        stage_artifact(stream, stage / CONNECT, helper_pin, 8 * 1024 * 1024)
    if stream.read(1):
        raise ValueError("unexpected bytes after staged artifacts")
    check_launch_agent(manifest, helper_pin is not None)
    broker_requirement(stage / BINARY)
    if helper_pin is not None:
        verify_signature(stage / CONNECT, CONNECT_LABEL)
    return manifest


def verify_signature(path, identifier):
    executable = str(path)
    subprocess.run(["/usr/bin/codesign", "--verify", "--strict", "--all-architectures", executable], check=True)
    signature = subprocess.run(["/usr/bin/codesign", "-d", "--verbose=4", executable],
                               capture_output=True, check=True).stderr
    match = re.search(rb"\bflags=0x([0-9a-f]+)\(", signature)
    if ("Identifier=" + identifier).encode() not in signature.splitlines() or not match or not int(match[1], 16) & 0x10000:
        raise ValueError("staged executable needs the factory broker identifier and hardened runtime")


def broker_requirement(path):
    result = subprocess.run(["/usr/bin/codesign", "-d", "-r-", str(path)],
                            capture_output=True, check=True, timeout=10)
    # codesign prefixes an implicit designated requirement with "# ".
    rows = [line.removeprefix(b"# ") for line in result.stdout.splitlines()]
    rules = [line for line in rows if line.startswith(b"designated => ")]
    if len(rules) != 1 or not rules[0].removeprefix(b"designated => ").strip():
        raise ValueError("cannot establish the broker signing requirement")
    rule = rules[0]
    prefix = ("designated => " + TEAM_RULE).encode()
    if rule.startswith(prefix):
        # codesign can quote the OU, particularly for digit-leading IDs.
        team = rule[len(prefix):]
        if team.startswith(b'"') and team.endswith(b'"'):
            team = team[1:-1]
        if not re.fullmatch(rb"[A-Z0-9]{10}", team):
            raise ValueError("invalid Developer ID team")
        rule = prefix + team
        verify_signature(path, TEAM_LABEL)
        requirement = TEAM_RULE.replace("/* exists */", "exists") + '"' + team.decode() + '"'
        subprocess.run(["/usr/bin/codesign", "--verify", "--strict", "-R=" + requirement, str(path)],
                       check=True, timeout=10)
    else:
        verify_signature(path, LABEL)
    return rule


def check_transition(current, candidate, direction, team):
    if direction not in ("adopt", "rollback") or not re.fullmatch("[A-Z0-9]{10}", team):
        raise ValueError("supply adopt or rollback and the approved Developer ID team")
    legacy, signed = (current, candidate) if direction == "adopt" else (candidate, current)
    if not re.fullmatch(rb'designated => cdhash H"[0-9a-fA-F]+"', broker_requirement(legacy)):
        raise ValueError("expected an exact-build broker")
    if broker_requirement(signed) != ("designated => " + TEAM_RULE + team).encode():
        raise ValueError("expected the approved Developer ID broker and team")


def check_continuity(current, candidate):
    if broker_requirement(current) != broker_requirement(candidate):
        raise ValueError("broker signing requirement changed; retain the current broker and Keychain item")


def publish(source, target):
    libc = ctypes.CDLL("/usr/lib/libSystem.B.dylib", use_errno=True)
    rename = libc.renamex_np
    rename.argtypes = [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_uint]
    rename.restype = ctypes.c_int
    if rename(os.fsencode(source), os.fsencode(target), RENAME_EXCL):
        raise ValueError("exclusive installation publication failed")
    fd = os.open(target.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def private_directory(path, uid, gid, mode):
    path.mkdir(mode=0o700)
    subprocess.run(["/bin/chmod", "-N", str(path)], check=True)
    os.chown(path, uid, gid)
    path.chmod(mode)


def controller_uid(login, broker_uid):
    uid = pwd.getpwnam(login).pw_uid
    if not 0 < uid <= 0xFFFFFFFF or uid == broker_uid:
        raise ValueError("select one non-root controller account distinct from the broker")
    return uid


def write_install_file(path, data, mode):
    with path.open("xb") as out:
        out.write(data)
        out.flush()
        os.fchmod(out.fileno(), mode)
        os.fsync(out.fileno())


def publish_boot_service(manifest):
    with tempfile.TemporaryDirectory(prefix=".factory-broker-", dir=DAEMONS) as scratch:
        subprocess.run(["/bin/chmod", "-N", scratch], check=True)
        staged = Path(scratch) / AGENT
        write_install_file(staged, manifest, 0o644)
        publish(staged, DAEMONS / AGENT)


def stopped_service():
    disabled = subprocess.check_output(["/bin/launchctl", "print-disabled", "system"], timeout=5)
    if not re.search(rb'(?m)^\s*"' + re.escape(LABEL.encode()) + rb'"\s*=>\s*disabled\s*$', disabled):
        raise ValueError("disable the broker before upgrading")
    status = subprocess.run(["/bin/launchctl", "print", "system/" + LABEL], capture_output=True, timeout=5)
    if status.returncode == 0 or b"Could not find service" not in status.stderr:
        raise ValueError("confirm the broker is unloaded before upgrading")
    if subprocess.run(["/usr/bin/pgrep", "-u", "nwfactorybroker", "-f", str(BASE / BINARY)],
                      stdout=subprocess.DEVNULL, timeout=5).returncode != 1:
        raise ValueError("stop all broker processes before upgrading")


def checked_install_file(path):
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_uid or info.st_nlink != 1 or info.st_mode & 0o022:
        raise ValueError("unexpected installation file ownership or permissions")
    return path.read_bytes()


def inspect_funding(stage, broker_uid, previous=None):
    # Only the approved, signed staging binary runs here. Give the dedicated
    # account search access to the temporary directory, never write access.
    account = pwd.getpwnam("nwfactorybroker")
    if account.pw_uid != broker_uid:
        raise ValueError("broker identity changed during upgrade")
    stage.chmod(0o711)
    try:
        data = subprocess.check_output(
            [str(stage / BINARY), *(["inspect-remount", previous] if previous else ["inspect-upgrade"])], stdin=subprocess.DEVNULL,
            user=broker_uid, group=account.pw_gid, extra_groups=[], cwd="/",
            env={"PATH": "/usr/bin:/bin"}, timeout=30)
    finally:
        stage.chmod(0o700)
    if data == b"null\n":
        return b""
    if len(data) > 4096 or not isinstance(json.loads(data), dict):
        raise ValueError("invalid funding migration proof")
    return data


def sync_installation():
    fd = os.open(BASE, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def checked_remount(data, previous, approved):
    if not data or len(data) > 4096:
        raise ValueError("missing remount proof")
    proof = json.loads(data)
    if (proof.get("previous_device") != int(previous) or
            not re.fullmatch("[a-f0-9]{64}", proof.get("checkpoint_sha256", "")) or
            not isinstance(proof.get("mapping"), dict) or not proof["mapping"]):
        raise ValueError("invalid remount proof")
    digest = hashlib.sha256(data).hexdigest()
    if approved is None:
        print("Verified offline remount plan SHA-256", digest)
        return None
    if digest != approved:
        raise ValueError("funding or directory identity differs from the approved remount plan")
    return (json.dumps(proof["mapping"], separators=(",", ":")) + "\n").encode("ascii")


def replace_offline(stage, uid, broker_uid, old_pins, remount=None, transition=None):
    if checked_install_file(BASE / "controller.uid") != f"{uid}\n".encode() or (
            checked_install_file(BASE / "keychain.mode") != b"system\n"):
        raise ValueError("controller or vault differs from the approved installation")
    for directory in (BASE / "state", GUARD, BASE / "run" / str(uid)):
        info = directory.lstat()
        if info.st_uid != broker_uid or info.st_mode != stat.S_IFDIR | 0o700:
            raise ValueError("missing or unexpected private broker directory")
    binary = BASE / BINARY
    marker = BASE / "upgrade.pending"
    replacements = [hashlib.sha256((stage / name).read_bytes()).hexdigest() for name in (BINARY, AGENT, CONNECT)]
    plan = (" ".join([str(uid), str(broker_uid), *old_pins, *replacements]) + "\n").encode("ascii")
    if remount:
        previous, approved = remount
        plan += f"remount {previous} {approved}\n".encode("ascii")
    if transition:
        direction, team = transition
        if remount or replacements[1:] != list(old_pins[1:3]) or old_pins[1] != old_pins[3]:
            raise ValueError("identity migration must preserve both launch definitions and the native prompt")
        plan += f"identity {direction} {team}\n".encode("ascii")
    resuming = os.path.lexists(marker)
    if resuming and not checked_install_file(marker).startswith(plan):
        raise ValueError("pending upgrade requires the original approved inputs")
    for path, pin in zip((binary, BASE / AGENT, BASE / CONNECT, DAEMONS / AGENT), old_pins):
        if resuming and path == binary and not os.path.lexists(path):
            continue  # Interrupted while the executable was fenced.
        data = checked_install_file(path)
        if resuming and data == (stage / path.name).read_bytes():
            continue
        if hashlib.sha256(data).hexdigest() != pin:
            raise ValueError("installed artifact differs from approved incumbent")
        if path.name == AGENT:
            check_launch_agent(data, True, legacy=True)
    if not resuming and checked_install_file(BASE / AGENT) != checked_install_file(DAEMONS / AGENT):
        raise ValueError("installed launch definitions disagree")
    if not resuming:
        # The approved marker binds both binaries. On recovery the original
        # may already be fenced, so only the exact recorded plan can resume.
        if transition:
            check_transition(binary, stage / BINARY, *transition)
        else:
            check_continuity(binary, stage / BINARY)
    stopped_service()
    mapping = BASE / "broker-directories.json"
    if remount:
        if os.path.lexists(mapping) and not resuming:
            raise ValueError("existing mapping requires the normal upgrade")
        proof = checked_remount(inspect_funding(stage, broker_uid, previous), previous, approved)
        if proof is None:
            return  # Planning never stages a marker or publishes files.
    else:
        proof = inspect_funding(stage, broker_uid)
    plan += proof
    if resuming and checked_install_file(marker) != plan:
        raise ValueError("pending upgrade requires the original funding proof")
    if os.path.lexists(mapping) and (not proof or checked_install_file(mapping) != proof):
        raise ValueError("installed funding proof differs")
    # Remove the executable first. Only restore it after both launch
    # definitions and the native prompt match the approved generation.
    if not resuming:
        write_install_file(stage / marker.name, plan, 0o400)
        os.replace(stage / marker.name, marker)
        sync_installation()
    if proof and not os.path.lexists(mapping):
        write_install_file(stage / mapping.name, proof, 0o444)
        publish(stage / mapping.name, mapping)
    if inspect_funding(stage, broker_uid) != proof:
        raise ValueError("funding changed while publishing the migration")
    if remount and checked_remount(inspect_funding(stage, broker_uid, previous), previous, approved) != proof:
        raise ValueError("remount proof changed")
    binary.unlink(missing_ok=True)
    os.replace(stage / CONNECT, BASE / CONNECT)
    with tempfile.TemporaryDirectory(prefix=".factory-upgrade-", dir=DAEMONS) as scratch:
        subprocess.run(["/bin/chmod", "-N", scratch], check=True)
        launch = Path(scratch) / AGENT
        write_install_file(launch, (stage / AGENT).read_bytes(), 0o644)
        os.replace(launch, DAEMONS / AGENT)
    os.replace(stage / AGENT, BASE / AGENT)
    stopped_service()
    os.replace(stage / BINARY, binary)
    sync_installation()
    marker.unlink()
    sync_installation()


def upgrade_system(argv, remount=None, transition=None):
    if len(argv) != 8 or not all(re.fullmatch("[a-f0-9]{64}", pin) for pin in argv[:-1]):
        raise ValueError("supply three new and four incumbent digests and the controller login")
    account = pwd.getpwnam("nwfactorybroker")
    if account.pw_uid <= 0:
        raise ValueError("invalid broker account")
    uid = controller_uid(argv[-1], account.pw_uid)
    for directory in (BASE / "run", DAEMONS, GUARD.parent):
        check_ancestors(directory)
    os.umask(0o077)
    lock = os.open(BASE / "controller.uid", os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        with tempfile.TemporaryDirectory(prefix=".upgrade-", dir=PARENT) as scratch:
            subprocess.run(["/bin/chmod", "-N", scratch], check=True)
            stage = Path(scratch)
            stage_inputs(sys.stdin.buffer, stage, *argv[:3])
            for name in (BINARY, CONNECT, AGENT):
                (stage / name).chmod(0o644 if name == AGENT else 0o755)
            replace_offline(stage, uid, account.pw_uid, argv[3:7], remount, transition)
    finally:
        os.close(lock)


def main(argv):
    if argv[:1] in (["--check-identity"], ["--migrate-identity"]):
        if (sys.platform != "darwin" or len(argv) < 3 or argv[1] not in ("adopt", "rollback")
                or not re.fullmatch("[A-Z0-9]{10}", argv[2])):
            raise ValueError("supply adopt or rollback and the approved Developer ID team")
        if argv[0] == "--check-identity":
            if len(argv) != 4 or os.geteuid() == 0 or not Path(argv[3]).is_absolute():
                raise ValueError("check the absolute broker path as the controller")
            check_transition(BASE / BINARY, Path(argv[3]), argv[1], argv[2])
            print("Broker identity pair verified. Preserve both Keychain items and verify funding offline.")
            return
        if os.geteuid() != 0:
            raise ValueError("identity migration requires administrator approval")
        return upgrade_system(argv[3:], transition=(argv[1], argv[2]))
    if argv[:1] == ["--check-continuity"]:
        if len(argv) != 2 or sys.platform != "darwin" or os.geteuid() == 0 or not Path(argv[1]).is_absolute():
            raise ValueError("run the macOS check as the controller with an absolute broker path")
        check_continuity(BASE / BINARY, Path(argv[1]))
        print("Broker signing requirements match. Verify Keychain readiness after activation.")
        return
    if argv[:1] in (["--plan-remount"], ["--apply-remount"]) and sys.platform == "darwin" and os.geteuid() == 0:
        apply = argv[0] == "--apply-remount"
        if (len(argv) != 10 + int(apply) or not re.fullmatch("[1-9][0-9]{0,9}", argv[1]) or
                int(argv[1]) > 0xffffffff or apply and not re.fullmatch("[a-f0-9]{64}", argv[2])):
            raise ValueError("supply the documented prior device and, for application, the reviewed plan digest")
        return upgrade_system(argv[-8:], (argv[1], argv[2] if apply else None))
    if argv[:1] == ["--upgrade-system"] and sys.platform == "darwin" and os.geteuid() == 0:
        return upgrade_system(argv[1:])
    system_keychain = argv[:1] == ["--system-keychain"]
    if system_keychain:
        argv = argv[1:]
    if len(argv) != (4 if system_keychain else 3) or sys.platform != "darwin" or os.geteuid() != 0:
        raise ValueError("the verified installer needs administrator approval, artifact digests and one controller login")
    account = pwd.getpwnam("nwfactorybroker")
    if not 0 < account.pw_uid <= 0xFFFFFFFF:
        raise ValueError("broker must run as a dedicated non-root account")
    binary_pin, agent_pin, *rest = argv
    helper_pin = rest[0] if system_keychain else None
    controller_login = rest[-1]
    uid = controller_uid(controller_login, account.pw_uid)
    os.umask(0o077)

    check_ancestors(SUPPORT)
    check_ancestors(GUARD.parent)
    if system_keychain:
        check_ancestors(DAEMONS)
    if os.path.lexists(BASE) or os.path.lexists(GUARD) or os.path.lexists(DAEMONS / AGENT):
        raise ValueError("installation, spending guard or boot service already exists; preserve it and reconcile first")
    try:
        PARENT.mkdir()
    except FileExistsError:
        pass
    else:
        subprocess.run(["/bin/chmod", "-N", str(PARENT)], check=True)
        PARENT.chmod(0o755)
    check_ancestors(PARENT)

    with tempfile.TemporaryDirectory(prefix=".broker-install-", dir=PARENT) as scratch:
        stage = Path(scratch) / "Broker"
        stage.mkdir()
        subprocess.run(["/bin/chmod", "-N", scratch, str(stage)], check=True)
        manifest = stage_inputs(sys.stdin.buffer, stage, binary_pin, agent_pin, helper_pin)
        (stage / BINARY).chmod(0o755)
        (stage / AGENT).chmod(0o644)
        stage.chmod(0o755)
        private_directory(stage / "state", account.pw_uid, account.pw_gid, 0o700)
        private_directory(stage / "run", 0, 0, 0o755)
        private_directory(stage / "run" / str(uid), account.pw_uid, account.pw_gid, 0o700)
        write_install_file(stage / "controller.uid", f"{uid}\n".encode("ascii"), 0o444)
        if system_keychain:
            (stage / CONNECT).chmod(0o755)
            write_install_file(stage / "keychain.mode", b"system\n", 0o444)
        with tempfile.TemporaryDirectory(prefix=".broker-guard-", dir=GUARD.parent) as guard_stage:
            subprocess.run(["/bin/chmod", "-N", guard_stage], check=True)
            pending = Path(guard_stage) / "guard"
            private_directory(pending, account.pw_uid, account.pw_gid, 0o700)
            publish(pending, GUARD)
            publish(stage, BASE)
    if system_keychain:
        publish_boot_service(manifest)


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
