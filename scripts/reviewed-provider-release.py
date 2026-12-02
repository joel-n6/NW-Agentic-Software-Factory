"""Prepare or run the owner-approved, one-request Responses gateway transport."""
import argparse
from datetime import datetime, timezone
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import runpy
import select
import signal
import stat
import subprocess
import time

HERE = Path(__file__).resolve().parent
GATEWAY = runpy.run_path(str(HERE / "check-model-gateway.py"))
NATIVE = runpy.run_path(str(HERE.parent / "internal/adapters/lima/native.py"))
LINUX = runpy.run_path(str(HERE / "check-supervised-linux-gateway.py"))
HOST = "api.openai.com"
RELAY = "/run/factory-gateway-fixture/gateway.sock"
DIGEST = re.compile(r"[a-f0-9]{64}")
OBSERVED_MODEL = re.compile(re.escape(NATIVE["MODEL"]) + r"(?:-[0-9]{4}-[0-9]{2}-[0-9]{2})?")


def require(test, message):
    if not test:
        raise ValueError(message)


def digest(value):
    return hashlib.sha256(value).hexdigest()


def canonical(value):
    return json.dumps(value, separators=(",", ":"), sort_keys=True, ensure_ascii=False).encode()


def private_directory(path):
    path = Path(path)
    require(path.is_absolute() and path.resolve() == path and path.is_dir(), "use a canonical private directory")
    info = path.stat()
    require(info.st_uid == os.getuid() and stat.S_IMODE(info.st_mode) == 0o700, "directory must be owner-only")
    return path


def sealed_bytes(path, limit=65536):
    path = Path(path)
    private_directory(path.parent)
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_uid == os.getuid()
                and stat.S_IMODE(info.st_mode) == 0o400 and 0 < info.st_size <= limit, "file must be sealed and owner-only")
        data = stream.read(limit + 1)
        require(len(data) == info.st_size, "file changed while measuring")
        return data


def create_sealed(path, data):
    with path.open("xb") as stream:
        os.fchmod(stream.fileno(), 0o400)
        stream.write(data)


def measured_binary(path):
    path = Path(path)
    require(path.is_absolute() and path.resolve() == path and path.is_file() and os.access(path, os.X_OK),
            "binary must be an executable at its canonical absolute path")
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def public_projection():
    return {"model": NATIVE["MODEL"], "stream": True, "store": False, "service_tier": "default",
            "max_output_tokens": NATIVE["PROVIDER_OUTPUT_LIMIT"], "tools": [], "tool_choice": "none",
            "parallel_tool_calls": False, "input": [{"type": "message", "role": "user", "content": [
                {"type": "input_text", "text": NATIVE["CLAMP_PROMPT"]}]}]}


def transport(directory, peer, listen, callback):
    ip = ipaddress.IPv4Address(peer)
    require(ip.is_global and not ip.is_multicast and not ip.is_reserved, "require a reviewed global IPv4 peer")
    require(type(listen) is int and type(callback) is int and listen != callback
            and 1024 <= listen <= 65535 and 1024 <= callback <= 65535, "invalid local listener ports")
    root = LINUX["ROOT"]
    route = GATEWAY["render_gateway"]({"GATEWAY_PORT": 18191}, f"{ip}:443", f"{root}/bridge/authorize.sock", model=NATIVE["MODEL"],
        management=False, correlation=True, upstream_peer=(f"{root}/issuer.pem", HOST), text_only=True,
        output_tokens=NATIVE["PROVIDER_OUTPUT_LIMIT"], public_prompt=NATIVE["CLAMP_PROMPT"],
        credential_file=f"{root}/upstream.token", host_header=HOST)
    route = route.replace("bindAddress: 127.0.0.1", "bindAddress: 198.18.101.2")
    egress = {"mode": "linux-vz-custodian", "source": "198.18.101.2/32", "interface": "eth0",
              "destination": f"{ip}/32", "port": 443, "listener": listen, "callback": callback,
              "setup_sha256": digest((HERE / "checked-linux-gateway.sh").read_bytes())}
    return route.encode(), canonical(egress)


def profiles(builder, gateway):
    homes = [private_directory(value) for value in (builder, gateway)]
    require(homes[0] != homes[1] and all(str(value).startswith(("/private/tmp/", "/private/var/folders/", "/tmp/")) for value in homes),
            "builder and gateway require separate disposable Lima state")
    return {name + "_sha256": digest((home / instance / "lima.yaml").read_bytes()) for (name, instance), home in
            zip((("builder_profile", "factory-f03"), ("gateway_profile", "gateway")), homes)}


def prepare(args):
    directory = private_directory(args.directory)
    require(OBSERVED_MODEL.fullmatch(args.observed_model), "observed model must be the reviewed model or dated snapshot")
    gateway_hash = measured_binary(args.gateway)
    require(gateway_hash == LINUX["LINUX_SHA256"], "gateway binary did not match the pinned Linux release")
    token = sealed_bytes(directory / "upstream.token", 512)
    require(bool(re.fullmatch(rb"[A-Za-z0-9_-]{16,500}\n?", token)), "unsupported upstream credential format")
    root_hash = digest(sealed_bytes(directory / "roots.pem"))
    route, egress = transport(directory, args.peer, args.listen, args.callback)
    pinned = profiles(args.builder_home, args.gateway_home)
    release = {"schema_version": 1, "provider": HOST, "route": GATEWAY["ROUTE"], "model": NATIVE["MODEL"],
               "peer": args.peer, "listen": args.listen, "callback": args.callback, "observed_model": args.observed_model,
               "gateway": str(args.gateway), "gateway_sha256": gateway_hash,
               "authorizer": str(args.authorizer), "authorizer_sha256": measured_binary(args.authorizer),
               "host_route_sha256": digest(route), "tls_peer_policy_sha256": root_hash,
               "egress_profile_sha256": digest(egress), "upstream_credential_sha256": digest(token),
               "builder_home": str(args.builder_home), "gateway_home": str(args.gateway_home),
               "lima": str(args.lima), "lima_sha256": measured_binary(args.lima), **pinned,
               "projection_sha256": digest(canonical(public_projection()))}
    for name, data in (("route.yaml", route), ("egress.json", egress), ("release.json", canonical(release))):
        create_sealed(directory / name, data)
    print(json.dumps({"release_sha256": digest(canonical(release)), "host_route_sha256": digest(route),
                      "projection_sha256": release["projection_sha256"], "tls_peer_policy_sha256": root_hash}))


def verified_release(directory, release_sha, enrollment_path, enrollment_sha):
    release_raw = sealed_bytes(directory / "release.json")
    require(DIGEST.fullmatch(release_sha) and digest(release_raw) == release_sha, "release approval digest mismatch")
    raw = sealed_bytes(enrollment_path)
    require(DIGEST.fullmatch(enrollment_sha) and digest(raw) == enrollment_sha, "spend terms approval digest mismatch")
    release, enrollment = NATIVE["decode"](release_raw), NATIVE["decode"](raw)
    route, egress = transport(directory, release["peer"], release["listen"], release["callback"])
    assets = {"route.yaml": sealed_bytes(directory / "route.yaml"),
              "issuer.pem": sealed_bytes(directory / "roots.pem"),
              "upstream.token": sealed_bytes(directory / "upstream.token", 512)}
    pinned = profiles(release["builder_home"], release["gateway_home"])
    require(release["schema_version"] == 1 and release["provider"] == HOST and release["route"] == GATEWAY["ROUTE"]
            and release["model"] == NATIVE["MODEL"] and OBSERVED_MODEL.fullmatch(release["observed_model"])
            and release["projection_sha256"] == digest(canonical(public_projection()))
            and measured_binary(release["gateway"]) == release["gateway_sha256"] == LINUX["LINUX_SHA256"]
            and measured_binary(release["authorizer"]) == release["authorizer_sha256"]
            and measured_binary(release["lima"]) == release["lima_sha256"]
            and all(release[key] == hash for key, hash in pinned.items())
            and assets["route.yaml"] == route and digest(assets["route.yaml"]) == release["host_route_sha256"]
            and sealed_bytes(directory / "egress.json") == egress and digest(egress) == release["egress_profile_sha256"]
            and digest(assets["issuer.pem"]) == release["tls_peer_policy_sha256"]
            and digest(assets["upstream.token"]) == release["upstream_credential_sha256"],
            "release files, executable pins or fixed transport differ from approval")
    q, terms = enrollment["reviewed_quote"], enrollment["terms"]
    require(not enrollment.get("preview_only") and enrollment["reviewed_files"] == {
        "route": str(directory / "route.yaml"), "tls_peer_policy": str(directory / "roots.pem")}
        and q["host_route_sha256"] == enrollment["host_route_sha256"] == release["host_route_sha256"]
        and q["tls_peer_policy_sha256"] == release["tls_peer_policy_sha256"]
        and q["projected_request_sha256"] == release["projection_sha256"]
        and q["model"] == terms["model"] == release["model"] and terms["route"] == release["route"]
        and q["dispatches"] == 1 and q["max_output_tokens"] == NATIVE["PROVIDER_OUTPUT_LIMIT"], "quote is outside the approved release")
    expiry = datetime.fromisoformat(terms["expires_at"].replace("Z", "+00:00"))
    seconds = (expiry - datetime.now(timezone.utc)).total_seconds()
    require(0 < seconds <= 600, "quote must end within the next ten minutes")
    return release, enrollment, egress, expiry, assets


def terminal_receipt(directory, enrollment):
    path = directory / "terminal-receipt.json"
    if not path.exists():
        return None
    proof = NATIVE["decode"](sealed_bytes(path))
    observed = proof.get("observation") or {}
    stop = {"unit_absent": True, "cgroup_absent": True, "start_fenced": True}
    require(proof["schema_version"] == 1 and proof["ref"] == enrollment["terms"]["launch"]
            and proof["request_digest"] == enrollment["worker"]["request_sha256"]
            and proof["lease_occupied"] is False and proof["state"] in ("exited", "stopped")
            and observed["stop_proof"] == stop, "refuse unrelated or unconfirmed terminal receipt")
    return observed.get("native", {}).get("provider_result") or {}


def terminal_trace(directory, release, provider_result, pool, enrollment_path):
    if not provider_result:
        return {"observed": False}
    entries = []
    with (directory / "gateway.log").open() as logs:
        for line in logs:
            if line.startswith("{"):
                event = json.loads(line)
                if event.get("factory.provider_request_id") == provider_result["request_id"]:
                    entries.append(event)
    require(len(entries) == 1, "terminal response lacks one independent gateway trace")
    row, model = entries[0], release["observed_model"]
    require(DIGEST.fullmatch(row["factory.dispatch_id"]) and row["gen_ai.request.model"] == release["model"]
            and row.get("gen_ai.response.model") == provider_result["model"] == model,
            "terminal gateway correlation or observed model differs from the approved release")
    usage = provider_result.get("usage")
    if usage is not None:
        require(row.get("gen_ai.usage.input_tokens") == usage["input_tokens"]
                and row.get("gen_ai.usage.output_tokens") == usage["output_tokens"], "terminal usage trace differs")
    # Correlate the gateway log with the authorizer's independently held grant.
    # A hold survives lost responses and cannot by itself prove provider dispatch.
    recorded = NATIVE["decode"](subprocess.check_output(
        [release["authorizer"], "reserved-dispatch", "--state", str(pool), "--enrollment", str(enrollment_path)],
        timeout=5))
    require(recorded == {"dispatch_id": row["factory.dispatch_id"]}, "gateway dispatch differs from reserved callback")
    return {"observed": True, "dispatch_id": row["factory.dispatch_id"], "provider_request_id": provider_result["request_id"],
            "model": model, "usage": usage}


def activate(args):
    directory = private_directory(args.directory)
    pool, review = private_directory(args.pool), private_directory(args.review_dir)
    require(not os.path.lexists(directory / "terminal-receipt.json"), "remove the stale terminal receipt before approval")
    release, enrollment, _, expiry, assets = verified_release(
        directory, args.release_sha256, args.enrollment, args.enrollment_sha256)
    guest_expiry = int(expiry.timestamp())
    lima = release["lima"]
    require(subprocess.check_output([lima, "--version"], timeout=5).strip() == b"limactl version 2.2.1", "unexpected Lima release")
    builder_home, gateway_home = Path(release["builder_home"]), Path(release["gateway_home"])

    def connector(home, instance):
        env = {"HOME": str(Path.home()), "LIMA_HOME": str(home), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin"}

        def guest(*parts, root=True, data=None):
            sudo = ["sudo", "-n"] if root else []
            return subprocess.run([lima, "--tty=false", "shell", "--workdir", "/tmp", instance, *sudo, *parts],
                                  env=env, input=data, capture_output=True, timeout=90, check=True).stdout
        return guest

    builder = connector(builder_home, "factory-f03")
    gateway = connector(gateway_home, "gateway")
    address = f"127.0.0.1:{release['callback']}"
    command = [release["authorizer"], "serve-pending", "--reviewed-gateway", "--state", str(pool),
               "--enrollment", str(args.enrollment), "--listen", address, "--review-dir", str(review)]
    with (directory / "authorizer.log").open("xb") as logs, GATEWAY["local_process"](command, directory, subprocess.PIPE, logs) as auth:
        ready, _, _ = select.select([auth.stdout], [], [], 5)
        require(ready and json.loads(auth.stdout.readline()) == {"address": address, "review_socket": str(review / "review.sock")},
                "authorizer did not accept the approved quote and journal")
        bridge = str(Path(RELAY).parent)
        uid = LINUX["relay_uid"](builder)
        builder("mkdir", "-m", "0700", bridge)
        try:
            builder("chown", uid, bridge)
            with LINUX["supervised_linux"](directory, builder, builder_home, Path(release["gateway"]), RELAY,
                    release["callback"], GATEWAY, NATIVE, None, None,
                    custodian=(gateway, gateway_home, None), approved=release,
                    lease_expiry=guest_expiry, approved_assets=assets) as (port, compartment):
                print(json.dumps({"address": f"127.0.0.1:{port}", "review_socket": str(review / "review.sock"),
                                  "expires_at": expiry.isoformat(), "release_sha256": args.release_sha256}), flush=True)
                while time.time() < guest_expiry:
                    require(auth.poll() is None, "approved authorization process ended early")
                    terminal = terminal_receipt(directory, enrollment)
                    if terminal is not None:
                        break
                    time.sleep(0.2)
                else:
                    terminal = None
                if time.time() < guest_expiry:
                    compartment.verify()
        finally:
            builder("rm", "-f", RELAY)
            builder("rmdir", bridge)
    print(json.dumps({"gateway_stopped": True, "trace": terminal_trace(directory, release, terminal, pool, args.enrollment)}), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    route = parser.add_subparsers(dest="command", required=True)
    setup = route.add_parser("prepare", help="seal a draft transport without opening a network listener")
    setup.add_argument("directory", type=Path)
    setup.add_argument("--gateway", type=Path, required=True)
    setup.add_argument("--authorizer", type=Path, required=True)
    setup.add_argument("--peer", required=True)
    setup.add_argument("--listen", type=int, required=True)
    setup.add_argument("--callback", type=int, required=True)
    setup.add_argument("--observed-model", required=True)
    setup.add_argument("--lima", type=Path, required=True)
    setup.add_argument("--builder-home", type=Path, required=True)
    setup.add_argument("--gateway-home", type=Path, required=True)
    run = route.add_parser("activate", help="start exactly the explicitly approved transport and terms")
    run.add_argument("directory", type=Path)
    run.add_argument("--release-sha256", required=True)
    run.add_argument("--enrollment", type=Path, required=True)
    run.add_argument("--enrollment-sha256", required=True)
    run.add_argument("--pool", type=Path, required=True)
    run.add_argument("--review-dir", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)

    def stop(_signal, _frame):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, stop)
    try:
        (prepare if args.command == "prepare" else activate)(args)
    except KeyboardInterrupt:
        raise SystemExit("transport stopped; retain unresolved reservations") from None
    except (OSError, TypeError, KeyError, ValueError, subprocess.SubprocessError) as error:
        raise SystemExit(str(error)) from None


if __name__ == "__main__":
    main()
