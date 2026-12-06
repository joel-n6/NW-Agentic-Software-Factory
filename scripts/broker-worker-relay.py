"""Stage one-launch bearers and connect a disposable builder to the local broker."""
import argparse
from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import pwd
import re
import runpy
import secrets
import shlex
import signal
import socket
import stat
import subprocess
import tempfile
import time


LINUX = runpy.run_path(str(Path(__file__).with_name("check-supervised-linux-gateway.py")))
HOST_SOCKET = Path("/Library/Application Support/NW Agentic Software Factory/Broker/run/gateway.sock")
BRIDGE = "/run/factory-gateway-fixture"
GUEST_SOCKET = BRIDGE + "/gateway.sock"
INSTANCE = "factory-f03"
TOKEN_NAME = re.compile(r"factory-[a-f0-9]{64}\.service\.token")
DIGEST = re.compile(r"[a-f0-9]{64}")
SOCKET_SEAL = re.compile(rb"[0-9]+:[0-9]+\n")

# The trusted builder control connection runs this small helper as root. Raw
# token bytes are generated here and never leave the guest.
GUEST = r"""
import hashlib
import os
import pwd
import re
import secrets
import stat
import sys

BRIDGE = "/run/factory-gateway-fixture"
MARKER = ".broker-relay"
TOKEN_NAME = re.compile(r"factory-[a-f0-9]{64}\.service\.token")
TOKEN = re.compile(rb"[A-Za-z0-9_-]{43}\n")
operation, argument = sys.argv[1:]
uid = int(os.environ["SUDO_UID"])
if os.getuid() != 0 or uid <= 0 or uid == pwd.getpwnam("factoryworker").pw_uid:
    raise SystemExit("invalid builder control identity")
if operation in ("stage", "retire") and TOKEN_NAME.fullmatch(argument) is None:
    raise SystemExit("invalid worker unit token filename")
if operation in ("stage", "claim"):
    try:
        os.mkdir(BRIDGE, 0o700)
    except FileExistsError:
        pass
    else:
        fd = os.open(BRIDGE, os.O_RDONLY | os.O_NOFOLLOW | os.O_DIRECTORY)
        try:
            os.fchown(fd, uid, -1)
        finally:
            os.close(fd)
try:
    bridge = os.open(BRIDGE, os.O_RDONLY | os.O_NOFOLLOW | os.O_DIRECTORY)
except FileNotFoundError:
    if operation == "retire":
        raise SystemExit(0)
    raise
info = os.fstat(bridge)
if info.st_uid != uid or stat.S_IMODE(info.st_mode) != 0o700:
    raise SystemExit("unexpected builder relay directory owner or permissions")


def token_pin():
    with os.fdopen(os.open(argument, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=bridge), "rb") as stream:
        info = os.fstat(stream.fileno())
        if (not stat.S_ISREG(info.st_mode) or info.st_uid != 0 or info.st_gid != 0
                or stat.S_IMODE(info.st_mode) != 0o400 or info.st_size != 44 or info.st_nlink != 1
                or info.st_dev != os.fstat(bridge).st_dev):
            raise SystemExit("existing worker token has unexpected metadata")
        data = stream.read(45)
        if not TOKEN.fullmatch(data):
            raise SystemExit("existing worker token has unexpected format")
        return hashlib.sha256(data[:-1]).hexdigest(), (info.st_dev, info.st_ino)


def seal():
    info = os.stat("gateway.sock", dir_fd=bridge, follow_symlinks=False)
    if not stat.S_ISSOCK(info.st_mode) or info.st_uid != uid or stat.S_IMODE(info.st_mode) != 0o600:
        raise SystemExit("unexpected builder relay socket owner or permissions")
    return f"{info.st_dev}:{info.st_ino}"


def lease():
    with os.fdopen(os.open(MARKER, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=bridge), "r") as stream:
        info = os.fstat(stream.fileno())
        if (not stat.S_ISREG(info.st_mode) or info.st_uid != 0 or info.st_gid != 0
                or stat.S_IMODE(info.st_mode) != 0o400 or info.st_size != 64 or info.st_nlink != 1):
            raise SystemExit("unexpected builder relay lease")
        return stream.read(65)


try:
    if operation == "stage":
        try:
            pin, _ = token_pin()
        except FileNotFoundError:
            # Stage the complete token on the verified tmpfs before publishing
            # its name. linkat either creates this unit's token or leaves the
            # prior valid token untouched.
            with os.fdopen(os.open(".", os.O_WRONLY | os.O_TMPFILE, 0o400, dir_fd=bridge), "wb") as stream:
                token = secrets.token_urlsafe(32).encode()
                stream.write(token + b"\n")
                stream.flush()
                os.fchown(stream.fileno(), 0, 0)
                os.fchmod(stream.fileno(), 0o400)
                try:
                    os.link(f"/proc/self/fd/{stream.fileno()}", argument,
                            src_dir_fd=bridge, dst_dir_fd=bridge, follow_symlinks=True)
                except FileExistsError:
                    pass
            pin, _ = token_pin()
        print(pin)
    elif operation == "retire":
        try:
            _, identity = token_pin()
        except FileNotFoundError:
            raise SystemExit(0)
        current = os.stat(argument, dir_fd=bridge, follow_symlinks=False)
        if identity != (current.st_dev, current.st_ino):
            raise SystemExit("worker token changed during retirement")
        os.unlink(argument, dir_fd=bridge)
    elif operation == "claim":
        if re.fullmatch(r"[a-f0-9]{64}", argument) is None or os.path.lexists(BRIDGE + "/gateway.sock"):
            raise SystemExit("builder relay has an existing socket")
        with os.fdopen(os.open(MARKER, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW,
                              0o400, dir_fd=bridge), "w") as stream:
            os.fchown(stream.fileno(), 0, 0)
            os.fchmod(stream.fileno(), 0o400)
            stream.write(argument)
    elif operation == "ready":
        if lease() != argument:
            raise SystemExit("builder relay lease differs")
        print(seal())
    elif operation == "release":
        expected, previous = argument.split("/")
        if lease() != expected:
            raise SystemExit("builder relay lease differs")
        if previous:
            try:
                current = seal()
            except FileNotFoundError:
                pass
            else:
                if current != previous:
                    raise SystemExit("builder relay socket changed during shutdown")
                os.unlink("gateway.sock", dir_fd=bridge)
        os.unlink(MARKER, dir_fd=bridge)
    else:
        raise SystemExit("unknown builder operation")
finally:
    os.close(bridge)
"""


def check(condition, message):
    if not condition:
        raise ValueError(message)


class Builder:
    def __init__(self, lima, digest, home):
        check(lima.is_absolute() and lima.resolve() == lima and lima.is_file() and os.access(lima, os.X_OK),
              "use the canonical Lima executable")
        with lima.open("rb") as stream:
            check(DIGEST.fullmatch(digest) and hashlib.file_digest(stream, "sha256").hexdigest() == digest,
                  "Lima executable differs from its independent pin")
        check(home.is_absolute() and home.resolve() == home and home.is_dir()
              and str(home).startswith(("/private/tmp/", "/private/var/folders/")),
              "use the canonical disposable builder home")
        info = home.stat()
        check(info.st_uid == os.getuid() and stat.S_IMODE(info.st_mode) == 0o700, "builder home must be owner-only")
        self.lima, self.home = lima, home
        self.env = {"HOME": str(Path.home()), "LIMA_HOME": str(home), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin"}
        check(self.run((self.lima, "--version")) == b"limactl version 2.2.1\n", "unexpected Lima release")

    def run(self, command):
        return subprocess.run(command, env=self.env, stdin=subprocess.DEVNULL, capture_output=True,
                              timeout=8, check=True).stdout

    def guest(self, *command):
        return self.run((self.lima, "--tty=false", "shell", "--workdir", "/tmp", INSTANCE, "sudo", "-n", *command))

    def action(self, operation, argument):
        return self.guest("/usr/bin/python3", "-I", "-c", GUEST, operation, argument)

    @contextmanager
    def forward(self):
        config = self.home / INSTANCE / "ssh.config"
        info = config.lstat()
        check(stat.S_ISREG(info.st_mode) and info.st_uid == os.getuid() and not info.st_mode & 0o022,
              "use the Lima-generated builder SSH configuration")
        endpoint = {}
        for line in config.read_text().splitlines():
            parts = shlex.split(line, comments=True)
            if parts and parts[0].lower() in {"host", "hostname", "user", "port", "identityfile"}:
                field, *values = parts
                name = field.lower()
                check(len(values) == 1 and name not in endpoint, "ambiguous Lima SSH endpoint")
                endpoint[name] = values[0]
        identity = self.home / "_config/user"
        identity_info = identity.lstat()
        check(endpoint.get("host") == "lima-" + INSTANCE and endpoint.get("hostname") == "127.0.0.1"
              and endpoint.get("identityfile") == str(identity) and stat.S_ISREG(identity_info.st_mode)
              and identity_info.st_uid == os.getuid() and not identity_info.st_mode & 0o077,
              "Lima SSH endpoint differs from the expected local builder")
        user, port = endpoint.get("user", ""), endpoint.get("port", "")
        check(re.fullmatch(r"[A-Za-z_][A-Za-z0-9_-]{0,31}", user)
              and re.fullmatch(r"[1-9][0-9]{0,4}", port) and int(port) <= 65535,
              "invalid Lima SSH user or port")
        # The measured Lima control connection bootstraps this public host key.
        # The forwarding client uses only the reviewed parameters above.
        host_key = self.guest("/usr/bin/cat", "/etc/ssh/ssh_host_ed25519_key.pub").split()
        check(len(host_key) >= 2 and host_key[0] == b"ssh-ed25519"
              and re.fullmatch(rb"[A-Za-z0-9+/]{68}=?", host_key[1]),
              "unexpected Lima builder SSH host key format")
        with tempfile.TemporaryDirectory(prefix="factory-relay-host-key-", dir="/private/tmp") as directory:
            known = Path(directory) / "known_hosts"
            known.write_bytes(b"factory-builder " + b" ".join(host_key[:2]) + b"\n")
            yield ["/usr/bin/ssh", "-F", "/dev/null", "-i", str(identity), "-p", port, "-l", user,
                   "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "ControlMaster=no",
                   "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=yes", "-o", "StreamLocalBindUnlink=no",
                   "-o", "ConnectTimeout=5", "-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlias=factory-builder",
                   "-o", f"UserKnownHostsFile={known}", "-o", "GlobalKnownHostsFile=/dev/null",
                   "-NT", "-R", f"{GUEST_SOCKET}:{HOST_SOCKET}", "127.0.0.1"]


def verify_host_socket():
    broker_uid = pwd.getpwnam("nwfactorybroker").pw_uid
    runtime = HOST_SOCKET.parent.lstat()
    check(stat.S_ISDIR(runtime.st_mode) and runtime.st_uid == broker_uid and stat.S_IMODE(runtime.st_mode) == 0o711,
          "local broker runtime directory does not match the service account")
    for parent in HOST_SOCKET.parents[1:]:
        info = parent.lstat()
        check(stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o022,
              "local broker install ancestors must be protected by root")
    info = HOST_SOCKET.lstat()
    check(stat.S_ISSOCK(info.st_mode) and info.st_uid == broker_uid and stat.S_IMODE(info.st_mode) == 0o666,
          "the factory broker must be listening at its fixed socket")
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as probe:
        probe.settimeout(3)
        probe.connect(str(HOST_SOCKET))


@contextmanager
def relay(builder, lease):
    verify_host_socket()
    with builder.forward() as command:
        builder.action("claim", lease)
        process, ready = None, b""
        try:
            process = subprocess.Popen(command, env=builder.env, stdin=subprocess.DEVNULL,
                                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            deadline = time.monotonic() + 12
            while time.monotonic() < deadline:
                check(process.poll() is None, "builder SSH relay stopped before readiness")
                try:
                    ready = builder.action("ready", lease)
                except subprocess.CalledProcessError:
                    time.sleep(0.1)
                    continue
                check(SOCKET_SEAL.fullmatch(ready), "invalid builder socket seal")
                break
            else:
                raise ValueError("builder SSH relay did not become ready")
            yield process
        finally:
            if process is not None and process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
            builder.action("release", lease + "/" + (ready.strip().decode() if SOCKET_SEAL.fullmatch(ready) else ""))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--lima", type=Path, required=True)
    parser.add_argument("--lima-sha256", required=True)
    parser.add_argument("--builder-home", type=Path, required=True)
    commands = parser.add_subparsers(dest="command", required=True)
    for name in ("stage", "retire"):
        commands.add_parser(name).add_argument("unit_token")
    commands.add_parser("relay")
    args = parser.parse_args()
    if args.command in ("stage", "retire"):
        check(TOKEN_NAME.fullmatch(args.unit_token), "use the exact factory-<64 hex>.service.token filename")
    builder = Builder(args.lima, args.lima_sha256, args.builder_home)
    LINUX["verify_builder_runtime"](builder.guest)
    if args.command == "relay":
        with relay(builder, secrets.token_hex(32)) as process:
            print(f"builder relay ready at {GUEST_SOCKET}", flush=True)
            if process.wait() != 0:
                raise ValueError("builder SSH relay exited")
    else:
        result = builder.action(args.command, args.unit_token)
        if args.command == "stage":
            pin = result.decode().strip()
            check(DIGEST.fullmatch(pin), "invalid worker token pin returned by the builder")
            print(pin)


def stop(_number, _frame):
    raise KeyboardInterrupt


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, stop)
    try:
        main()
    except KeyboardInterrupt:
        raise SystemExit(130) from None
    except (OSError, KeyError, ValueError, subprocess.SubprocessError):
        # Do not echo guest exception details, argv or returned data.
        raise SystemExit("broker relay operation failed; verify the local broker, builder runtime and relay state") from None
