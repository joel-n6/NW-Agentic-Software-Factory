"""Stage one-launch bearers and connect a disposable builder to the local broker."""
import argparse
from contextlib import contextmanager
import grp
import hashlib
import json
import os
from pathlib import Path
import pwd
import re
import secrets
import shlex
import signal
import socket
import stat
import subprocess
import tempfile
import time


HOST_SOCKET = Path("/Library/Application Support/NW Agentic Software Factory/Broker/run/gateway.sock")
BROKER = HOST_SOCKET.parent.parent / "factory-credential-broker"
BRIDGE = "/run/factory-gateway-fixture"
GUEST_SOCKET = BRIDGE + "/gateway.sock"
UNIT = re.compile(r"factory-[a-f0-9]{64}\.service")
DIGEST = re.compile(r"[a-f0-9]{64}")
SOCKET_SEAL = re.compile(rb"[0-9]+:[0-9]+\n")
BOOT = re.compile(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}")
RUNNER = re.compile(r"[a-z0-9][a-z0-9-]{0,62}")
SSH_USER = re.compile(r"[A-Za-z_][A-Za-z0-9_-]{0,31}")
SSH_PUBLIC = re.compile(r"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI[A-Za-z0-9+/]{43}")
SSH = "/usr/bin/ssh"

# The trusted builder control connection runs this small helper as root. Raw
# token bytes are generated here and never leave the guest.
GUEST = r"""
import hashlib
import os
import pwd
import re
import secrets
import stat
import subprocess
import sys

BRIDGE = "/run/factory-gateway-fixture"
MARKER = ".broker-relay"
TOKEN_NAME = re.compile(r"factory-[a-f0-9]{64}\.service\.token")
TOKEN = re.compile(rb"[A-Za-z0-9_-]{43}\n")
PIN = b"user.nwfactory.launch"
operation, argument, expected_boot, binding = sys.argv[1:]
uid = int(os.environ["SUDO_UID"])
if os.getuid() != 0 or uid <= 0 or uid == pwd.getpwnam("factoryworker").pw_uid:
    raise SystemExit("invalid builder control identity")
with open("/proc/sys/kernel/random/boot_id", encoding="ascii") as source:
    if source.read(37).strip() != expected_boot:
        raise SystemExit("builder boot differs from reviewed enrollment")
with open("/proc/swaps", encoding="ascii") as source:
    if len(source.readlines()) != 1:
        raise SystemExit("guest swap must remain inactive")
if subprocess.check_output(["/usr/bin/findmnt", "-rn", "-T", "/run", "-o", "TARGET,FSTYPE"]) != b"/run tmpfs\n":
    raise SystemExit("builder must use tmpfs for /run")
for directory in (BRIDGE, "/run/credentials"):
    if os.path.lexists(directory) and (os.path.islink(directory) or not os.path.isdir(directory) or
            subprocess.check_output(["/usr/bin/findmnt", "-rn", "-T", directory, "-o", "FSTYPE"]) != b"tmpfs\n"):
        raise SystemExit("builder credential storage must remain on tmpfs")
if operation in ("stage", "retire") and (TOKEN_NAME.fullmatch(argument) is None or
        re.fullmatch(r"[a-f0-9]{64}:[a-f0-9]{64}", binding) is None):
    raise SystemExit("invalid reviewed launch credential binding")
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
                or info.st_dev != os.fstat(bridge).st_dev or os.getxattr(stream.fileno(), PIN) != binding.encode("ascii")):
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
                os.setxattr(stream.fileno(), PIN, binding.encode("ascii"))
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


def unique_keys(pairs):
    result = dict(pairs)
    check(len(result) == len(pairs), "duplicate key in reviewed input")
    return result


def read_pinned(path, digest):
    check(DIGEST.fullmatch(digest) is not None, "expected an independently reviewed SHA-256")
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        check(stat.S_ISREG(os.fstat(stream.fileno()).st_mode), "reviewed input must be a regular file")
        data = stream.read((1 << 20) + 1)
    check(len(data) <= 1 << 20 and hashlib.sha256(data).hexdigest() == digest,
          "input differs from its independently reviewed digest")
    result = json.loads(data, object_pairs_hook=unique_keys)
    check(isinstance(result, dict), "reviewed input must be a JSON object")
    return result, data


class Builder:
    def __init__(self, enrollment, digest, agent):
        identity, _ = read_pinned(enrollment, digest)
        check(set(identity) == {"schema_version", "runner_id", "boot_id", "ssh_port", "ssh_user",
                                "ssh_host_key", "ssh_client_key"} and type(identity["schema_version"]) is int
              and identity["schema_version"] == 1, "invalid builder enrollment schema")
        for name, pattern in (("runner_id", RUNNER), ("boot_id", BOOT), ("ssh_user", SSH_USER),
                              ("ssh_host_key", SSH_PUBLIC), ("ssh_client_key", SSH_PUBLIC)):
            check(isinstance(identity[name], str) and pattern.fullmatch(identity[name]) is not None,
                  "unsupported reviewed builder identity")
        port = identity["ssh_port"]
        check(type(port) is int and 0 < port <= 65535, "invalid reviewed SSH port")
        check(agent.is_absolute() and agent.resolve() == agent and
              re.fullmatch(r"[A-Za-z0-9_./-]+", str(agent)) is not None, "use the canonical dedicated SSH agent socket")
        info = agent.lstat()
        parent = agent.parent.lstat()
        check(stat.S_ISSOCK(info.st_mode) and info.st_uid == os.getuid() and not info.st_mode & 0o077
              and stat.S_ISDIR(parent.st_mode) and parent.st_uid == os.getuid() and not parent.st_mode & 0o077,
              "use the controller-only SSH agent socket in a private directory")
        self.identity, self.digest, self.agent = identity, digest, agent
        self.env = {"HOME": str(Path.home()), "PATH": "/usr/bin:/bin"}
        self.endpoint = ("-p", str(port), "-l", identity["ssh_user"], "127.0.0.1")

    def prepared(self, request, digest):
        value, data = read_pinned(request, digest)
        if value.get("boot_id") != self.identity["boot_id"] or value.get("runner_id") != self.identity["runner_id"]:
            raise ValueError("prepared request differs from the reviewed builder identity")
        kind = value.get("kind")
        check(kind in {"codex-reviewed-responses", "codex-public-task-responses"}
              and value.get("credential_broker") is True,
              "the broker accepts only prepared Responses launches with independent cancellation enabled")
        unit = subprocess.run([BROKER, "unit"], env=self.env, input=data, capture_output=True,
                              timeout=8, check=True).stdout.decode("ascii").strip()
        check(UNIT.fullmatch(unit), "expected the exact sandboxed worker's systemd unit")
        return unit

    @contextmanager
    def connection(self):
        with tempfile.TemporaryDirectory(prefix="fbr-", dir="/private/tmp") as directory:
            path = Path(directory)
            control, known, client = (path / name for name in ("master", "known_hosts", "client.pub"))
            known.write_text("factory-builder " + self.identity["ssh_host_key"] + "\n", encoding="ascii")
            client.write_text(self.identity["ssh_client_key"] + "\n", encoding="ascii")
            command = [SSH, "-F", "/dev/null", "-M", "-S", str(control), "-i", str(client),
                       "-o", f"IdentityAgent={self.agent}", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
                       "-o", "PreferredAuthentications=publickey", "-o", "HostKeyAlgorithms=ssh-ed25519",
                       "-o", "ForwardAgent=no", "-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlias=factory-builder",
                       "-o", f"UserKnownHostsFile={known}", "-o", "GlobalKnownHostsFile=/dev/null",
                       "-o", "ConnectTimeout=5", "-NT", *self.endpoint]
            master = subprocess.Popen(command, env=self.env, stdin=subprocess.DEVNULL, start_new_session=True,
                                      stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            session = SSHSession(control, master, self)
            try:
                deadline = time.monotonic() + 6
                while time.monotonic() < deadline:
                    check(master.poll() is None, "reviewed builder SSH connection closed during authentication")
                    if control.exists():
                        session.command("-O", "check")
                        break
                    time.sleep(0.05)
                else:
                    raise ValueError("reviewed builder SSH control connection did not become ready")
                yield session
            finally:
                if master.poll() is None:
                    master.terminate()
                    try:
                        master.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        master.kill()
                        master.wait(timeout=5)


class SSHSession:
    def __init__(self, control, master, builder):
        self.control, self.master, self.builder = control, master, builder

    def command(self, *options, remote=None):
        # A client can only use the authenticated master. If the socket goes
        # away, ProxyCommand prevents a standalone fallback connection.
        command = [SSH, "-F", "/dev/null", "-S", str(self.control), "-o", "ProxyCommand=/usr/bin/false",
                   "-o", "BatchMode=yes", *options, *self.builder.endpoint]
        if remote is not None:
            command.append(remote)
        return subprocess.run(command, env=self.builder.env, stdin=subprocess.DEVNULL, capture_output=True,
                              timeout=8, check=True).stdout

    def action(self, operation, argument, binding=""):
        program = ("/usr/bin/sudo", "-n", "/usr/bin/python3", "-I", "-c", GUEST, operation, argument,
                   self.builder.identity["boot_id"], binding)
        return self.command(remote=shlex.join(program))

    def forward(self, operation):
        self.command("-O", operation, "-R", f"{GUEST_SOCKET}:{HOST_SOCKET}")


def verify_host_socket():
    broker_uid = pwd.getpwnam("nwfactorybroker").pw_uid
    client_gid = grp.getgrnam("nwfactoryclients").gr_gid
    runtime = HOST_SOCKET.parent.lstat()
    check(stat.S_ISDIR(runtime.st_mode) and runtime.st_uid == broker_uid and runtime.st_gid == client_gid
          and stat.S_IMODE(runtime.st_mode) == 0o710, "local broker runtime directory differs from the enrolled listener")
    for parent in HOST_SOCKET.parents[1:]:
        info = parent.lstat()
        check(stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o022,
              "local broker install ancestors must be protected by root")
    info = HOST_SOCKET.lstat()
    check(stat.S_ISSOCK(info.st_mode) and info.st_uid == broker_uid and info.st_gid == client_gid
          and stat.S_IMODE(info.st_mode) == 0o660, "the factory broker must be listening at its fixed socket")
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as probe:
        probe.settimeout(3)
        probe.connect(str(HOST_SOCKET))


@contextmanager
def relay(session, lease):
    verify_host_socket()
    # claim validates the enrolled guest's boot and the tmpfs-backed runtime
    # before ssh adds the relay to this same authenticated connection.
    session.action("claim", lease)
    forwarded, ready = False, b""
    try:
        session.forward("forward")
        forwarded = True
        ready = session.action("ready", lease)
        check(SOCKET_SEAL.fullmatch(ready), "invalid builder socket seal")
        yield session.master
    finally:
        try:
            if forwarded:
                session.forward("cancel")
        finally:
            session.action("release", lease + "/" + (ready.strip().decode() if SOCKET_SEAL.fullmatch(ready) else ""))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--enrollment", type=Path, required=True)
    parser.add_argument("--enrollment-sha256", required=True)
    parser.add_argument("--ssh-agent-socket", type=Path, required=True)
    commands = parser.add_subparsers(dest="command", required=True)
    for name in ("stage", "retire"):
        command = commands.add_parser(name)
        command.add_argument("--request", type=Path, required=True)
        command.add_argument("--request-sha256", required=True)
    commands.add_parser("relay")
    args = parser.parse_args()
    builder = Builder(args.enrollment, args.enrollment_sha256, args.ssh_agent_socket)
    unit, binding = "", ""
    if args.command != "relay":
        unit = builder.prepared(args.request, args.request_sha256)
        binding = args.enrollment_sha256 + ":" + args.request_sha256
    with builder.connection() as session:
        if args.command == "relay":
            with relay(session, secrets.token_hex(32)) as process:
                print(f"builder relay ready at {GUEST_SOCKET}", flush=True)
                if process.wait() != 0:
                    raise ValueError("builder SSH relay exited")
        else:
            result = session.action(args.command, unit + ".token", binding)
            if args.command == "stage":
                pin = result.decode("ascii").strip()
                check(DIGEST.fullmatch(pin), "invalid worker token pin returned by the builder")
                print(json.dumps({"schema_version": 1, "credential_sha256": pin,
                                  "builder_enrollment_sha256": args.enrollment_sha256,
                                  "prepared_request_sha256": args.request_sha256,
                                  "boot_id": builder.identity["boot_id"], "runner_id": builder.identity["runner_id"],
                                  "unit_name": unit}, sort_keys=True, separators=(",", ":")))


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
