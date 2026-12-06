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
KEYCHAIN = runpy.run_path(str(HERE / "provider_keychain.py"))
HOST = "api.openai.com"
CREDENTIAL_SOURCE = "macos-keychain-v1"
FUNDED_MODEL = "gpt-6-luna"
FUNDED_MODE = "funded-public-task-v1"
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
        after = os.fstat(stream.fileno())
        require(len(data) == info.st_size and after.st_ctime_ns == info.st_ctime_ns
                and after.st_mtime_ns == info.st_mtime_ns, "file changed while measuring")
        return data


def create_sealed(path, data):
    with path.open("xb") as stream:
        os.fchmod(stream.fileno(), 0o400)
        stream.write(data)
        stream.flush()
        os.fsync(stream.fileno())


def measured_binary(path):
    path = Path(path)
    require(path.is_absolute() and path.resolve() == path and path.is_file() and os.access(path, os.X_OK),
            "binary must be an executable at its canonical absolute path")
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def public_projection(model=NATIVE["MODEL"], prompt=NATIVE["CLAMP_PROMPT"]):
    return {"model": model, "stream": True, "store": False, "service_tier": "default",
            "max_output_tokens": NATIVE["PROVIDER_OUTPUT_LIMIT"], "tools": [], "tool_choice": "none",
            "parallel_tool_calls": False, "input": [{"type": "message", "role": "user", "content": [
                {"type": "input_text", "text": prompt}]}]}


def transport(directory, peer, listen, callback, projection=None):
    ip = ipaddress.IPv4Address(peer)
    require(ip.is_global and not ip.is_multicast and not ip.is_reserved, "require a reviewed global IPv4 peer")
    require(type(listen) is int and type(callback) is int and listen != callback
            and 1024 <= listen <= 65535 and 1024 <= callback <= 65535, "invalid local listener ports")
    root = LINUX["ROOT"]
    funded = projection is not None
    projection = public_projection() if not funded else projection
    route = GATEWAY["render_gateway"]({"GATEWAY_PORT": 18191}, f"{ip}:443", f"{root}/bridge/authorize.sock", model=projection["model"],
        management=False, correlation=True, upstream_peer=(f"{root}/issuer.pem", HOST), text_only=True,
        output_tokens=NATIVE["PROVIDER_OUTPUT_LIMIT"], public_prompt=projection["input"][0]["content"][0]["text"],
        credential_file=f"{root}/upstream.token", host_header=HOST, public_task_message=funded)
    route, count = re.subn(r"(?m)^( *bindAddress: )127\.0\.0\.1$", r"\g<1>198.18.101.2", route)
    require(count == 1, "reviewed transport requires one exact gateway bind address")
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


def owner_check(argv, message):
    try:
        result = subprocess.run(argv, stdin=subprocess.DEVNULL, capture_output=True, check=True, timeout=5,
                                env={"PATH": "/usr/bin:/bin", "LC_ALL": "C"})
        return NATIVE["decode"](result.stdout)
    except (OSError, TypeError, ValueError, subprocess.SubprocessError):
        raise ValueError(message) from None


def task_request(directory, authorizer):
    path = directory / "task-launch.json"
    raw = sealed_bytes(path)
    evidence = owner_check([str(authorizer), "public-task-projection", "--request", str(path)],
                           "funded task launch failed independent projection validation")
    require(sealed_bytes(path) == raw and isinstance(evidence, dict), "funded task launch changed during measurement")
    prompt = evidence.pop("prompt")
    require(isinstance(prompt, str), "funded task launch has no approved public message")
    projection = public_projection(FUNDED_MODEL, prompt)
    sealed = evidence["projection"]
    binding = sealed["binding"]
    require(binding["model"] == FUNDED_MODEL and binding["funded_public_task"] is True
            and digest(prompt.encode()) == binding["prompt_sha256"] and DIGEST.fullmatch(binding["task_sha256"])
            and digest(canonical(projection)) == sealed["request_sha256"]
            and DIGEST.fullmatch(evidence["request_sha256"]), "funded request differs from the approved public projection")
    return {**evidence, "file_sha256": digest(raw)}, projection


def task_price_basis(directory, expected):
    raw = sealed_bytes(directory / "task-price-basis.json")
    require(isinstance(expected, str) and DIGEST.fullmatch(expected) and digest(raw) == expected,
            "funded task price basis differs from the operator's pin")
    return NATIVE["decode"](raw)


def require_keychain_storage(directory):
    require(not os.path.lexists(directory / "upstream.token"),
            "legacy upstream credential file must be removed after migration to macOS Keychain")


def credential_bytes():
    return KEYCHAIN["read_openai_key"]()


def prepare(args):
    directory = private_directory(args.directory)
    require_keychain_storage(directory)
    funded = getattr(args, "funded_public_task", False)
    price_sha = getattr(args, "task_price_basis_sha256", None)
    credential_sha = getattr(args, "upstream_credential_sha256", None)
    require(isinstance(credential_sha, str) and DIGEST.fullmatch(credential_sha),
            "invalid independently attested credential digest")
    require(bool(price_sha) if funded else price_sha is None,
            "only funded task preparation requires an independent price digest")
    require(args.observed_model == FUNDED_MODEL if funded else OBSERVED_MODEL.fullmatch(args.observed_model),
            "observed model must match the reviewed release")
    gateway_hash = measured_binary(args.gateway)
    require(gateway_hash == LINUX["LINUX_SHA256"], "gateway binary did not match the pinned Linux release")
    authorizer_hash = measured_binary(args.authorizer)
    request, projection = None, None
    if funded:
        task_price_basis(directory, price_sha)
        request, projection = task_request(directory, args.authorizer)
    root_hash = digest(sealed_bytes(directory / "roots.pem"))
    route, egress = transport(directory, args.peer, args.listen, args.callback, projection)
    pinned = profiles(args.builder_home, args.gateway_home)
    release = {"schema_version": 2, "credential_source": CREDENTIAL_SOURCE, "provider": HOST,
               "route": GATEWAY["ROUTE"], "model": FUNDED_MODEL if funded else NATIVE["MODEL"],
               "peer": args.peer, "listen": args.listen, "callback": args.callback, "observed_model": args.observed_model,
               "gateway": str(args.gateway), "gateway_sha256": gateway_hash,
               "authorizer": str(args.authorizer), "authorizer_sha256": authorizer_hash,
               "host_route_sha256": digest(route), "tls_peer_policy_sha256": root_hash,
               "egress_profile_sha256": digest(egress), "upstream_credential_sha256": credential_sha,
               "builder_home": str(args.builder_home), "gateway_home": str(args.gateway_home),
               "lima": str(args.lima), "lima_sha256": measured_binary(args.lima), **pinned,
               "projection_sha256": digest(canonical(projection if funded else public_projection()))}
    if funded:
        release.update(mode=FUNDED_MODE, task_launch=request, task_price_basis_sha256=price_sha)
    for name, data in (("route.yaml", route), ("egress.json", egress), ("release.json", canonical(release))):
        create_sealed(directory / name, data)
    print(json.dumps({"release_sha256": digest(canonical(release)), "host_route_sha256": digest(route),
                      "projection_sha256": release["projection_sha256"], "tls_peer_policy_sha256": root_hash}))


def verified_release(directory, release_sha, enrollment_path, enrollment_sha, *, funded=False):
    require_keychain_storage(directory)
    release_raw = sealed_bytes(directory / "release.json")
    require(DIGEST.fullmatch(release_sha) and digest(release_raw) == release_sha, "release approval digest mismatch")
    raw = sealed_bytes(enrollment_path)
    require(DIGEST.fullmatch(enrollment_sha) and digest(raw) == enrollment_sha, "spend terms approval digest mismatch")
    release, enrollment = NATIVE["decode"](release_raw), NATIVE["decode"](raw)
    require(release.get("schema_version") == 2 and release.get("credential_source") == CREDENTIAL_SOURCE,
            "prepare and approve a new release for macOS Keychain credentials")
    require((release.get("mode") == FUNDED_MODE and "funded_public_task" in enrollment) if funded else
            ("mode" not in release and "funded_public_task" not in enrollment),
            "release and enrollment must select the same explicit funding mode")
    require(measured_binary(release["authorizer"]) == release["authorizer_sha256"], "authorizer differs from the release pin")
    projection = None
    if funded:
        request, projection = task_request(directory, release["authorizer"])
        require(request == release["task_launch"], "funded request differs from the reviewed release")
    route, egress = transport(directory, release["peer"], release["listen"], release["callback"], projection)
    assets = {"route.yaml": sealed_bytes(directory / "route.yaml"),
              "issuer.pem": sealed_bytes(directory / "roots.pem")}
    pinned = profiles(release["builder_home"], release["gateway_home"])
    require(release["provider"] == HOST and release["route"] == GATEWAY["ROUTE"]
            and (release["model"] == release["observed_model"] == FUNDED_MODEL if funded else
                 release["model"] == NATIVE["MODEL"] and OBSERVED_MODEL.fullmatch(release["observed_model"]))
            and release["projection_sha256"] == digest(canonical(projection if funded else public_projection()))
            and measured_binary(release["gateway"]) == release["gateway_sha256"] == LINUX["LINUX_SHA256"]
            and measured_binary(release["lima"]) == release["lima_sha256"]
            and all(release[key] == hash for key, hash in pinned.items())
            and assets["route.yaml"] == route and digest(assets["route.yaml"]) == release["host_route_sha256"]
            and sealed_bytes(directory / "egress.json") == egress and digest(egress) == release["egress_profile_sha256"]
            and digest(assets["issuer.pem"]) == release["tls_peer_policy_sha256"]
            and DIGEST.fullmatch(release["upstream_credential_sha256"]),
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
    if funded:
        evidence = enrollment["funded_public_task"]
        price = task_price_basis(directory, release["task_price_basis_sha256"])
        require(evidence["projection"] == request["projection"] and evidence["price_basis"] == price
                and not enrollment.get("public_task_projection")
                and terms["launch"] == request["ref"] and enrollment["worker"]["request_sha256"] == request["request_sha256"]
                and q["expires_at"] == terms["expires_at"] and expiry <= datetime.fromisoformat(request["deadline"]),
                "funded enrollment differs from the exact task launch and independent price basis")
    seconds = (expiry - datetime.now(timezone.utc)).total_seconds()
    require(0 < seconds <= 600, "quote must end within the next ten minutes")
    return release, enrollment, egress, expiry, assets


def same_state_root(left, right):
    return left == right or left in right.parents or right in left.parents


def funding_pins(args):
    return ["--release-sha256", args.release_sha256, "--enrollment-sha256", args.enrollment_sha256,
            "--parent-receipt", str(args.parent_receipt), "--parent-receipt-sha256", args.parent_receipt_sha256]


def funding_roots(directory, args, enrollment, paths, child_roots=()):
    state = private_directory(args.parent_state)
    worker = private_directory(enrollment["worker"]["state_root"])
    pool = private_directory(args.pool)
    require(all(path.is_absolute() for path in paths), "funding paths must be absolute")
    protected = (directory, worker, pool, *child_roots)
    require(all(not same_state_root(path, child) for path in (state, *(p.parent for p in paths)) for child in protected),
            "parent funding authority must be separate from release, worker, review and child pool state")
    return state, pool


def reserve_funded_task(args):
    directory = private_directory(args.directory)
    release, enrollment, _, _, _ = verified_release(
        directory, args.release_sha256, args.enrollment, args.enrollment_sha256, funded=True)
    parent, child = funding_roots(directory, args, enrollment, (args.parent_pool,))
    require(digest(sealed_bytes(args.parent_pool)) == args.parent_pool_sha256, "parent pool differs from its pin")
    command = [release["authorizer"], "fund-task", "--state", str(parent), "--pool", str(args.parent_pool),
               "--pool-sha256", args.parent_pool_sha256, "--child-state", str(child),
               "--release-sha256", args.release_sha256, "--enrollment", str(args.enrollment),
               "--enrollment-sha256", args.enrollment_sha256]
    record = owner_check(command, "owner reservation could not be confirmed; reconcile the exact allocation")
    print(json.dumps(record, separators=(",", ":")))


def parent_funding(directory, args, release, enrollment, *child_roots):
    paths = (args.parent_pool, args.parent_receipt)
    state, pool = funding_roots(directory, args, enrollment, paths, child_roots)
    pool_raw, receipt_raw = (sealed_bytes(path) for path in paths)
    require(digest(pool_raw) == args.parent_pool_sha256 and digest(receipt_raw) == args.parent_receipt_sha256,
            "funding input differs from its independent pin")
    before = state.stat()
    command = [release["authorizer"], "verify-task-funding", "--state", str(state),
               "--pool", str(args.parent_pool), "--pool-sha256", args.parent_pool_sha256, "--child-state", str(pool),
               "--enrollment", str(args.enrollment), *funding_pins(args)]
    proof = owner_check(command, "independent owner pool could not verify the exact funded reservation")
    record = NATIVE["decode"](receipt_raw)
    terms = enrollment["terms"]
    after = state.stat()
    require(proof == record and (before.st_dev, before.st_ino) == (after.st_dev, after.st_ino)
            and sealed_bytes(args.parent_pool) == pool_raw and sealed_bytes(args.parent_receipt) == receipt_raw
            and record["schema_version"] == 1 and DIGEST.fullmatch(record["allocation_sha256"])
            and record["parent_pool_id"] == NATIVE["decode"](pool_raw)["pool_id"]
            and record["parent_pool_id"] != record["child_pool_id"] == terms["pool"]["pool_id"]
            and record["release_sha256"] == args.release_sha256 and record["enrollment_sha256"] == args.enrollment_sha256
            and type(record["reserved_micro_usd"]) is int and record["reserved_micro_usd"] == terms["worst_case_micro_usd"],
            "verified parent debit differs from the reviewed release and child reservation")
    return {"state": str(state), "device": after.st_dev, "inode": after.st_ino,
            "pool": str(args.parent_pool), "pool_sha256": args.parent_pool_sha256,
            "receipt": str(args.parent_receipt), "receipt_sha256": args.parent_receipt_sha256,
            "allocation_sha256": record["allocation_sha256"]}


def funded_approval(args, enrollment, parent):
    return canonical({"schema_version": 1, "mode": FUNDED_MODE, "release_sha256": args.release_sha256,
                      "enrollment_sha256": args.enrollment_sha256, "launch": enrollment["terms"]["launch"],
                      "funding": parent})


def claim_funded_activation(parent, approval_sha):
    authority = os.open(parent["state"], os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    name = "funded-task-activation-" + parent["allocation_sha256"] + ".json"
    try:
        info = os.fstat(authority)
        require((info.st_dev, info.st_ino) == (parent["device"], parent["inode"]),
                "parent funding authority was replaced")
        try:
            fd = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o400, dir_fd=authority)
        except FileExistsError:
            raise ValueError("funded activation already attempted; reconcile the held allocation") from None
        with os.fdopen(fd, "wb") as receipt:
            receipt.write(canonical({"schema_version": 1, "approval_sha256": approval_sha,
                                     "funding_receipt_sha256": parent["receipt_sha256"]}))
            receipt.flush()
            os.fsync(receipt.fileno())
        os.fsync(authority)
    finally:
        os.close(authority)


def seal_funded_approval(args):
    directory = private_directory(args.directory)
    release, enrollment, _, _, _ = verified_release(
        directory, args.release_sha256, args.enrollment, args.enrollment_sha256, funded=True)
    parent = parent_funding(directory, args, release, enrollment)
    approval = funded_approval(args, enrollment, parent)
    create_sealed(directory / "funded-task-approval.json", approval)
    print(json.dumps({"approval_sha256": digest(approval)}))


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
    require(not os.path.lexists(directory / "gateway.log"), "use a fresh gateway trace path before activation")
    funded = getattr(args, "funded_public_task", False)
    funding_flags = [getattr(args, name, None) for name in ("approval_sha256", "parent_state", "parent_pool",
                                                          "parent_pool_sha256", "parent_receipt", "parent_receipt_sha256")]
    require(all(funding_flags) if funded else not any(funding_flags), "supply exact owner approval and independent parent funding for this mode")
    release, enrollment, _, expiry, assets = verified_release(
        directory, args.release_sha256, args.enrollment, args.enrollment_sha256, funded=funded)
    if funded:
        parent = parent_funding(directory, args, release, enrollment, review)
        approval = sealed_bytes(directory / "funded-task-approval.json")
        require(digest(approval) == args.approval_sha256 and approval == funded_approval(args, enrollment, parent),
                "owner approval differs from the exact funded release")
        valid = owner_check([release["authorizer"], "validate-funded-enrollment", "--enrollment", str(args.enrollment),
                             "--state", str(pool)], "funded child pool or worker enrollment did not verify")
        require(valid == {"reserved_micro_usd": enrollment["terms"]["worst_case_micro_usd"]}
                and digest(sealed_bytes(args.enrollment)) == args.enrollment_sha256,
                "funded child pool does not match the approved enrollment")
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
    LINUX["verify_builder_runtime"](builder)
    address = f"127.0.0.1:{release['callback']}"
    gateway_flag = "--funded-public-task-gateway" if funded else "--reviewed-gateway"
    command = [release["authorizer"], "serve-pending", gateway_flag, "--state", str(pool),
               "--enrollment", str(args.enrollment), "--listen", address, "--review-dir", str(review)]
    if funded:
        command.extend(["--parent-state", str(args.parent_state), "--parent-pool", str(args.parent_pool),
                        "--parent-pool-sha256", args.parent_pool_sha256, *funding_pins(args)])
    with (directory / "authorizer.log").open("xb") as logs, GATEWAY["local_process"](command, directory, subprocess.PIPE, logs) as auth:
        ready, _, _ = select.select([auth.stdout], [], [], 5)
        require(ready and json.loads(auth.stdout.readline()) == {"address": address, "review_socket": str(review / "review.sock")},
                "authorizer did not accept the approved quote and journal")
        require(time.time() < guest_expiry, "reviewed release expired before credential access")
        if funded:
            claim_funded_activation(parent, args.approval_sha256)
        credential = credential_bytes()
        require(digest(credential) == release["upstream_credential_sha256"],
                "upstream credential differs from its independent pin")
        require(time.time() < guest_expiry, "reviewed release expired during credential access")
        assets["upstream.token"] = credential
        del credential
        bridge = str(Path(RELAY).parent)
        uid = LINUX["relay_uid"](builder)
        builder("mkdir", "-m", "0700", bridge)
        try:
            builder("chown", uid, bridge)
            with LINUX["supervised_linux"](directory, builder, builder_home, Path(release["gateway"]), RELAY,
                    release["callback"], GATEWAY, NATIVE, None, None,
                    custodian=(gateway, gateway_home, None), approved=release,
                    lease_expiry=guest_expiry, approved_assets=assets) as (port, compartment):
                del assets["upstream.token"]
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


def funding_arguments(command, required):
    command.add_argument("--parent-state", type=Path, required=required)
    command.add_argument("--parent-pool", type=Path, required=required)
    command.add_argument("--parent-pool-sha256", required=required)
    command.add_argument("--parent-receipt", type=Path, required=required)
    command.add_argument("--parent-receipt-sha256", required=required)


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
    setup.add_argument("--funded-public-task", action="store_true")
    setup.add_argument("--task-price-basis-sha256")
    setup.add_argument("--upstream-credential-sha256", required=True,
                       help="independent SHA-256 of the canonical macOS Keychain credential")
    reserve = route.add_parser("reserve-funded-task", help="check the sealed release before debiting its aggregate pool")
    reserve.add_argument("directory", type=Path)
    reserve.add_argument("--release-sha256", required=True)
    reserve.add_argument("--enrollment", type=Path, required=True)
    reserve.add_argument("--enrollment-sha256", required=True)
    reserve.add_argument("--pool", type=Path, required=True)
    reserve.add_argument("--parent-state", type=Path, required=True)
    reserve.add_argument("--parent-pool", type=Path, required=True)
    reserve.add_argument("--parent-pool-sha256", required=True)
    seal = route.add_parser("seal-funded-approval", help="seal owner approval for one exact independently funded task")
    seal.add_argument("directory", type=Path)
    seal.add_argument("--release-sha256", required=True)
    seal.add_argument("--enrollment", type=Path, required=True)
    seal.add_argument("--enrollment-sha256", required=True)
    seal.add_argument("--pool", type=Path, required=True)
    funding_arguments(seal, required=True)
    run = route.add_parser("activate", help="start exactly the explicitly approved transport and terms")
    run.add_argument("directory", type=Path)
    run.add_argument("--release-sha256", required=True)
    run.add_argument("--enrollment", type=Path, required=True)
    run.add_argument("--enrollment-sha256", required=True)
    run.add_argument("--pool", type=Path, required=True)
    run.add_argument("--review-dir", type=Path, required=True)
    run.add_argument("--funded-public-task", action="store_true")
    run.add_argument("--approval-sha256")
    funding_arguments(run, required=False)
    args = parser.parse_args()
    os.umask(0o077)

    def stop(_signal, _frame):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, stop)
    try:
        if args.command == "activate":
            KEYCHAIN["disable_core_dumps"]()
        {"prepare": prepare, "reserve-funded-task": reserve_funded_task, "seal-funded-approval": seal_funded_approval, "activate": activate}[args.command](args)
    except KeyboardInterrupt:
        raise SystemExit("transport stopped; retain unresolved reservations") from None
    except (OSError, TypeError, KeyError, ValueError, subprocess.SubprocessError) as error:
        raise SystemExit(str(error)) from None


if __name__ == "__main__":
    main()
