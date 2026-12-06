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


def verify_builder_runtime(guest):
    script = """
set -euo pipefail
[[ $(findmnt -rn -T /run -o TARGET,FSTYPE) = '/run tmpfs' ]]
[[ $(wc -l < /proc/swaps) = 1 ]]
for directory in /run/factory-gateway-fixture /run/credentials; do
    [[ ! -L $directory ]]
    if [[ -e $directory ]]; then
        [[ -d $directory && $(findmnt -rn -T "$directory" -o FSTYPE) = tmpfs ]]
    fi
done
printf 'builder-credential-storage=tmpfs\n'
"""
    try:
        result = guest("/bin/bash", "-c", script, "factory-worker-credential")
    except subprocess.CalledProcessError:
        raise ValueError("builder credential storage requires tmpfs and inactive guest swap") from None
    require(result == b"builder-credential-storage=tmpfs\n", "builder credential storage was not verified")


def approved_trace(raw, release, credential):
    """Keep the few typed fields that terminal correlation uses."""
    sanitized = []
    secret = credential.strip()
    for line in raw.splitlines():
        try:
            row = json.loads(line)
        except (ValueError, RecursionError):
            continue
        if not isinstance(row, dict):
            continue
        dispatch = row.get("factory.dispatch_id")
        request = row.get("factory.provider_request_id")
        if (not isinstance(dispatch, str) or not re.fullmatch(r"[0-9a-f]{64}", dispatch)
                or not isinstance(request, str) or not re.fullmatch(r"req_[A-Za-z0-9_-]{1,120}", request)
                or row.get("gen_ai.request.model") != release["model"]
                or row.get("gen_ai.response.model") != release["observed_model"]):
            continue
        record = {"factory.dispatch_id": dispatch, "factory.provider_request_id": request,
                  "gen_ai.request.model": release["model"], "gen_ai.response.model": release["observed_model"]}
        for field in ("gen_ai.usage.input_tokens", "gen_ai.usage.output_tokens"):
            value = row.get(field)
            if type(value) is int and 0 <= value < 2**31:
                record[field] = value
        serialized = json.dumps(record, separators=(",", ":")).encode() + b"\n"
        if secret and secret in serialized:
            continue
        sanitized.append(serialized)
    return b"".join(sanitized)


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
                     custodian=None, approved=None, lease_expiry=None, approved_assets=None):
    routed = custodian is not None
    if approved is not None:
        require(routed, "an approved release requires a separate credential custodian")
        require(type(lease_expiry) is int, "an approved release requires its absolute expiry")
    if lease_expiry is None:
        lease_expiry = int(time.time()) + 300
    require(type(lease_expiry) is int and 0 < lease_expiry - int(time.time()) <= 600,
            "guest lease must end within the next ten minutes")
    if approved is not None:
        verify_builder_runtime(builder_guest)
        expected = {"route.yaml": approved["host_route_sha256"], "issuer.pem": approved["tls_peer_policy_sha256"],
                    "upstream.token": approved["upstream_credential_sha256"]}
        require(isinstance(approved_assets, dict) and approved_assets.keys() == expected.keys(),
                "approved gateway requires one snapshot of each pinned file")
        assets = approved_assets.copy()
        require(all(isinstance(value, bytes) and hashlib.sha256(value).hexdigest() == expected[name]
                    for name, value in assets.items()), "approved gateway snapshots differ from their pins")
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
    if approved is None:
        route = helper["render_gateway"]({"GATEWAY_PORT": 18191}, backend, authorizer_socket,
            model=native["MODEL"], management=False, correlation=True,
            upstream_peer=(f"{ROOT}/issuer.pem", helper["TLS_HOSTNAME"]), text_only=True,
            output_tokens=native["PROVIDER_OUTPUT_LIMIT"], public_prompt=native["CLAMP_PROMPT"],
            credential_file=f"{ROOT}/upstream.token", host_header=helper["TLS_HOSTNAME"])
        route = route.replace("bindAddress: 127.0.0.1", "bindAddress: 198.18.101.2")
        (work / "route.yaml").write_text(route)
        (work / "route.yaml").chmod(0o400)
        certificate = work / "issuer.pem"
        certificate.chmod(0o400)
        assets = {"route.yaml": route.encode(), "issuer.pem": certificate.read_bytes(),
                  "upstream.token": b"dummy-upstream-only\n"}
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
        if not routed:
            archive.add(repo / "scripts/checked-linux-origin.py", arcname="origin.py")
            for name in ("server.pem", "server.key"):
                archive.add(peer / name, arcname=name)
        entries = list(assets.items())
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
    seals = {name: hashlib.sha256(value).hexdigest() for name, value in assets.items()}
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
                logs = compartment.logs()
                if approved is not None:
                    trace = approved_trace(logs, approved, assets["upstream.token"])
                    with (work / "gateway.log").open("xb") as output:
                        output.write(trace)
                else:
                    (work / "gateway.log").write_bytes(logs)
    finally:
        data.close()
        # The guest checks this activation's receipt before any mutation.
        # Refused and overlapping attempts never clean up another owner.
        guest_command("cleanup")
