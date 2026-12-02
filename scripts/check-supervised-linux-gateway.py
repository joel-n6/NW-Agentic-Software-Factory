"""Trusted setup for the disposable, Linux-only gateway compartment."""
from contextlib import ExitStack, contextmanager
import hashlib
from io import BytesIO
import json
from pathlib import Path
import tarfile
import subprocess
import time

ROOT = "/var/lib/factory-linux-gateway-fixture"
LINUX_SHA256 = "a797d8d74f7536ba93b3622208e4e868f792f35999c9e1fa7ca4af09fab91e42"


class Compartment:
    def __init__(self, guest, script, seals, routed):
        self.guest = guest
        self.script = script
        self.seals = seals
        self.routed = routed

    def verify(self):
        for name, digest in self.seals.items():
            actual = self.guest("sha256sum", f"{ROOT}/{name}").decode().split()[0]
            assert actual == digest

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
            assert result["dispatch"] == state["review_request"]["callback_id"]
            state.update(projected_bytes=result["bytes"], projected_sha256=result["sha256"],
                         provider_request_id=result["provider_request_id"], upstream_transport=result["transport"])

    def logs(self):
        return self.guest("cat", f"{ROOT}/gateway.log")

    def restart(self):
        self.guest("/bin/bash", "-s", "--", "stop-engine", data=self.script)
        self.guest("/bin/bash", "-s", "--", "start", data=self.script)
        self.verify()


@contextmanager
def supervised_linux(work, builder_guest, lima_home, binary, relay, auth_port, helper, native, events, projection,
                     custodian=None, approved=None):
    routed = custodian is not None
    if approved is not None and not routed:
        raise ValueError("an approved release requires a separate credential custodian")
    guest, gateway_home, origin_port = custodian if routed else (builder_guest, lima_home, None)
    instance = "gateway" if routed else "factory-f03"
    if routed:
        # Verify the recipient before any upstream credential is staged.
        assert builder_guest("cat", "/proc/sys/kernel/random/boot_id") != guest("cat", "/proc/sys/kernel/random/boot_id")
        guest("sh", "-c", "test ! -e /run/host-services/ssh-auth.sock && test ! -e /opt/factory/bin/codex && "
              "test ! -e /home/factoryworker && ! findmnt -rn -t virtiofs,9p,fuse.sshfs")
    with binary.open("rb") as stream:
        if hashlib.file_digest(stream, "sha256").hexdigest() != LINUX_SHA256:
            raise ValueError("use the pinned Linux arm64 Agentgateway binary")
    repo = Path(__file__).resolve().parents[1]
    script = (repo / "scripts/checked-linux-gateway.sh").read_bytes()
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
    data = BytesIO()
    with tarfile.open(fileobj=data, mode="w") as archive:
        archive.add(binary, arcname="agentgateway")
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
    uid = guest("id", "-u", root=False).decode().strip()
    assert uid.isdecimal()
    guest("test", "!", "-e", ROOT)
    guest("test", "!", "-e", "/run/netns/factory-f22-gateway")
    guest("test", "!", "-e", "/run/netns/factory-f22-peer")
    try:
        guest("ip", "link", "show", "dev", "f22ingress")
    except subprocess.CalledProcessError as error:
        assert error.returncode == 1
    else:
        raise RuntimeError("refuse an existing gateway network")
    guest("sh", "-c", "set -C; umask 077; cat > /tmp/factory-f22-transfer.tar", data=data.getvalue())
    try:
        if approved is not None:
            setup = ("setup-external", uid, approved["peer"], "443")
        else:
            setup = ("setup-routed", uid, "192.168.5.2", str(origin_port)) if routed else ("setup", uid)
        guest("/bin/bash", "-c", 'exec /bin/bash -s -- "$@" 3< /tmp/factory-f22-transfer.tar', "fixture", *setup, data=script)
        guest("rm", "-f", "/tmp/factory-f22-transfer.tar")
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
            if routed:
                builder = ["/usr/bin/ssh", "-F", str(lima_home / "factory-f03" / "ssh.config"),
                           *options, *relay_forward, "lima-factory-f03"]
                stack.enter_context(helper["local_process"](builder, work, None, None))
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                assert ssh.poll() is None
                try:
                    builder_guest("test", "-S", relay)
                    guest("test", "-S", authorizer_socket)
                    break
                except subprocess.CalledProcessError:
                    time.sleep(.1)
            else:
                raise RuntimeError("could not establish the fixed private SSH bridges")
            guest("/bin/bash", "-s", "--", "start", data=script)
            for path in (authorizer_socket, f"{ROOT}/upstream.token"):
                builder_guest("runuser", "-u", "factoryworker", "--", "test", "!", "-r", path)
            if routed:
                builder_guest("test", "!", "-e", ROOT)
            seals = {"route.yaml": hashlib.sha256(route.encode()).hexdigest(),
                     "issuer.pem": hashlib.sha256(quote_certificate.read_bytes()).hexdigest(),
                     "upstream.token": hashlib.sha256(token).hexdigest()}
            compartment = Compartment(guest, script, seals, routed)
            compartment.verify()
            try:
                yield gateway_port, compartment
            finally:
                (work / "gateway.log").write_bytes(guest("cat", f"{ROOT}/gateway.log"))
    finally:
        guest("/bin/bash", "-s", "--", "cleanup", data=script)
        guest("rm", "-f", "/tmp/factory-f22-transfer.tar")
        for path in (ROOT, "/run/netns/factory-f22-gateway", "/run/netns/factory-f22-peer"):
            guest("test", "!", "-e", path)
        if routed:
            guest("sh", "-c", "! nft list table ip factory_f22_routed >/dev/null 2>&1")
