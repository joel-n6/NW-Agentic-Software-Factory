"""Trusted setup for the disposable, Linux-only gateway compartment."""
from contextlib import ExitStack, contextmanager
import hashlib
from io import BytesIO
import json
from pathlib import Path
import tarfile
import re
import secrets
import subprocess
import time

ROOT = "/run/factory-linux-gateway-fixture"
LINUX_SHA256 = "a797d8d74f7536ba93b3622208e4e868f792f35999c9e1fa7ca4af09fab91e42"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def boot_id(guest):
    value = guest("cat", "/proc/sys/kernel/random/boot_id").decode().strip()
    require(re.fullmatch(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}", value),
            "guest did not report a valid boot identity")
    return value


def relay_uid(guest):
    uid = guest("id", "-u", root=False).decode().strip()
    require(re.fullmatch(r"[1-9][0-9]{0,9}", uid) and int(uid) < 2**32 - 1 and int(uid) != 65534,
            "relay requires a distinct unprivileged guest account")
    return uid


class Compartment:
    def __init__(self, guest, command, seals, routed, lease_expiry):
        self.guest = guest
        self.command = command
        self.seals = seals
        self.routed = routed
        self.lease_expiry = lease_expiry

    def verify(self):
        self.command("verify")
        for name, digest in self.seals.items():
            actual = self.guest("sha256sum", f"{ROOT}/{name}").decode().split()[0]
            require(actual == digest, "guest gateway seal changed")

    def case(self, mode):
        self.verify()
        if not self.routed:
            self.guest("tee", f"{ROOT}/case", data=mode.encode())

    def observe(self, state):
        if self.routed:
            return
        records = [json.loads(line) for line in self.guest("cat", f"{ROOT}/peer.jsonl").splitlines()]
        matches = [entry for entry in records if entry["mode"] == state["mode"]]
        state["received"] = len(matches)
        state["matched"] = bool(matches) and all(entry["matched"] for entry in matches)
        if len(matches) == 1:
            result = matches[0]
            require(result["dispatch"] == state["review_request"]["callback_id"], "foreign gateway dispatch evidence")
            state.update(projected_bytes=result["bytes"], projected_sha256=result["sha256"],
                         provider_request_id=result["provider_request_id"], upstream_transport=result["transport"])

    def logs(self):
        try:
            return self.command("logs")
        except subprocess.CalledProcessError as error:
            # An expired owner may have been retired before the host reads
            # its trace. The original trace remains unavailable.
            if error.returncode == 3 and time.time() >= self.lease_expiry:
                return b""
            raise

    def restart(self):
        self.command("stop-engine")
        self.command("start")
        self.verify()


@contextmanager
def supervised_linux(work, builder_guest, lima_home, binary, relay, auth_port, helper, native, events, projection,
                     custodian=None, approved=None, lease_expiry=None):
    routed = custodian is not None
    if approved is not None:
        require(routed, "an approved release requires a separate credential custodian")
        require(type(lease_expiry) is int, "an approved release requires its absolute expiry")
    if lease_expiry is None:
        lease_expiry = int(time.time()) + 300
    require(type(lease_expiry) is int and 0 < lease_expiry - int(time.time()) <= 600,
            "guest lease must end within the next ten minutes")
    guest, gateway_home, origin_port = custodian if routed else (builder_guest, lima_home, None)
    instance = "gateway" if routed else "factory-f03"
    if routed:
        # Verify the recipient before any upstream credential is staged.
        require(boot_id(builder_guest) != boot_id(guest), "builder and custodian have the same boot identity")
        for path in ("/run/host-services/ssh-auth.sock", "/opt/factory/bin/codex", "/home/factoryworker"):
            guest("test", "!", "-e", path)
            guest("test", "!", "-L", path)
        mounts = guest("findmnt", "-rn", "-o", "FSTYPE").decode().split()
        require(mounts and not set(mounts) & {"virtiofs", "9p", "fuse.sshfs"}, "custodian has a host mount")
    require(guest("findmnt", "-rn", "-T", "/run", "-o", "TARGET,FSTYPE").strip() == b"/run tmpfs",
            "guest runtime is not on the measured /run tmpfs")
    uid = relay_uid(guest)
    builder_uid = relay_uid(builder_guest)
    repo = Path(__file__).resolve().parents[1]
    script = (repo / "scripts/checked-linux-gateway.sh").read_text()
    owner = secrets.token_hex(32)

    def guest_command(operation, *args, data=b""):
        # The fixed script and public setup parameters are argv. File bytes,
        # including the bearer, travel only in the SSH stdin stream.
        return guest("/bin/bash", "-c", script, "factory-gateway", operation, owner, *args, data=data)
    peer = work / "linux-peer"
    if not routed:
        peer.mkdir(mode=0o700)
        helper["upstream_tls"](peer)
        (work / "issuer.pem").write_bytes((peer / "issuer.pem").read_bytes())
    backend = f"192.168.5.2:{origin_port}" if routed else "198.18.101.6:18443"
    authorizer_socket = f"{ROOT}/bridge/authorize.sock"
    quote_certificate = work / ("roots.pem" if approved is not None else "issuer.pem")
    if approved is not None:
        route = (work / "route.yaml").read_text()
        token = (work / "upstream.token").read_bytes()
        if (hashlib.sha256(route.encode()).hexdigest() != approved["host_route_sha256"] or
                hashlib.sha256(quote_certificate.read_bytes()).hexdigest() != approved["tls_peer_policy_sha256"] or
                hashlib.sha256(token).hexdigest() != approved["upstream_credential_sha256"]):
            raise ValueError("approved gateway files changed before staging")
    else:
        token = b"dummy-upstream-only\n"
        route = helper["render_gateway"]({"GATEWAY_PORT": 18191}, backend, authorizer_socket,
            model=native["MODEL"], management=False, correlation=True,
            upstream_peer=(f"{ROOT}/issuer.pem", helper["TLS_HOSTNAME"]), text_only=True,
            output_tokens=native["PROVIDER_OUTPUT_LIMIT"], public_prompt=native["CLAMP_PROMPT"],
            credential_file=f"{ROOT}/upstream.token", host_header=helper["TLS_HOSTNAME"])
        route = route.replace("bindAddress: 127.0.0.1", "bindAddress: 198.18.101.2")
        (work / "route.yaml").write_text(route)
        (work / "route.yaml").chmod(0o400)
        quote_certificate.chmod(0o400)
    asset_state = guest_command("asset-state").strip()
    require(asset_state in (b"missing", b"measured"), "unrecognized gateway executable state")
    with binary.open("rb") as executable:
        require(hashlib.file_digest(executable, "sha256").hexdigest() == LINUX_SHA256,
                "use the pinned Linux arm64 Agentgateway binary")
        if asset_state == b"missing":
            executable.seek(0)
            guest_command("provision-asset", data=executable.read())
    require(guest_command("asset-state").strip() == b"measured", "gateway executable is not verified")
    data = BytesIO()
    with tarfile.open(fileobj=data, mode="w") as archive:
        archive.add(quote_certificate, arcname="issuer.pem")
        if not routed:
            archive.add(repo / "scripts/checked-linux-origin.py", arcname="origin.py")
            for name in ("server.pem", "server.key"):
                archive.add(peer / name, arcname=name)
        entries = [("route.yaml", route.encode()), ("upstream.token", token)]
        if not routed:
            entries.extend((("expected.json", projection), ("peer-sse", events)))
        for name, value in entries:
            file = tarfile.TarInfo(name)
            file.mode, file.size = 0o600, len(value)
            archive.addfile(file, BytesIO(value))
    if approved is not None:
        setup = ("setup-external", uid, str(lease_expiry), approved["peer"], "443")
    else:
        setup = ("setup-routed", uid, str(lease_expiry), "192.168.5.2", str(origin_port)) if routed else (
            "setup", uid, str(lease_expiry))
    seals = {"route.yaml": hashlib.sha256(route.encode()).hexdigest(),
             "issuer.pem": hashlib.sha256(quote_certificate.read_bytes()).hexdigest(),
             "upstream.token": hashlib.sha256(token).hexdigest()}
    compartment = Compartment(guest, guest_command, seals, routed, lease_expiry)
    try:
        guest_command(*setup, data=data.getvalue())
        data.close()
        compartment.verify()
        gateway_port = approved["listen"] if approved is not None else helper["free_port"]()
        options = ["-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=yes", "-NT"]
        command = ["/usr/bin/ssh", "-F", str(gateway_home / instance / "ssh.config"), *options,
                   "-L", f"127.0.0.1:{gateway_port}:198.18.101.2:18191",
                   "-R", f"{authorizer_socket}:127.0.0.1:{auth_port}"]
        relay_forward = ["-R", f"{relay}:127.0.0.1:{gateway_port}"]
        if not routed:
            command.extend(relay_forward)
        command.append("lima-" + instance)
        with ExitStack() as stack:
            ssh = stack.enter_context(helper["local_process"](command, work, None, None))
            builder_ssh = ssh
            if routed:
                builder = ["/usr/bin/ssh", "-F", str(lima_home / "factory-f03" / "ssh.config"),
                           *options, *relay_forward, "lima-factory-f03"]
                builder_ssh = stack.enter_context(helper["local_process"](builder, work, None, None))
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                require(ssh.poll() is None and builder_ssh.poll() is None, "private SSH bridge exited before readiness")
                try:
                    worker_socket = builder_guest("stat", "-c", "%F:%u:%a", relay).decode().strip()
                    custody_socket = guest("stat", "-c", "%F:%u:%a", authorizer_socket).decode().strip()
                    require(worker_socket == f"socket:{builder_uid}:600" and custody_socket == f"socket:{uid}:600",
                            "private SSH bridges have unexpected ownership or mode")
                    break
                except subprocess.CalledProcessError:
                    time.sleep(.1)
            else:
                raise RuntimeError("could not establish the fixed private SSH bridges")
            guest_command("start")
            for path in (authorizer_socket, f"{ROOT}/upstream.token"):
                builder_guest("runuser", "-u", "factoryworker", "--", "test", "!", "-r", path)
            if routed:
                builder_guest("test", "!", "-e", ROOT)
            compartment.verify()
            try:
                yield gateway_port, compartment
            finally:
                (work / "gateway.log").write_bytes(compartment.logs())
    finally:
        data.close()
        # The guest checks this activation's receipt before any mutation.
        # Refused and overlapping attempts never clean up another owner.
        guest_command("cleanup")
