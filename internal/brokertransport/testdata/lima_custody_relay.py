"""Exercise the real broker relay against a disposable Lima guest and synthetic host socket."""
import hashlib
import json
import os
from pathlib import Path
import runpy
import secrets
import shlex
import stat
import subprocess
import sys
import tempfile
import time


RELAY = Path(__file__).resolve().parents[3] / "scripts" / "broker-worker-relay.py"
# Run with an isolated module name so the production CLI cannot be invoked.
namespace = runpy.run_path(str(RELAY))
Builder = namespace["Builder"]
relay = namespace["relay"]
relay_module = relay.__wrapped__.__globals__

GUEST_CLIENT = r"""
import base64
import http.client
import json
import socket
import sys

request = json.load(sys.stdin)
class Gateway(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(5)
        self.sock.connect("/run/factory-gateway-fixture/gateway.sock")

connection = Gateway("fixture.invalid", timeout=5)
try:
    connection.request("POST", "/v1/responses", base64.b64decode(request["body"], validate=True),
                       {"Content-Type": "application/json", "Authorization": request["authorization"]})
    response = connection.getresponse()
    data = response.read(2**20)
    print(json.dumps({"status": response.status, "headers": response.getheaders(),
                      "body": base64.b64encode(data).decode("ascii")}, separators=(",", ":")))
finally:
    connection.close()
"""


def run(command, *, data=b"", env=None):
    return subprocess.run(command, input=data, env=env, capture_output=True, check=True, timeout=12).stdout


def verify_fixture_socket(host):
    info, parent = host.lstat(), host.parent.lstat()
    if not stat.S_ISSOCK(info.st_mode) or info.st_uid != os.geteuid() or parent.st_uid != os.geteuid() or parent.st_mode & 0o077:
        raise ValueError("unexpected fixture socket or directory")

def main():
    lima, host = (Path(value).resolve(strict=True) for value in sys.argv[1:])
    if lima.parent.parent != Path("/private/tmp") or not lima.parent.name.startswith("nwaf-custody-vm."):
        raise ValueError("start a new disposable worker lab first")
    if host.parent.parent != Path("/private/tmp") or not host.parent.name.startswith("factory-custody-socket-"):
        raise ValueError("use the fixture's private Unix socket")
    verify_fixture_socket(host)
    ssh = ["/usr/bin/ssh", "-F", str(lima / "factory-f03" / "ssh.config"), "lima-factory-f03"]
    proof = run(ssh + ["""set -e
id -un
cat /proc/sys/kernel/random/boot_id
sudo -n cat /etc/ssh/ssh_host_ed25519_key.pub
test ! -e /run/factory-gateway-fixture
test "$(findmnt -rn -T /run -o TARGET,FSTYPE)" = "/run tmpfs"
test "$(wc -l </proc/swaps)" = 1
"""]).decode("ascii").splitlines()
    config = run(ssh[:3] + ["-G", ssh[3]]).decode("ascii").splitlines()
    ports = [int(line.split()[1]) for line in config if line.startswith("port ")]
    if len(proof) != 3 or len(ports) != 1:
        raise ValueError("unexpected disposable SSH identity")
    private = lima / "_config" / "user"
    public = run(["/usr/bin/ssh-keygen", "-y", "-f", str(private)]).decode("ascii")
    identity = {"schema_version": 1, "runner_id": "factory-f03",
                "boot_id": proof[1], "ssh_port": ports[0], "ssh_user": proof[0],
                "ssh_host_key": " ".join(proof[2].split()[:2]), "ssh_client_key": " ".join(public.split()[:2])}
    with tempfile.TemporaryDirectory(prefix="fixture-agent-", dir="/private/tmp") as folder:
        agent = Path(folder) / "agent"
        process = subprocess.Popen(["/usr/bin/ssh-agent", "-D", "-a", str(agent)], stdout=subprocess.DEVNULL,
                                   stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL)
        try:
            deadline = time.monotonic() + 4
            while not agent.exists():
                if process.poll() is not None or time.monotonic() >= deadline:
                    raise ValueError("disposable SSH agent did not start")
                time.sleep(.02)
            run(["/usr/bin/ssh-add", str(private)], env={"SSH_AUTH_SOCK": str(agent), "PATH": "/usr/bin:/bin"})
            pin = Path(folder) / "enrollment.json"
            content = json.dumps(identity).encode("ascii")
            pin.write_bytes(content)
            builder = Builder(pin, hashlib.sha256(content).hexdigest(), agent)
            # Keep the original production relay code and guest lease. The host
            # test listener has a temporary path and uses the current account.
            relay_module["HOST_SOCKET"] = host
            relay_module["verify_host_socket"] = lambda: verify_fixture_socket(host)
            with builder.connection() as session:
                with relay(session, secrets.token_hex(32)):
                    session.command(remote="sudo -n -u factoryworker -- test ! -r /run/factory-gateway-fixture/gateway.sock")
                    command = ["/usr/bin/ssh", "-F", "/dev/null", "-S", str(session.control), "-o",
                               "ProxyCommand=/usr/bin/false", "-o", "BatchMode=yes", *builder.endpoint,
                               shlex.join(("/usr/bin/python3", "-I", "-B", "-c", GUEST_CLIENT))]
                    for line in sys.stdin.buffer:
                        result = run(command, data=line, env=builder.env)
                        sys.stdout.buffer.write(result)
                        sys.stdout.buffer.flush()
        finally:
            process.terminate()
            process.wait(timeout=6)
    # The real relay retires its lease and socket. Remove only its empty dir.
    run(ssh + ["sudo -n rmdir /run/factory-gateway-fixture"])


if __name__ == "__main__":
    # Error details may contain fixture transport data. Retain no command I/O.
    try:
        main()
    except subprocess.CalledProcessError as error:
        raise SystemExit(f"disposable relay command {Path(error.cmd[0]).name} exited {error.returncode}") from None
    except ValueError as error:
        raise SystemExit(f"disposable relay refused: {error}") from None
    except (OSError, subprocess.SubprocessError):
        raise SystemExit("disposable Lima broker relay unavailable") from None
