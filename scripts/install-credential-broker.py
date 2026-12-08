"""Provision the approved broker on macOS from an unprivileged artifact stream."""
import ctypes
import hashlib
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


def check_launch_agent(raw, system_keychain=False):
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
        expected["ProgramArguments"][1] = "serve-system"
    value = plistlib.loads(raw, fmt=plistlib.FMT_XML, dict_type=UniqueKeys)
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
    verify_signature(stage / BINARY, LABEL)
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


def main(argv):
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
