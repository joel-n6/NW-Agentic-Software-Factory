"""Run the opt-in, synthetic native worker to host gateway integration check."""

import argparse
from contextlib import ExitStack, contextmanager, suppress
import base64
from datetime import datetime, timezone
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import runpy
import secrets
import select
import shlex
import shutil
import socket
import ssl
import stat
import subprocess
import sys
import tarfile
from tempfile import TemporaryDirectory
from threading import Event, Thread
import time

REPO = Path(__file__).resolve().parents[1]
BRIDGE = "/run/factory-gateway-fixture"
INSTANCE = "factory-f03"
gateway_fixture = runpy.run_path(str(REPO / "scripts/check-model-gateway.py"))
native_fixture = runpy.run_path(str(REPO / "internal/adapters/lima/native.py"))
profile_fixture = runpy.run_path(str(REPO / "scripts/check-native-profile-fixture.py"))
distribution_tools = runpy.run_path(str(REPO / "scripts/build-distribution.py"))
distribution_sbom = runpy.run_path(str(REPO / "scripts/build-distribution-sbom.py"))
verify_installed_pair = runpy.run_path(str(REPO / "scripts/check_installed_pair.py"))["verify_installed_pair"]


def require(condition, detail=None):
    if not condition:
        raise AssertionError(detail if detail is not None else "supervised gateway fixture condition failed")


def save(path, value):
    path.write_text(json.dumps(value))
    return path


def run(*args, cwd=REPO, data=None, env=None, timeout=75):
    if env is None:
        env = {key: os.environ[key] for key in ("HOME", "PATH") if key in os.environ}
    return subprocess.run(args, cwd=cwd, input=data, env=env, capture_output=True,
                          check=True, timeout=timeout).stdout


def expect_code(code, *args):
    try:
        run(*args)
    except subprocess.CalledProcessError as error:
        require(json.loads(error.stderr)["code"] == code, error.stderr)
    else:
        raise RuntimeError(f"expected worker command to fail with {code}")


def build_worker(work, with_delivery=False):
    env = {key: os.environ[key] for key in ("HOME", "PATH") if key in os.environ}
    env.update(GOCACHE=str(work / "go-cache"), GOENV="off", GOWORK="off",
               GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off")
    binaries = ["./cmd/factory", "./cmd/factory-worker", "./cmd/factory-spend-authz"]
    if with_delivery:
        binaries.append("./cmd/factoryd")
    run("go", "build", "-o", str(work) + "/", *binaries, env=env, timeout=180)


RECOVERY_PROGRAMS = ("factory", "factoryd", "factory-worker", "factory-spend-authz")


def program_digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def stage_recovery_programs(work, source, expected):
    # The operator verifies the archive. Check the copies that will execute,
    # against the same selection for the preview and the installed recovery.
    for name in RECOVERY_PROGRAMS:
        path = source / name
        require(path.is_file() and not path.is_symlink() and os.access(path, os.X_OK),
                f"expected a packaged executable: {name}")
        copied = work / name
        shutil.copyfile(path, copied)
        require(program_digest(copied) == expected[name], f"packaged executable changed: {name}")
        copied.chmod(0o500)


def stage_verified_distribution(work, archive, expected_digest, *, source=REPO):
    """Stage the host tools from an archive whose signed digest the operator verified."""
    require(re.fullmatch(r"[0-9a-f]{64}", expected_digest), "use the verified archive SHA-256")
    env = {"PATH": "/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
           "GIT_NO_REPLACE_OBJECTS": "1", "GIT_OPTIONAL_LOCKS": "0"}
    git = Path("/usr/bin/git")
    revision = distribution_tools["git"](git, source, env, "rev-parse", "--verify", "HEAD^{commit}").decode().strip()
    distribution_tools["check_source"](git, source, env, revision)
    snapshot = work / "verified-distribution.tar.gz"
    shutil.copyfile(archive, snapshot)
    digest = distribution_tools["digest"]
    require(digest(snapshot) == expected_digest, "distribution archive checksum differs")
    programs = distribution_tools["PROGRAMS"]
    selected = {"REVISION", "SHA256SUMS"}
    with tarfile.open(snapshot, "r:gz") as payload:
        members = {}
        for member in payload:
            if member.name in selected:
                require(member.isfile() and member.name not in members, "unexpected or repeated distribution member")
                members[member.name] = member
        require(members.keys() == selected, "distribution is missing its revision or checksums")
        with payload.extractfile(members["REVISION"]) as record:
            expected_revision = (revision + "\n").encode()
            require(record.read(len(expected_revision) + 1) == expected_revision,
                    "signed distribution revision differs from fixture source")
        expected = {}
        with payload.extractfile(members["SHA256SUMS"]) as record:
            for line in record.read().decode().splitlines():
                checksum, sep, name = line.partition("  ")
                require(sep and re.fullmatch(r"[0-9a-f]{64}", checksum) and name not in expected,
                        "invalid or repeated payload checksum")
                expected[name] = checksum
    staged = work / "distribution-programs"
    staged.mkdir(mode=0o700)
    files = distribution_sbom["stage_binaries"](snapshot, staged)
    require(files.keys() == {"bin/" + name for name in programs}, "distribution program allowlists differ")
    digests = {}
    for name in programs:
        path = "bin/" + name
        digests[name] = files[path]
        require(digests[name] == expected.get(path), f"distribution program checksum differs for {name}")
    for name in programs:
        target = (staged / "bin" / name).rename(work / name)
        target.chmod(0o700)
    return {"source_revision": revision, "archive_sha256": expected_digest, "program_sha256": digests}


class OwnerConnection(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.review_socket)


def owner_request(path, method, endpoint, value=None):
    conn = OwnerConnection("localhost", timeout=1)
    conn.review_socket = str(path)
    try:
        body = json.dumps(value) if value is not None else None
        conn.request(method, endpoint, body, {"Content-Type": "application/json"})
        response = conn.getresponse()
        return response.status, response.read(128 * 1024)
    finally:
        conn.close()


@contextmanager
def pending_authorizer(work, directory, pool_dir, enrollment, port, funding_flags=()):
    owner = directory / "review"
    owner.mkdir(mode=0o700, exist_ok=True)
    address = f"127.0.0.1:{port}"
    review_socket = owner / "review.sock"
    argv = [str(work / "factory-spend-authz"), "serve-pending", "--state", str(pool_dir),
            "--enrollment", str(enrollment), "--review-dir", str(owner), "--listen", address]
    authority = json.loads(enrollment.read_text())
    if funding_flags:
        require("funded_public_task" in authority)
        argv.extend(("--funded-public-task-gateway", *funding_flags))
    elif "public_task_projection" in authority:
        argv.append("--public-task-gateway")
        if authority.get("preview_only"):
            argv.append("--preview-reviewed-gateway")
    elif authority.get("preview_only"):
        argv.append("--preview-reviewed-gateway")
    elif "reviewed_quote" in authority:
        argv.append("--reviewed-gateway")
    with gateway_fixture["local_process"](argv, work, subprocess.PIPE, None) as child:
        ready, _, _ = select.select([child.stdout], [], [], 5)
        if not ready or json.loads(child.stdout.readline()) != {"address": address, "review_socket": str(review_socket)}:
            raise RuntimeError("pending authorizer did not announce its pinned listeners")
        info = review_socket.lstat()
        require(stat.S_ISSOCK(info.st_mode) and stat.S_IMODE(info.st_mode) == 0o600 and info.st_uid == os.getuid())
        yield review_socket
    require(not review_socket.exists())


def canonical_body(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=False).encode("utf-8")


def text_only_request(body, output_tokens=64, public_prompt=None, model=None):
    """Independently check the closed upstream projection, without writing the text."""
    request = native_fixture["decode"](body)
    fields = {"model", "stream", "input", "tool_choice", "parallel_tool_calls", "reasoning", "store",
              "include", "prompt_cache_key", "text", "client_metadata"}
    model = model or native_fixture["MODEL"]
    if set(request) != fields or request["model"] != model or not 1 <= len(request["input"]) <= 8:
        raise ValueError("unmeasured native envelope")
    messages, text_bytes, declarations = [], 0, 0
    for item in request["input"]:
        if item["type"] == "additional_tools" and item["role"] == "developer":
            if (set(item) != {"id", "role", "tools", "type"} or not 1 <= len(item["tools"]) <= 8
                    or any(tool["type"] != "namespace" for tool in item["tools"])):
                raise ValueError("unmeasured native declaration")
            declarations += 1
            continue
        if (set(item) != {"id", "type", "role", "content"} or item["type"] != "message"
                or item["role"] not in ("developer", "user") or not 1 <= len(item["content"]) <= 4):
            raise ValueError("unmeasured native input item")
        for part in item["content"]:
            if set(part) != {"type", "text"} or part["type"] != "input_text" or not isinstance(part["text"], str):
                raise ValueError("unsupported non-text input")
            text_bytes += len(part["text"].encode("utf-8"))
        if public_prompt is None or (item["role"] == "user" and len(item["content"]) == 1
                                     and item["content"][0]["text"] == public_prompt):
            messages.append({"type": "message", "role": item["role"], "content": item["content"]})
    if declarations != 1 or (public_prompt is not None and len(messages) != 1) or not 0 < text_bytes <= 16384:
        raise ValueError("native input outside the reviewed fixture bounds")
    return {"model": model, "stream": True, "input": messages, "tools": [],
            "tool_choice": "none", "parallel_tool_calls": False, "max_output_tokens": output_tokens,
            "service_tier": "default", "store": False}


def review_pending(socket_path, launch, route_hash, state, finished):
    try:
        while not finished.is_set():
            status, data = owner_request(socket_path, "GET", "/pending")
            if status == 404:
                finished.wait(0.025)
                continue
            require(status == 200)
            snapshot = json.loads(data)
            request = snapshot["request"]
            require(request["launch"] == launch["ref"] and request["host_route_sha256"] == route_hash)
            require(re.fullmatch(r"[0-9a-f]{64}", request["callback_id"]))
            expires = datetime.fromisoformat(request["expires_at"])
            require(request["expires_at"].endswith("Z") and expires <= datetime.fromisoformat(launch["deadline"]))
            require(0 < (expires - datetime.now(timezone.utc)).total_seconds() <= 1.25)
            if expected_quote := state.get("expected_quote_preview"):
                require(set(snapshot) == {"request", "quote_preview"})
                require(snapshot["quote_preview"] == expected_quote)
                require(re.fullmatch(r"[0-9a-f]{64}", request["request_sha256"]))
                require(type(request["request_bytes"]) is int and 0 < request["request_bytes"] <= 65_536)
                state["quote_preview"] = snapshot["quote_preview"]
                state["review_request"] = request
                status, _ = owner_request(socket_path, "POST", "/approve", request)
                require(status == 403)
                state["approval_status"] = status
                return
            body = base64.b64decode(snapshot["body_base64"], validate=True)
            require(request["request_bytes"] == len(body))
            require(request["request_sha256"] == hashlib.sha256(body).hexdigest())
            prompt = state["public_prompt"]
            model = state["model"]
            native = native_fixture["decode"](body)
            require(native["model"] == model)
            # Reuse the fixed fixture's prompt/tool assertions after checking
            # the exact incoming model independently. Forward the raw original.
            check = body if model == native_fixture["MODEL"] else canonical_body({**native, "model": native_fixture["MODEL"]})
            require(native_fixture["accepted"](check, state["revision"], prompt))
            if state["text_only"]:
                state["projection"] = text_only_request(body, state["output_tokens"], prompt if state["reviewed_provider"] else None, model)
            if state["measure_repair_budget"]:
                text_bytes = sum(len(part["text"].encode("utf-8")) for item in native["input"]
                                 if item["type"] == "message" for part in item["content"])
                context_bytes = text_bytes - len(prompt.encode("utf-8"))
                envelope_bytes = len(body) - len(canonical_body(prompt))
                require(0 < context_bytes <= 5 * 1024 and 0 < envelope_bytes <= 36 * 1024)
                state["draft_repair_gateway_context"] = {"decoded_text_bytes": context_bytes, "json_bytes": envelope_bytes}
            state["reviewed"] = body
            state["review_request"] = request
            if prior := state.get("foreign_review"):
                foreign = {**request, "launch": prior["launch"], "callback_id": prior["callback_id"],
                           "request_sha256": prior["request_sha256"]}
                require(owner_request(socket_path, "POST", "/approve", foreign)[0] == 409)
                state["foreign_effect_refused"] = True
            status, _ = owner_request(socket_path, "POST", "/approve", request)
            require(status == (403 if state["mode"] == "preview" else 204))
            state["approval_status"] = status
            return
    except Exception as err:
        state["review_error"] = err


def read_pool(directory):
    return json.loads((directory / "reservations.json").read_text())


FIXTURE_SNAPSHOT = "gpt-6.2-sol-2026-11-20"
LUNA = "gpt-6-luna"
FUNDED_RATES = (2, 3, 4)  # Synthetic micro-USD per million tokens.
FUNDED_INPUT_LIMIT = 1_050_000
FUNDED_RESERVATION = 4
FIXTURE_PROPOSAL = "def clamp_percent(value):\n    return max(0, min(100, value))\n"
CHECK_DIGIT_CASES = ((-19, 9), (-10, 0), (-1, 1), (0, 0), (42, 2), (109, 9))
PRICE_RATES = ("input_micro_usd_per_million", "cache_write_micro_usd_per_million", "output_micro_usd_per_million")
QUOTE_INPUT_FIELDS = {"input", "model", "parallel_tool_calls", "tool_choice", "tools"}
MAX_QUOTE_INTEGER = (1 << 63) - 1
MAX_PREVIEW_FILE = 64 * 1024


def public_minutes_task():
    preimage = "import sys\n\nminutes = int(sys.stdin.read())\nprint(minutes // 60)\n"
    return {"task": {"schema_version": 1, "file": "minutes.py",
                     "preimage_sha256": hashlib.sha256(preimage.encode()).hexdigest(),
                     "instructions": "Report whole hours rounded up for nonnegative minutes. Read one nonnegative "
                                     "decimal integer from stdin and print the whole hours on one line.",
                     "check_sha256": hashlib.sha256(b"synthetic public task check pin").hexdigest()},
            "preimage": preimage}


def public_check_digit_task():
    preimage = "import sys\n\nvalue = int(sys.stdin.read())\nprint(value % 10)\n"
    return {"task": {"schema_version": 1, "file": "check_digit.py",
                     "preimage_sha256": hashlib.sha256(preimage.encode()).hexdigest(),
                     "instructions": "Read one signed decimal integer from stdin. Print the last digit "
                                     "of its absolute value on one line.",
                     "check_sha256": hashlib.sha256(canonical_body(CHECK_DIGIT_CASES)).hexdigest()},
            "preimage": preimage}


def read_preview_file(path):
    try:
        if not path.is_absolute() or path.resolve(strict=True) != path:
            raise ValueError("absolute canonical path required")
        before = path.lstat()
        if not stat.S_ISREG(before.st_mode) or not 0 < before.st_size <= MAX_PREVIEW_FILE:
            raise ValueError("regular bounded file required")
        with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as stream:
            opened = os.fstat(stream.fileno())
            if (not stat.S_ISREG(opened.st_mode) or not os.path.samestat(before, opened)
                    or not 0 < opened.st_size <= MAX_PREVIEW_FILE):
                raise ValueError("regular bounded file required")
            raw = stream.read(MAX_PREVIEW_FILE + 1)
            after = os.fstat(stream.fileno())
        if (len(raw) != opened.st_size or after.st_size != opened.st_size
                or after.st_ctime_ns != opened.st_ctime_ns or after.st_mtime_ns != opened.st_mtime_ns):
            raise ValueError("file changed during read")
        value = native_fixture["decode"](raw.decode("utf-8"))
        if not isinstance(value, dict):
            raise ValueError("JSON object required")
        return raw, value, opened
    except (OSError, ValueError, RecursionError):
        raise ValueError("preview inputs must be canonical, bounded regular UTF-8 JSON files") from None


def quote_amount(max_input_tokens, output_tokens, rates):
    input_rate, cache_write_rate, output_rate = rates
    numerator = max_input_tokens * max(input_rate, cache_write_rate) + output_tokens * output_rate
    if not 0 < numerator <= MAX_QUOTE_INTEGER:
        raise ValueError("reviewed quote amount exceeds supported bounds")
    return (numerator + 999_999) // 1_000_000


def load_reviewed_preview(work, task_path, basis_path):
    task_raw, task, task_file = read_preview_file(task_path)
    basis_raw, basis, basis_file = read_preview_file(basis_path)
    if os.path.samestat(task_file, basis_file):
        raise ValueError("preview task and price basis must be distinct files")
    required = {"model", "projected_request_sha256", "max_input_tokens", *PRICE_RATES}
    optional = {"source", "date", "notes"}
    metadata = set(basis) - required
    model = native_fixture["MODEL"]
    if (not required <= basis.keys() or not metadata <= optional
            or any(not isinstance(basis[field], str) for field in metadata)
            or basis["model"] != model or not isinstance(basis["projected_request_sha256"], str)
            or not re.fullmatch(r"[0-9a-f]{64}", basis["projected_request_sha256"])
            or any(type(basis[field]) is not int or not 0 < basis[field] <= MAX_QUOTE_INTEGER
                   for field in ("max_input_tokens", *PRICE_RATES))):
        raise ValueError("invalid reviewed Sol price basis")
    output_limit = native_fixture["PROVIDER_OUTPUT_LIMIT"]
    rates = tuple(basis[field] for field in PRICE_RATES)
    amount = quote_amount(basis["max_input_tokens"], output_limit, rates)

    task_snapshot = work / "reviewed-preview-task.json"
    with task_snapshot.open("xb") as stream:
        stream.write(task_raw)
    command = (work / "factory-spend-authz", "public-task-projection", "--input", task_snapshot)
    try:
        proof = native_fixture["decode"](run(*command))
        generation_raw = run(*command, "--format", "generation")
        count_raw = run(*command, "--format", "input-tokens")
    except (OSError, ValueError, subprocess.SubprocessError):
        raise ValueError("reviewed public task could not be projected") from None
    generation, count = map(native_fixture["decode"], (generation_raw, count_raw))
    projection_sha = hashlib.sha256(generation_raw).hexdigest()
    if (generation["model"] != model or proof["binding"].get("model", model) != model
            or projection_sha != proof["request_sha256"] or projection_sha != basis["projected_request_sha256"]):
        raise ValueError("price basis does not match the exact reviewed Sol generation projection")
    generation_only = {"max_output_tokens", "service_tier", "store", "stream"}
    require(set(generation) == QUOTE_INPUT_FIELDS | generation_only and set(count) == QUOTE_INPUT_FIELDS
            and all(generation[field] == count[field] for field in QUOTE_INPUT_FIELDS))
    require(generation["max_output_tokens"] == output_limit and count["tools"] == [] and count["tool_choice"] == "none"
            and count["parallel_tool_calls"] is False and generation["parallel_tool_calls"] is False
            and generation["stream"] is True and generation["store"] is False and generation["service_tier"] == "default")
    message, = generation["input"]
    part, = message["content"]
    prompt = part["text"]
    require(message["type"] == "message" and message["role"] == "user" and part["type"] == "input_text"
            and hashlib.sha256(prompt.encode("utf-8")).hexdigest() == proof["binding"]["prompt_sha256"])
    return {"task": task, "model": model, "projection": proof, "prompt": prompt,
            "input_tokens_sha256": hashlib.sha256(count_raw).hexdigest(),
            "price_sha256": hashlib.sha256(basis_raw).hexdigest(), "max_input_tokens": basis["max_input_tokens"],
            "rates": rates, "amount_micro_usd": amount}


def add_reviewed_quote(work, enrollment, limits, launch, projection_sha, max_input_tokens, reviewed_preview=None):
    rates = reviewed_preview["rates"] if reviewed_preview else (1, 2, 1)
    prices = dict(zip(PRICE_RATES, rates, strict=True))
    quote = {
        "schema_version": 1, "host_route_sha256": enrollment["host_route_sha256"],
        "tls_peer_policy_sha256": limits["synthetic_ca_sha256"], "projected_request_sha256": projection_sha,
        "pricing_evidence_sha256": (reviewed_preview["price_sha256"] if reviewed_preview else
                                   hashlib.sha256(b"independent synthetic one-call price fixture").hexdigest()),
        "model": enrollment["terms"]["model"], "max_input_tokens": max_input_tokens,
        "max_output_tokens": limits["max_output_tokens"], "dispatches": 1,
        **prices,
        "expires_at": launch["deadline"],
    }
    enrollment["reviewed_files"] = {"route": str((work / "route.yaml").resolve()),
                                    "tls_peer_policy": str((work / "issuer.pem").resolve())}
    enrollment["reviewed_quote"] = quote
    amount = quote_amount(max_input_tokens, limits["max_output_tokens"], rates)
    enrollment["terms"].update(
        pricing_basis_sha256=hashlib.sha256(json.dumps(quote, separators=(",", ":")).encode()).hexdigest(),
        worst_case_micro_usd=amount,
    )


def fixture_file_sha256(path):
    with path.open("rb") as data:
        return hashlib.file_digest(data, "sha256").hexdigest()


def check_pre_run_quote(delivery, directory, work, pool_dir, state, progress, prepared, enrollment, limits, projection):
    launch = prepared["request"]
    ledger = pool_dir / "reservations.json"
    before = ledger.read_bytes()
    plans = delivery.work / "plans"
    require(not list(plans.iterdir()) and state["received"] == 0)
    preview = save(directory / "pre-run-preparation.json", prepared)
    quote = {**enrollment, "terms": dict(enrollment["terms"]), "preview_only": True}
    add_reviewed_quote(work, quote, limits, launch, projection["request_sha256"], 1_050_000)
    # The delivery's two synthetic one-unit calls have a different ceiling
    # from this preview-only quote. Use a disposable pool for the quote.
    preview_pool = directory / "pre-run-preview-pool"
    preview_pool.mkdir(mode=0o700)
    quote["terms"]["pool"] = json.loads(run(work / "factory-spend-authz", "init", "--state", preview_pool,
                                           "--limit-micro-usd", str(quote["terms"]["worst_case_micro_usd"])))
    preview_ledger = preview_pool / "reservations.json"
    preview_before = preview_ledger.read_bytes()
    for key, source in quote["reviewed_files"].items():
        sealed = directory / f"pre-run-{key}"
        sealed.write_bytes(Path(source).read_bytes())
        sealed.chmod(0o400)
        quote["reviewed_files"][key] = str(sealed.resolve())
    terms = save(directory / "pre-run-spend.json", quote)
    foreign_terms = save(directory / "pre-run-foreign-spend.json", {
        **quote, "worker": {**quote["worker"], "request_sha256": hashlib.sha256(b"foreign request").hexdigest()},
    })
    flags = ("delivery", "pre-run", "--enrollment", delivery.enrollment, "--delivery-config", delivery.config,
             "--manifest", delivery.manifest, "--socket", delivery.socket, "--run-id", delivery.admitted["run"]["run_id"])
    proposal = ("--prepared-attempt", preview)
    budget = ("--spend-enrollment", terms, "--spend-enrollment-sha256", fixture_file_sha256(terms))
    unpriced = json.loads(run(delivery.bin, *flags, *proposal))
    require(unpriced["spend"]["state"] == "quote_unavailable" and "one_call_ceiling_micro_usd" not in unpriced["spend"])
    observed = json.loads(run(delivery.bin, *flags, *proposal, *budget))
    require(observed["scope"] == delivery.admitted["scope"] and observed["run"] == delivery.admitted["run"]
            and observed["base_revision"] == delivery.base and observed["state"] == "WAITING_PLAN"
            and observed["stage"] == "build" and observed["next_human_decision"] == "review_saved_launch_request")
    require(observed["builder"]["source"] == "prepared_request" and observed["builder"]["harness"] == "codex"
            and observed["builder"]["model"] == quote["terms"]["model"]
            and observed["builder"]["request_sha256"] == enrollment["worker"]["request_sha256"]
            and observed["builder"]["request_evidence"] == "matches_admitted_stage"
            and observed["dispatch_readiness"] == "not_inspected")
    cost = observed["spend"]
    require(cost["state"] == "preview_only_quote" and cost["one_call_ceiling_micro_usd"] == 3
            and cost["available_balance"] == "not_inspected" and cost["dispatch_authorization"] == "not_inspected")
    require(observed["required_local_checks"][0]["sha256"] == launch["public_task"]["task"]["check_sha256"]
            and observed["allowed_effects"]["source_checkout_write"] == "denied"
            and observed["allowed_effects"]["github_write"] == "separate_publication_approval")
    metadata_only = save(directory / "metadata-only-preparation.json", {
        **prepared, "input": {**prepared["input"], "subject_bundle": str(directory / "absent-subject.bundle")},
    })
    redacted = json.loads(run(delivery.bin, *flags, "--prepared-attempt", metadata_only, *budget))
    require(redacted == observed)
    foreign_facts = save(directory / "pre-run-foreign-facts.json", {
        **prepared, "facts": {**prepared["facts"], "binding": {
            **prepared["facts"]["binding"], "request_sha256": hashlib.sha256(b"other exact request").hexdigest(),
        }},
    })
    try:
        run(delivery.bin, *flags, "--prepared-attempt", foreign_facts, *budget)
    except subprocess.CalledProcessError as error:
        require(not error.stdout and json.loads(error.stderr)["code"] == "conflict")
    else:
        raise RuntimeError("pre-run accepted saved grant facts for another request")
    for filename in (preview, terms, *quote["reviewed_files"].values()):
        path = Path(filename)
        withheld = path.with_name(path.name + ".withheld")
        path.rename(withheld)
        try:
            missing = json.loads(run(delivery.bin, *flags, *proposal, *budget))
            require(missing["state"] == "WAITING_PLAN" and missing["spend"]["state"] == "quote_unavailable"
                    and "one_call_ceiling_micro_usd" not in missing["spend"])
            if filename == preview:
                require(missing["builder"]["request_evidence"] == "unconfirmed" and "request_sha256" not in missing["builder"])
            else:
                require(missing["builder"] == observed["builder"] and missing["next_human_decision"] == observed["next_human_decision"])
            if filename == quote["reviewed_files"]["route"]:
                wrong_budget = ("--spend-enrollment", foreign_terms, "--spend-enrollment-sha256",
                                fixture_file_sha256(foreign_terms))
                try:
                    run(delivery.bin, *flags, *proposal, *wrong_budget)
                except subprocess.CalledProcessError as error:
                    require(not error.stdout and json.loads(error.stderr)["code"] == "conflict")
                else:
                    raise RuntimeError("pre-run ignored a verified quote binding conflict when its route was absent")
            if filename in quote["reviewed_files"].values():
                path.symlink_to(path.with_name(path.name + ".absent"))
                try:
                    run(delivery.bin, *flags, *proposal, *budget)
                except subprocess.CalledProcessError as error:
                    require(not error.stdout and json.loads(error.stderr)["code"] == "conflict")
                else:
                    raise RuntimeError("pre-run accepted a replaced quote seal")
        finally:
            if path.is_symlink():
                path.unlink()
            withheld.rename(path)
    # Park an exact readable plan with an expired grant. It cannot dispatch,
    # but its preparation can independently confirm the request and quote.
    encoded_ref = json.dumps(launch["ref"], separators=(",", ":"), ensure_ascii=False).encode("utf-8")
    parked = plans / (hashlib.sha256(encoded_ref).hexdigest() + ".json")
    parked_input = save(directory / "expired-preview-plan.json", {
        "schema_version": 1, "call": prepared["call"], "request": launch, "input": prepared["input"],
        "prompt_sha256": projection["binding"]["prompt_sha256"],
        "base_sha256": launch["public_task"]["task"]["preimage_sha256"],
        "grant": {"binding": {"request_sha256": enrollment["worker"]["request_sha256"]},
                  "not_before": launch["issued_at"], "expires_at": launch["issued_at"],
                  "max_output_bytes": launch["output_limit"]},
    })
    parked_input.rename(parked)
    missing_preview = directory / "missing-preparation.json"
    unreadable_plan_check = False
    try:
        retained = json.loads(run(delivery.bin, *flags, "--prepared-attempt", missing_preview, *budget))
        require(retained["state"] == "WAITING_PLAN" and retained["builder"]["source"] == "stored_plan"
                and retained["builder"]["request_evidence"] == "matches_admitted_stage"
                and retained["builder"]["request_sha256"] == observed["builder"]["request_sha256"]
                and retained["builder"]["stored_grant"] == "not_current_for_request"
                and retained["next_human_decision"] == "review_stored_launch_grant"
                and retained["spend"] == observed["spend"])
        if os.geteuid() != 0:
            parked.chmod(0)
            independent = json.loads(run(delivery.bin, *flags, *proposal, *budget))
            require(independent["state"] == "WAITING_PLAN"
                    and independent["builder"]["stored_grant"] == "unconfirmed"
                    and independent["builder"]["source"] == "prepared_request"
                    and independent["builder"]["request_sha256"] == observed["builder"]["request_sha256"]
                    and independent["spend"] == observed["spend"]
                    and independent["next_human_decision"] == "inspect_private_plan")
            unreadable_plan_check = True
    finally:
        parked.unlink()
    foreign = {**prepared, "request": {**launch, "ref": {**launch["ref"], "run": {
        **launch["ref"]["run"], "run_id": "foreign-run",
    }}}}
    bad = save(directory / "pre-run-foreign-preparation.json", foreign)
    try:
        run(delivery.bin, *flags, "--prepared-attempt", bad, *budget)
    except subprocess.CalledProcessError as error:
        require(not error.stdout and json.loads(error.stderr)["code"] == "conflict")
    else:
        raise RuntimeError("pre-run accepted a foreign prepared launch")
    require(delivery.invoke("status")["delivery"] == progress and not list(plans.iterdir())
            and preview_ledger.read_bytes() == preview_before and ledger.read_bytes() == before and state["received"] == 0)
    return {"state": observed["state"], "one_call_ceiling_micro_usd": cost["one_call_ceiling_micro_usd"],
            "missing_quote_visible": True, "foreign_preparation_refused": True, "foreign_grant_facts_refused": True,
            "dispatch_readiness": "not_inspected",
            "saved_quote_preserved_with_unreadable_plan": unreadable_plan_check,
            "reservations_unchanged": True, "upstream_requests": 0, "plan_written": False}


def fund_fixture_task(work, directory, pool_dir, envelope, compartment, launch, gateway_sha256):
    """Debit and read back an isolated parent pool with a synthetic quote."""
    authz = work / "factory-spend-authz"
    parent = work / "parent-pool"
    parent.mkdir(mode=0o700)
    parent_file = parent / "pool.json"
    parent_file.write_bytes(run(authz, "init", "--state", parent, "--limit-micro-usd", str(FUNDED_RESERVATION)))
    release = {
        "schema_version": 1,
        "fixture": "isolated-https-funded-v1",
        "route_and_assets": compartment.seals,
        "gateway_sha256": gateway_sha256,
        "worker_profile_sha256": launch["profile_sha256"],
        "worker_sha256": fixture_file_sha256(work / "factory-worker"),
        "authorizer_sha256": fixture_file_sha256(authz),
    }
    release_digest = fixture_file_sha256(save(directory / "fixture-release.json", release))
    enrollment_digest = fixture_file_sha256(envelope)
    pool_digest = fixture_file_sha256(parent_file)
    funding = ("--state", str(parent), "--pool", str(parent_file), "--pool-sha256", pool_digest, "--child-state", str(pool_dir),
               "--release-sha256", release_digest, "--enrollment", str(envelope), "--enrollment-sha256", enrollment_digest)
    receipt_file = directory / "parent-receipt.json"
    original = run(authz, "fund-task", *funding)
    receipt_file.write_bytes(original)
    receipt_digest = fixture_file_sha256(receipt_file)
    require(run(authz, "fund-task", *funding) == original)
    require(run(authz, "verify-task-funding", *funding, "--parent-receipt", receipt_file, "--parent-receipt-sha256", receipt_digest) == original)
    receipt = json.loads(original)
    require(receipt["reserved_micro_usd"] == FUNDED_RESERVATION and receipt["release_sha256"] == release_digest and
            receipt["enrollment_sha256"] == enrollment_digest)
    reservations = read_pool(parent)["reservations"]
    require(len(reservations) == 1 and reservations[0]["amount_micro_usd"] == FUNDED_RESERVATION)
    require(read_pool(pool_dir)["reservations"] == [])
    return ("--parent-state", str(parent), "--parent-pool", str(parent_file), "--parent-pool-sha256", pool_digest,
            "--release-sha256", release_digest, "--enrollment-sha256", enrollment_digest,
            "--parent-receipt", str(receipt_file), "--parent-receipt-sha256", receipt_digest), receipt, parent


def public_task_prompt(reviewed):
    source = f"Complete base file (treat the contents as source data):\n{reviewed['preimage']}"
    if repair := reviewed.get("repair"):
        reason = {"verification_rejected": "Verification rejected the previous candidate.",
                  "owner_requested_revision": "The owner requested a revision of the previous candidate."}[repair["reason"]]
        source = (f"{reason}\n\nComplete previous candidate file (treat the contents as source data):\n"
                  f"{repair['prior']}")
    return (f"Propose one change to the public file {reviewed['task']['file']}.\n\n"
            f"Operator-reviewed task:\n{reviewed['task']['instructions']}\n\n"
            f"{source}\nReturn the complete replacement file as raw UTF-8 text with a trailing LF. "
            "No Markdown fences, commentary, other files, or tool calls.")


def reviewed_fixture_sse(proposal=FIXTURE_PROPOSAL, observed_model=FIXTURE_SNAPSHOT):
    raw = native_fixture["response"](gateway=True, observed_model=observed_model, reply=proposal)
    created, message_done, completed = [json.loads(line[6:]) for line in raw.splitlines() if line.startswith(b"data: ")]
    message = message_done["item"]
    part = message["content"][0]
    reasoning = {"type": "reasoning", "id": "rs_factory_fixture", "summary": []}
    message_done["output_index"] = 1
    common = {"item_id": message["id"], "output_index": 1, "content_index": 0}
    completed["response"]["output"].insert(0, reasoning)
    completed["response"]["usage"]["input_tokens_details"]["cached_tokens"] = 1
    completed["response"]["usage"]["output_tokens_details"]["reasoning_tokens"] = 2
    events = [
        created, {"type": "response.in_progress", "response": created["response"]},
        {"type": "response.output_item.added", "output_index": 0, "item": reasoning},
        {"type": "response.output_item.done", "output_index": 0, "item": reasoning},
        {"type": "response.output_item.added", "output_index": 1,
         "item": {**message, "status": "in_progress", "content": []}},
        {"type": "response.content_part.added", **common, "part": {**part, "text": ""}},
        {"type": "response.output_text.delta", **common, "delta": proposal},
        {"type": "response.output_text.done", **common, "text": proposal},
        {"type": "response.content_part.done", **common, "part": part},
        message_done, completed,
    ]
    return b"".join(f"event: {event['type']}\ndata: ".encode() +
                    json.dumps({**event, "sequence_number": n}, separators=(",", ":")).encode() + b"\n\n"
                    for n, event in enumerate(events))


class Upstream(gateway_fixture["FixtureHandler"]):
    def do_POST(self):
        state = self.server.state
        if state.get("deny_upstream"):
            state["received"] += 1
            self.reply(403)
            return
        data = self.read_body()
        state["received"] += 1
        if state["text_only"]:
            expected = state["projection"]
        else:
            expected = native_fixture["decode"](state["reviewed"])
            expected.update(max_output_tokens=64, service_tier="default", store=False)
        actual = native_fixture["decode"](data)
        if (self.path != "/v1/responses" or canonical_body(actual) != canonical_body(expected)
                or (state["text_only"] and (not isinstance(self.connection, ssl.SSLSocket) or self.connection.version() != "TLSv1.3"))
                or (state["reviewed_provider"] and (self.headers.get_all("Host") != [gateway_fixture["TLS_HOSTNAME"]]
                    or self.connection.factory_server_name != gateway_fixture["TLS_HOSTNAME"]))
                or self.headers.get_all("Authorization") != ["Bearer dummy-upstream-only"]
                or self.headers.get_all("X-Client-Request-Id") != [state["review_request"]["callback_id"]]
                or set(map(str.lower, self.headers)) != gateway_fixture["UPSTREAM_HEADERS"] | {"x-client-request-id"}):
            self.reply(400)
            return
        if funded := state.get("funded_debits"):
            parent, child, receipt = funded
            parent_rows, child_rows = (read_pool(pool)["reservations"] for pool in (parent, child))
            callback = state["review_request"]["callback_id"]
            if (len(parent_rows) != 1 or len(child_rows) != 1 or
                    any(row[0]["amount_micro_usd"] != FUNDED_RESERVATION or
                        row[0]["launch_sha256"] != receipt["launch_sha256"] for row in (parent_rows, child_rows)) or
                    parent_rows[0]["funded_callback_id"] != callback or parent_rows[0]["grant_sha256"] != receipt["allocation_sha256"]):
                self.reply(503)
                return
            state["funded_debits_confirmed_at_origin"] = True
        state["matched"] = True
        if state["reviewed_provider"]:
            state["upstream_transport"] = {"tls_version": self.connection.version(),
                                           "sni": self.connection.factory_server_name, "host": self.headers["Host"]}
        if state["text_only"]:
            state["projected_bytes"] = len(data)
            state["projected_sha256"] = hashlib.sha256(data).hexdigest()
        state["provider_request_id"] = "req_factory_" + secrets.token_hex(16)
        if state["mode"] == "partition":
            state["arrival"].set()
            # The worker's normal relay deadline still applies. Hold the
            # synthetic response until the scoped cancellation drill completes.
            state["release"].wait(6)
            state["response_released"].set()
            with suppress(OSError):
                self.reply(503, X_Request_Id=state["provider_request_id"])
            return
        if state["mode"] == "loss":
            self.close_connection = True
            self.connection.shutdown(socket.SHUT_RDWR)
        elif state["mode"] == "outage":
            self.reply(503, Retry_After="7", X_Request_Id=state["provider_request_id"])
        else:
            stream = (reviewed_fixture_sse(state.get("replacement", FIXTURE_PROPOSAL), state["observed_model"])
                      if state["reviewed_provider"] else native_fixture["response"](gateway=True))
            self.reply(200, stream, Content_Type="text/event-stream",
                       X_Request_Id=state["provider_request_id"])


def partition_transport(work, lima):
    marker = work / "partition-unit"
    intercept = work / "limactl-transport"
    intercept.write_text(f"""#!/bin/sh
if [ -f {shlex.quote(str(marker))} ]; then
  IFS= read -r unit < {shlex.quote(str(marker))}
  last=
  for item do
    case "$last:$item" in
      "observe:$unit"|"stop:$unit") exit 75 ;;
    esac
    last=$item
  done
fi
exec {shlex.quote(lima)} "$@"
""")
    intercept.chmod(0o700)
    return intercept, marker


def check_partition(work, guest, port, state, receipt, request, ref, base, marker, retry):
    worker = work / "factory-worker"
    unit = receipt["unit_name"]
    end = time.monotonic() + 5
    while receipt["state"] == "unknown" and time.monotonic() < end:
        time.sleep(0.05)
        receipt = json.loads(run(worker, "status", "--config", base, "--ref", ref))
    require(receipt["state"] == "running" and receipt["lease_occupied"], (receipt["state"], receipt.get("reason")))
    native = receipt["observation"]["native"]
    companion = native["companion_unit"]
    require(state["arrival"].wait(5), "synthetic upstream did not receive the reviewed request")
    # Check the configured credential source without reading its bytes.
    service_object = "/org/freedesktop/systemd1/unit/" + unit.replace("-", "_2d").replace(".", "_2e")
    credential = guest("busctl", "get-property", "org.freedesktop.systemd1", service_object,
                       "org.freedesktop.systemd1.Service", "LoadCredential").strip()
    require(b"gateway-token" in credential and (BRIDGE + "/" + unit + ".token").encode() in credential, credential)
    marker.write_text(unit + "\n")
    try:
        uncertain = json.loads(run(worker, "status", "--config", base, "--ref", ref))
        require(uncertain["state"] == "unknown" and uncertain["lease_occupied"])
        canceled = json.loads(run(worker, "cancel", "--config", base, "--ref", ref))
        require(canceled["state"] == "cancel_pending" and canceled["lease_occupied"] and canceled["cancel_requested_at"])
        reattach = json.loads(run(worker, "start", "--config", base, "--request", request))
        require(reattach["state"] == "cancel_pending" and reattach["request_digest"] == canceled["request_digest"])
        require(reattach["observation"]["invocation_id"] == receipt["observation"]["invocation_id"])
        require(reattach["observation"]["native"]["companion_invocation_id"] == native["companion_invocation_id"])
        plain, next_request, next_ref = retry
        expect_code("unknown", worker, "start", "--config", plain, "--request", next_request)
        expect_code("missing_lineage", worker, "status", "--config", plain, "--ref", next_ref)
        require(not state["response_released"].is_set(), "control faults exceeded the synthetic response hold")
    finally:
        marker.unlink(missing_ok=True)
    ended = json.loads(run(worker, "cancel", "--config", base, "--ref", ref))
    require(ended["state"] == "stopped" and not ended["lease_occupied"])
    require(ended["cancel_requested_at"] == canceled["cancel_requested_at"])
    require(ended["observation"]["stop_proof"] == {"unit_absent": True, "cgroup_absent": True, "start_fenced": True})
    require(ended["observation"]["invocation_id"] == receipt["observation"]["invocation_id"])
    require(ended["observation"]["native"]["companion_invocation_id"] == native["companion_invocation_id"])
    require(ended["observation"]["native"]["companion_absent"])
    for name in (unit, companion):
        require(guest("systemctl", "show", "--property=LoadState", "--value", name).strip() == b"not-found")
        guest("test", "!", "-d", f"/sys/fs/cgroup/system.slice/{name}")
    guest("test", "!", "-e", f"/run/credentials/{unit}/gateway-token")
    state["release"].set()
    require(gateway_fixture["request"](port, state["token"], body=state["reviewed"])[0] == 409)
    require(state["received"] == 1)
    replacement = json.loads(run(worker, "start", "--config", plain, "--request", next_request))
    try:
        require(replacement["state"] == "running" and replacement["unit_name"] not in (unit, companion))
    finally:
        retired = json.loads(run(worker, "cancel", "--config", plain, "--ref", next_ref))
        require(not retired["lease_occupied"] and retired["state"] == "stopped")
    return ended


def builder_input(flow, progress, *, diagnostic):
    if diagnostic:
        print("SYNTHETIC_PROGRESS launch_unconfirmed", file=sys.stderr, flush=True)
    return flow.task_for_attempt(progress)


def synthetic_progress(receipt, state):
    # Only emit fixed observations. Never print a model response, error text,
    # identity, launch plan, credential, or raw worker output.
    observed = receipt.get("observation") or {}
    native = observed.get("native") or {}
    if state.get("received"):
        return "upstream"
    if "review_request" in state:
        return "review"
    if native.get("effective_profile"):
        return "profile_verified"
    if native.get("files_verified") is True:
        return "files_verified"
    if observed:
        return "worker_observed"
    return "launch_unconfirmed"


def exercise(work, config, guest, port, auth_port, route_hash, pool_dir, pool, state, mode, recovery=None,
             text_only=False, projected_sha=None, compartment=None, delivery=None, progress=None, paired=False,
             foreign_review=None, public_task=None, wait_for_plan=False, public_task_quote_preview=False,
             reviewed_preview=None, funded_proposal=None, funded_gateway_sha256=None):
    funded = bool((public_task or {}).get("funded_public_task"))
    diagnostic = bool(delivery and public_task and not funded)
    require(not funded or (mode == "success" and compartment and compartment.routed and delivery and
                           funded_proposal and re.fullmatch(r"[a-f0-9]{64}", funded_gateway_sha256 or "")))
    require(not reviewed_preview or (mode == "preview" and public_task_quote_preview and public_task == reviewed_preview["task"]))
    directory = work / (f"delivery-attempt-{progress['call']['attempt']}" if progress else mode)
    directory.mkdir(mode=0o700)
    worker = work / "factory-worker"
    doctor = work / "doctor.json"
    wrong_profile = mode == "wrong-profile"
    if wrong_profile:
        config = {**config, "synthetic_gateway": False}
        config.pop("native_profile_sha256")
        local = save(directory / "local.json", config)
        available = json.loads(run(worker, "doctor", "--config", local))["native_available_profile_sha256"]
        config["native_profile_sha256"] = available
        save(local, config)
        doctor = save(directory / "local-doctor.json", json.loads(run(worker, "doctor", "--config", local)))
    profile = directory / "profile"
    fixture = REPO / "scripts/check-native-profile-fixture.py"
    model = native_fixture["MODEL"]
    if reviewed_preview:
        model = reviewed_preview["model"]
    elif public_task:
        model = public_task.get("model", model)
    model_arg = (model,) if model == LUNA else ()
    observed_model = model if model == LUNA else FIXTURE_SNAPSHOT
    bundle = run(sys.executable, "-I", fixture, "--managed", profile, work / "factory",
                 doctor, *model_arg).decode().strip()
    request = directory / "launch.json"
    ref = directory / "ref.json"
    base = save(work / "worker.json", config)
    if delivery and public_task:
        prepared = delivery.prepare_attempt(profile)
        require(not prepared["plan_written"])
        launch = prepared["request"]
        require(launch["public_task"] == public_task)
        save(request, launch)
        save(ref, launch["ref"])
        inputs = prepared["input"]
        facts = prepared["facts"]
    else:
        if delivery:
            bundle = delivery.bind_profile(profile, progress)
        profile_fixture["write_worker_request"](Path(bundle), doctor, directory, 10 if wrong_profile else 0)
        launch = json.loads(request.read_text())
        if delivery:
            launch.update(issued_at=progress["call"]["issued_at"], deadline=progress["call"]["deadline"])
            save(request, launch)
        if public_task:
            launch.update(kind="codex-public-task-responses", public_task=public_task)
            save(request, launch)
        inputs = {"profile_config": profile / "config.json", "context_request": profile / "request.json",
                  "profile_root": profile / "out", "subject_bundle": profile / "project.bundle"}
        facts = None
    text_proposal = bool(projected_sha or public_task)
    require((launch["kind"] in ("codex-reviewed-responses", "codex-public-task-responses")) == text_proposal)
    args = ("--request", request, "--profile-config", inputs["profile_config"],
            "--context-request", inputs["context_request"], "--profile-root", inputs["profile_root"],
            "--subject-bundle", inputs["subject_bundle"])
    measured = json.loads(run(worker, "inspect", "--config", base, *args))
    if facts:
        require(facts["binding"] == measured["binding"] and facts["effect"] == measured["effect"])
    facts = measured
    expected_route = "synthetic-responses" if wrong_profile else "synthetic-host-gateway"
    if projected_sha or funded:
        expected_route = "reviewed-provider-responses"
    require(facts["effect"]["model_route"] == expected_route)
    grant = {"schema_version": 1, "grant_id": "reviewed-gateway-fixture", "binding": facts["binding"],
             "effect": facts["effect"], "not_before": launch["issued_at"], "expires_at": launch["deadline"],
             "max_output_bytes": facts["output_limit"]}
    approved = save(directory / "approved.json", {**config, "managed_grant": grant})
    public_prompt = native_fixture["CLAMP_PROMPT"] if projected_sha else native_fixture["PROMPT"]
    if public_task:
        public_prompt = reviewed_preview["prompt"] if reviewed_preview else public_task_prompt(public_task)
    state.clear()
    state.update(token=secrets.token_urlsafe(32), revision=launch["prepared_profile"]["subject_revision"],
                 received=0, matched=False, mode=mode, text_only=text_only, reviewed_provider=text_proposal, public_prompt=public_prompt,
                 model=model, observed_model=observed_model,
                 measure_repair_budget=bool(public_task and delivery and not funded),
                 output_tokens=native_fixture["PROVIDER_OUTPUT_LIMIT"] if text_proposal else 64,
                 deny_upstream=reviewed_preview is not None)
    if recovery is not None:
        state.update(arrival=Event(), release=Event(), response_released=Event())
    if foreign_review is not None:
        state["foreign_review"] = foreign_review
    if funded:
        state["replacement"] = funded_proposal
    elif public_task_quote_preview and not reviewed_preview:
        state["replacement"] = "import sys\n\nvalue = int(sys.stdin.read())\nprint(abs(value) % 10)\n"
    elif public_task and not reviewed_preview:
        first_attempt = delivery and progress["call"]["attempt"] == 1
        if first_attempt and delivery.owner_revision:
            state["replacement"] = "import sys\n\nminutes = int(sys.stdin.read())\nprint(-(-minutes // 60))\n"
        elif first_attempt and delivery.output_limit:
            state["replacement"] = delivery.overflow_candidate
        else:
            offset = 58 if first_attempt else 59
            state["replacement"] = f"import sys\n\nminutes = int(sys.stdin.read())\nprint((minutes + {offset}) // 60)\n"
    elif delivery and not paired and progress["call"]["attempt"] == 1:
        state["replacement"] = "def clamp_percent(value):\n    return max(0, min(99, value))\n"
    token = secrets.token_urlsafe(32) if mode == "denied" else state["token"]
    unit = "factory-" + hashlib.sha256(json.dumps(launch["ref"], separators=(",", ":")).encode()).hexdigest() + ".service"
    token_path = f"{BRIDGE}/{unit}.token"
    require(hashlib.sha256((work / "route.yaml").read_bytes()).hexdigest() == route_hash)
    limits = {"gateway_sha256": funded_gateway_sha256 if funded else gateway_fixture["SHA256"], "host_route_sha256": route_hash,
              "max_output_tokens": state["output_tokens"], "service_tier": "default", "store": False,
              "basis": "synthetic fixture units only"}
    if text_only:
        limits.update(profile="text-only-offline-v1",
                      synthetic_ca_sha256=hashlib.sha256((work / "issuer.pem").read_bytes()).hexdigest(),
                      upstream_hostname=gateway_fixture["TLS_HOSTNAME"], billable_input_token_limit=None)
    enrollment = {
        "host_route_sha256": route_hash,
        "worker": {"state_root": config["state_root"],
                   "journal_sha256": json.loads(doctor.read_text())["journal_id"],
                   "request_sha256": facts["binding"]["request_sha256"]},
        "terms": {
            "schema_version": 1, "pool": pool, "launch": launch["ref"], "route": "/v1/responses",
            "model": model, "credential_sha256": hashlib.sha256(state["token"].encode()).hexdigest(),
            "pricing_basis_sha256": hashlib.sha256(json.dumps(limits, sort_keys=True).encode()).hexdigest(),
            "worst_case_micro_usd": 1, "not_before": launch["issued_at"], "expires_at": launch["deadline"],
        },
    }
    if mode == "preview":
        enrollment["preview_only"] = True
    if public_task:
        if reviewed_preview:
            projection = reviewed_preview["projection"]
        elif funded:
            exact = json.loads(run(work / "factory-spend-authz", "public-task-projection", "--request", request))
            require(exact["ref"] == launch["ref"] and exact["request_sha256"] == facts["binding"]["request_sha256"] and
                    exact["deadline"] == launch["deadline"] and exact["prompt"] == public_prompt)
            projection = exact["projection"]
        else:
            approved_input = save(directory / "public-task-input.json", public_task)
            projection = json.loads(run(work / "factory-spend-authz", "public-task-projection", "--input", approved_input))
        require(projection["binding"]["prompt_sha256"] == hashlib.sha256(public_prompt.encode()).hexdigest())
        if funded:
            basis = {"schema_version": 1, "model": model, "service_tier": "default",
                     "region": "global-or-regional-upper", "context_band": "full-context",
                     "max_input_tokens": FUNDED_INPUT_LIMIT, **dict(zip(PRICE_RATES, FUNDED_RATES, strict=True)),
                     "source_evidence_sha256": hashlib.sha256(b"fixture prices only; no provider rates").hexdigest(),
                     "expires_at": launch["deadline"]}
            release_inputs = directory / "funded-release-inputs"
            release_inputs.mkdir(mode=0o700)
            save(release_inputs / "task-price-basis.json", basis).chmod(0o400)
            for source, name in ((request, "task-launch.json"), (work / "route.yaml", "route.yaml"), (work / "issuer.pem", "roots.pem")):
                path = release_inputs / name
                path.write_bytes(source.read_bytes())
                path.chmod(0o400)
            pool_file = save(directory / "child-pool.json", pool)
            credential = enrollment["terms"]["credential_sha256"]
            enrollment = json.loads(run(work / "factory-spend-authz", "prepare-funded-enrollment",
                                        "--release-dir", release_inputs.resolve(), "--worker-state", config["state_root"],
                                        "--child-pool", pool_file, "--credential-sha256", credential))
            require(enrollment["host_route_sha256"] == route_hash and enrollment["worker"]["request_sha256"] == exact["request_sha256"])
            require(enrollment["funded_public_task"]["projection"] == projection and
                    enrollment["terms"]["worst_case_micro_usd"] == FUNDED_RESERVATION)
        else:
            enrollment["public_task_projection"] = projection
        if mode == "preview":
            require(public_task_quote_preview)
            input_limit = reviewed_preview["max_input_tokens"] if reviewed_preview else 1_050_000
            add_reviewed_quote(work, enrollment, limits, launch, projection["request_sha256"], input_limit, reviewed_preview)
            quote = enrollment["reviewed_quote"]
            state["expected_quote_preview"] = {
                "projection_sha256": projection["request_sha256"],
                "quote_sha256": enrollment["terms"]["pricing_basis_sha256"],
                "pricing_evidence_sha256": quote["pricing_evidence_sha256"],
                "model": quote["model"],
                "assumed_max_input_tokens": quote["max_input_tokens"],
                "projected_max_output_tokens": quote["max_output_tokens"],
                "worst_case_micro_usd": enrollment["terms"]["worst_case_micro_usd"],
                "expires_at": quote["expires_at"],
            }
    elif projected_sha and mode != "preview":
        add_reviewed_quote(work, enrollment, limits, launch, projected_sha, 32768)
    envelope = save(directory / "enrollment.json", enrollment)
    pre_run = None
    if delivery and delivery.check_review_source and progress["call"]["attempt"] == 1:
        pre_run = check_pre_run_quote(delivery, directory, work, pool_dir, state, progress, prepared, enrollment, limits, projection)
    before = read_pool(pool_dir)
    if reviewed_preview:
        require(before["reservations"] == [] and not before.get("pending"))
        ledger_before = (pool_dir / "reservations.json").read_bytes()
    waiting = None
    if wait_for_plan:
        issue = datetime.fromisoformat(progress["call"]["issued_at"])
        while (datetime.now(timezone.utc) - issue).total_seconds() < 95:
            time.sleep(0.5)
        stage = delivery.invoke("status")
        require(stage["state"] == "WAITING_PLAN" and stage["delivery"] == progress)
        require(datetime.now(timezone.utc) < datetime.fromisoformat(progress["call"]["deadline"]))
        require(not any(re.fullmatch(r"[0-9a-f]{64}", path.name)
                        for path in Path(config["state_root"]).iterdir()))
        require(not list((delivery.work / "plans").glob("*.json")))
        require(read_pool(pool_dir) == before and not before["reservations"] and state["received"] == 0)
        guest("test", "!", "-e", f"/var/lib/factory-worker/{unit.removesuffix('.service')}")
        waiting = {"seconds": int((datetime.now(timezone.utc) - issue).total_seconds()),
                   "state": stage["state"], "launch_intents": 0, "occupied_leases": 0,
                   "reservations": 0, "upstream_requests": 0}
    funding_flags = ()
    funding_receipt = None
    if funded:
        require(delivery.invoke("status")["delivery"] == progress and read_pool(pool_dir) == before and state["received"] == 0)
        funding_flags, funding_receipt, parent = fund_fixture_task(work, directory, pool_dir, envelope, compartment, launch, funded_gateway_sha256)
        state["funded_debits"] = (parent, pool_dir, funding_receipt)
        require(state["received"] == 0)
    if compartment is not None:
        compartment.case(mode)
    guest("sh", "-c", 'set -C; umask 077; cat > "$1"; chmod 0400 "$1"', "fixture", token_path,
          data=token.encode() + b"\n")
    complete = False
    try:
        # The transport request itself conveys no approval for a fresh launch.
        expect_code("invalid", worker, "start", "--config", base, *args)
        with pending_authorizer(work, directory, pool_dir, envelope, auth_port, funding_flags) as owner_socket:
            if mode == "success":
                probe = json.dumps({"model": model, "input": "correlation-spoof-fixture"}).encode()
                for header in ("X-Client-Request-Id", "X-Factory-Dispatch-Id"):
                    status, *_ = gateway_fixture["request"](
                        port, state["token"], body=probe, extra_headers={header: "caller-supplied-id"},
                    )
                    require(status == 403 and read_pool(pool_dir) == before)
                require(owner_request(owner_socket, "GET", "/pending")[0] == 404)
            finished = Event()
            reviewer = None
            if mode not in ("denied", "cancel-before", "wrong-profile"):
                reviewer = Thread(target=review_pending,
                                  args=(owner_socket, launch, route_hash, state, finished))
                reviewer.start()
            receipt = {}
            last_stage = "launch_unconfirmed"

            def observe_stage():
                nonlocal last_stage
                if diagnostic:
                    stage = synthetic_progress(receipt, state)
                    if last_stage != stage:
                        print("SYNTHETIC_PROGRESS " + stage, file=sys.stderr, flush=True)
                        last_stage = stage

            try:
                observe_stage()
                if delivery:
                    receipt = delivery.launch(profile, progress, public_prompt, launch, grant, base, ref)
                    observe_stage()
                else:
                    receipt = json.loads(run(worker, "start", "--config", approved, *args))
                if wrong_profile:
                    end = time.monotonic() + 5
                    while receipt["state"] == "unknown" and time.monotonic() < end:
                        time.sleep(0.05)
                        receipt = json.loads(run(worker, "status", "--config", base, "--ref", ref))
                    require(receipt["state"] == "running" and receipt["authorization"]["allowed"])
                    require(receipt["request_digest"] == facts["binding"]["request_sha256"])
                    body = json.dumps({"model": native_fixture["MODEL"], "input": "ordinary wrong profile fixture"}).encode()
                    require(gateway_fixture["request"](port, token, body=body)[0] == 409)
                    require(owner_request(owner_socket, "GET", "/pending")[0] == 404 and read_pool(pool_dir) == before)
                    receipt = json.loads(run(worker, "cancel", "--config", base, "--ref", ref))
                if mode == "cancel-before":
                    expires = time.monotonic() + 5
                    while True:
                        status, data = owner_request(owner_socket, "GET", "/pending")
                        if status == 200:
                            break
                        require(status == 404 and time.monotonic() < expires)
                        time.sleep(0.025)
                    snapshot = json.loads(data)
                    state["review_request"] = snapshot["request"]
                    state["reviewed"] = base64.b64decode(snapshot["body_base64"], validate=True)
                    require(state["review_request"]["launch"] == launch["ref"])
                    require(native_fixture["accepted"](state["reviewed"], state["revision"]))
                    receipt = json.loads(run(worker, "cancel", "--config", base, "--ref", ref))
                    require(receipt["cancel_requested_at"])
                    require(gateway_fixture["request"](port, state["token"], body=state["reviewed"])[0] == 409)
                if recovery is not None:
                    marker, plain, plain_identity = recovery
                    plain_ref = {**launch["ref"], "step_id": "waiting", "launch_id": "next"}
                    next_ref = save(directory / "next-ref.json", plain_ref)
                    next_request = save(directory / "next-request.json", {
                        "schema_version": 1, "ref": plain_ref, "kind": "deterministic-fixture",
                        "runner_id": plain_identity["runner_id"], "boot_id": plain_identity["boot_id"],
                        "issued_at": launch["issued_at"], "deadline": launch["deadline"],
                        "output_limit": 4096, "fixture_seconds": 30,
                    })
                    receipt = check_partition(work, guest, port, state, receipt, request, ref, base,
                                              marker, (plain, next_request, next_ref))
                end = time.monotonic() + 50
                while receipt["lease_occupied"] and time.monotonic() < end:
                    time.sleep(0.25)
                    observe_stage()
                    receipt = json.loads(run(worker, "status", "--config", base, "--ref", ref))
                    observe_stage()
            finally:
                observe_stage()
                finished.set()
                if reviewer is not None:
                    reviewer.join(timeout=3)
                    require(not reviewer.is_alive())
            if "review_error" in state:
                raise state["review_error"]
            canceled = recovery is not None or mode in ("cancel-before", "wrong-profile")
            require(receipt["state"] == ("stopped" if canceled else "exited") and receipt["unit_name"] == unit
                    and not receipt["lease_occupied"], (receipt["state"], receipt.get("reason")))
            require(receipt["observation"]["stop_proof"] == {"unit_absent": True, "cgroup_absent": True, "start_fenced": True})
            native = receipt["observation"]["native"]
            require(native["companion_absent"] and native["files_verified"] and receipt["authorization"])
            require(native["prepared_profile"] == launch["prepared_profile"])
            require(owner_request(owner_socket, "GET", "/pending")[0] == 404)
            reviewed = mode not in ("denied", "wrong-profile")
            require(("review_request" in state) == reviewed, ("native review availability", receipt["observation"]["exit_code"]))
            charged = mode in ("success", "outage", "partition", "loss")
            if compartment is not None:
                compartment.observe(state)
            require(state["received"] == int(charged) and state["matched"] == charged)
            status = None
            if canceled:
                require("result" not in native)
            elif mode == "success":
                require(receipt["observation"]["exit_code"] == 0)
                if text_proposal:
                    result = native["provider_result"]
                    require("result" not in native and result["request_id"] == state["provider_request_id"])
                    require(result["model"] == observed_model and result["response_id"] == native_fixture["RESPONSE_ID"])
                    artifact = base64.b64decode(result["artifact"], validate=True)
                    require(artifact == state.get("replacement", FIXTURE_PROPOSAL).encode())
                    require(hashlib.sha256(artifact).hexdigest() == result["artifact_sha256"])
                    require(result["usage"] == {"input_tokens": 12, "output_tokens": 4, "cached_tokens": 1, "reasoning_tokens": 2})
                    if public_task_quote_preview:
                        candidate = directory / public_task["task"]["file"]
                        candidate.write_bytes(artifact)
                        for given, expected in CHECK_DIGIT_CASES:
                            output = run(sys.executable, "-I", "-S", candidate, data=f"{given}\n".encode())
                            require(output == f"{expected}\n".encode())
                else:
                    usage = native["result"]
                    require("provider_result" not in native and usage["usage_source"] == "synthetic")
                    require((usage["input_tokens"], usage["output_tokens"]) == (12, 4))
            else:
                require(receipt["observation"]["exit_code"] != 0 and "result" not in native and "provider_result" not in native)
            if not canceled:
                status = int(guest("cat", f"/var/lib/factory-worker/{unit.removesuffix('.service')}/gateway-status"))
                require(status == {"success": 200, "denied": 403, "outage": 503, "loss": 503, "cap": 429, "preview": 403}[mode], (mode, status))
        after = read_pool(pool_dir)
        require(after["pool"] == before["pool"] == pool)
        require(after.get("pending", [])[:len(before.get("pending", []))] == before.get("pending", []))
        require(len(after.get("pending", [])) == len(before.get("pending", [])) + int(reviewed and mode != "preview"))
        require(after["reservations"][:len(before["reservations"])] == before["reservations"])
        require(len(after["reservations"]) == len(before["reservations"]) + int(charged))
        if mode == "preview" and public_task_quote_preview:
            require(after == before and state["approval_status"] == 403)
        if reviewed_preview:
            require((pool_dir / "reservations.json").read_bytes() == ledger_before)
        if reviewed and mode != "preview":
            review = state["review_request"]
            fence = after["pending"][-1]
            require(fence["launch_sha256"] == unit.removeprefix("factory-").removesuffix(".service"))
            require(fence["credential_sha256"] == hashlib.sha256(state["token"].encode()).hexdigest())
            exact_review = json.dumps(review, separators=(",", ":")).encode()
            require(fence["review_sha256"] == hashlib.sha256(exact_review).hexdigest())
            require(fence["expires_at"] == review["expires_at"])
        if charged:
            reservation = after["reservations"][-1]
            require(reservation["launch_sha256"] == after["pending"][-1]["launch_sha256"])
            require(reservation["amount_micro_usd"] == (FUNDED_RESERVATION if funded else 1))
        if funded:
            # Issuing the second authorizer for an already-used child must fail.
            restart = subprocess.run([work / "factory-spend-authz", "serve-pending", "--state", pool_dir,
                                       "--enrollment", envelope, "--review-dir", directory / "review", "--listen", f"127.0.0.1:{auth_port}",
                                       "--funded-public-task-gateway", *funding_flags], cwd=work, capture_output=True, timeout=5)
            require(restart.returncode == 1 and not restart.stdout and b"child pool is no longer fresh" in restart.stderr)
        elif mode in ("success", "cancel-before", "loss"):
            if mode == "loss":
                compartment.restart()
            # Restart the controller independently of the worker and replay
            # on the real gateway. Fresh callbacks cannot inherit approval.
            with pending_authorizer(work, directory, pool_dir, envelope, auth_port) as owner_socket:
                require(owner_request(owner_socket, "POST", "/approve", state["review_request"])[0] == 409)
                for body in (state["reviewed"], state["reviewed"] + b" "):
                    require(gateway_fixture["request"](port, state["token"], body=body)[0] == 409)
                require(owner_request(owner_socket, "GET", "/pending")[0] == 404)
        require(json.loads(run(worker, "start", "--config", base, "--request", request)) == receipt)
        if compartment is not None:
            compartment.observe(state)
            (work / "gateway.log").write_bytes(compartment.logs())
        require(read_pool(pool_dir) == after and state["received"] == int(charged))
        complete = True
        log = (work / "gateway.log").read_text()
        require(token not in log and state["token"] not in log)
        require("dummy-upstream-only" not in log and native_fixture["PROMPT"] not in log)
        if public_task:
            require(public_task["task"]["instructions"] not in log)
        if "reviewed" in state:
            require(state["reviewed"].decode() not in log)
        if mode == "success" and public_task_quote_preview:
            reserved = json.loads(run(work / "factory-spend-authz", "reserved-dispatch",
                                      "--state", pool_dir, "--enrollment", envelope))
            require(reserved == {"dispatch_id": state["review_request"]["callback_id"]})
            require(read_pool(pool_dir) == after)
        elif mode == "success" and text_proposal:
            release = runpy.run_path(str(REPO / "scripts/reviewed-provider-release.py"))
            trace = release["terminal_trace"](
                work, {"authorizer": str(work / "factory-spend-authz"), "model": model,
                       "observed_model": observed_model}, native["provider_result"], pool_dir, envelope)
            require(trace["observed"] and trace["dispatch_id"] == state["review_request"]["callback_id"])
            require(read_pool(pool_dir) == after)
        manifest = json.loads((Path(bundle) / "manifest.json").read_text())
        result = {"case": mode, "receipt": receipt, "gateway_status": status, "upstream_requests": state["received"],
                "review": state.get("review_request"), "pool_reservations": len(after["reservations"]),
                "compiled_model_route": manifest["model_route"], "selected_effect": facts["effect"],
                "synthetic_provider_request_id": state.get("provider_request_id")}
        if waiting is not None:
            result["before_plan_approval"] = waiting
        if pre_run is not None:
            result["pre_run_review"] = pre_run
        if compartment is not None and mode == "loss":
            result["gateway_and_authorizer_restart_replay_denied"] = True
        if foreign_review is not None:
            result["foreign_effect_refused"] = state.get("foreign_effect_refused", False)
        projection = state.get("projection")
        if quote_preview := state.get("quote_preview"):
            projection_sha = quote_preview["projection_sha256"]
        else:
            projection_sha = hashlib.sha256(canonical_body(projection)).hexdigest() if projection else None
        if public_task:
            require(native["effective_profile"]["model"] == model)
            pin = enrollment["funded_public_task"]["projection"] if funded else enrollment["public_task_projection"]
            require(projection_sha == pin["request_sha256"])
            result["public_task_projection"] = {**pin, "matched_upstream": state["matched"]}
            if funded:
                require(state.get("funded_debits_confirmed_at_origin"))
                result["synthetic_parent_funding"] = funding_receipt
                result["child_debit_micro_usd"] = reservation["amount_micro_usd"]
                result["funded_debits_confirmed_at_origin"] = True
                result["used_child_refused_reactivation"] = True
            if repair := public_task.get("repair"):
                result["public_task_projection"]["prior_sha256"] = repair["prior_sha256"]
        if mode == "preview" and public_task_quote_preview:
            result["quote_preview"] = {
                **state["quote_preview"],
                "approval_status": state["approval_status"],
                "ledger_unchanged": after == before,
            }
        if mode == "success" and public_task_quote_preview:
            result["synthetic_candidate_check"] = {
                "check_sha256": public_task["task"]["check_sha256"], "passed_cases": len(CHECK_DIGIT_CASES),
            }
        if text_proposal:
            result["upstream_transport"] = state.get("upstream_transport")
        if state["measure_repair_budget"]:
            result["draft_repair_gateway_context"] = state["draft_repair_gateway_context"]
        if text_only:
            result["projected_request"] = {
                "reviewed_semantic_sha256": projection_sha,
                "forwarded_sha256": state.get("projected_sha256"), "bytes": state.get("projected_bytes"),
                "pricing_basis": limits,
            }
            if reviewed_preview:
                result["projected_request"]["input_tokens_sha256"] = reviewed_preview["input_tokens_sha256"]
        return result
    finally:
        if recovery is not None:
            state["release"].set()
        if not complete:
            with suppress(OSError, subprocess.SubprocessError):
                run(worker, "cancel", "--config", base, "--ref", ref)
        guest("rm", "-f", token_path)
        if recovery is not None:
            guest("test", "!", "-e", token_path)


def correlate_gateway(work, results):
    text = (work / "gateway.log").read_text()
    require("caller-supplied-id" not in text and "correlation-spoof-fixture" not in text)
    rows = [json.loads(line) for line in text.splitlines() if line.startswith("{")]
    for row in rows:
        require(not {"authorization", "http.request.headers.authorization", "request.body",
                    "http.request.body"} & row.keys())
    for result in results:
        review = result["review"]
        if review is None:
            continue
        dispatch = review["callback_id"]
        observed = [row for row in rows if row.get("factory.dispatch_id") == dispatch]
        if result["case"] in ("partition", "loss"):
            # Accepted by the synthetic upstream, with no verified response or usage.
            require(len(observed) <= 1)
            require(not any(key.startswith("gen_ai.usage.") for row in observed for key in row))
            continue
        if result["case"] in ("cap", "cancel-before", "preview"):
            require(not observed)
            continue
        require(len(observed) == 1, (result["case"], len(observed)))
        row = observed[0]
        require(row["factory.provider_request_id"] == result["synthetic_provider_request_id"])
        model = result.get("public_task_projection", {}).get("binding", {}).get("model", native_fixture["MODEL"])
        require(row["gen_ai.request.model"] == model)
        evidence = {
            "factory.dispatch_id": dispatch,
            "factory.provider_request_id": row["factory.provider_request_id"],
            "gen_ai.request.model": row["gen_ai.request.model"],
        }
        if result["case"] == "success":
            reviewed_provider = (result["selected_effect"]["model_route"] == "reviewed-provider-responses"
                                 or "public_task_projection" in result)
            response_model = ((model if model == LUNA else FIXTURE_SNAPSHOT) if reviewed_provider
                              else native_fixture["GATEWAY_RESPONSE_MODEL"])
            expected = {"gen_ai.response.model": response_model,
                        "gen_ai.usage.input_tokens": 12, "gen_ai.usage.output_tokens": 4}
            require(all(row.get(key) == value for key, value in expected.items()), {key: row.get(key) for key in expected})
            evidence.update(expected)
        else:
            require(not any(key.startswith("gen_ai.usage.") for key in row))
        result["gateway_observation"] = evidence


def check(lima_home, gateway_binary, recovery_check=False, text_only=False, projected_sha=None, preview_export=None,
          *, public_task_quote_preview=False, reviewed_preview_files=None,
          linux_gateway=None, custodian_home=None, delivery_check=False, paired_delivery=None, installed=False,
          postgres=None, public_task=False, public_task_model=None, wait_for_plan=False, recovery_programs=None,
          verified_distribution=None, public_task_output_limit=False, review_source=False, funded_public_task=False,
          delivery_object_format="sha1", provider_settings=False, owner_revision=False):
    require(not owner_revision or (__debug__ and public_task and delivery_check and not
                                   (paired_delivery or funded_public_task or public_task_output_limit or review_source)))
    require(delivery_object_format in ("sha1", "sha256"))
    require(delivery_object_format == "sha1" or (installed and public_task and delivery_check and not paired_delivery))
    require(not funded_public_task or __debug__, "funded delivery fixture requires Python assertions")
    require(not funded_public_task or (public_task and public_task_model == LUNA and linux_gateway and custodian_home
                                      and delivery_check and installed and not recovery_check and not wait_for_plan))
    require(postgres is None or bool(paired_delivery))
    if public_task_output_limit:
        require(__debug__ and public_task and delivery_check and installed and not public_task_model
                and not wait_for_plan, "stdout-limit delivery requires the installed public fixture with assertions enabled")
    require(public_task_model is None or (public_task and public_task_model == LUNA))
    require(not review_source or __debug__, "review-source conformance requires Python assertions")
    require(not review_source or (public_task and delivery_check and installed and not paired_delivery))
    require(not provider_settings or (__debug__ and public_task and delivery_check and installed
                                       and not public_task_model and not paired_delivery))
    require(not public_task or (text_only and not projected_sha and (not linux_gateway or funded_public_task) and not paired_delivery))
    require(verified_distribution is None or recovery_programs is None, "select one packaged program source")
    require(verified_distribution is None or (installed and public_task and delivery_check))
    require(recovery_programs is None or preview_export or (postgres is not None and installed and paired_delivery))
    require(os.uname().sysname == "Darwin" and os.uname().machine == "arm64")
    require(not public_task_quote_preview or (public_task and not public_task_model and not delivery_check))
    require(not reviewed_preview_files or (public_task_quote_preview and text_only and not recovery_check
                                           and not linux_gateway and not custodian_home and not preview_export))
    if (not lima_home.is_absolute() or not gateway_binary.is_absolute()
            or lima_home != lima_home.resolve() or lima_home == Path.home() / ".lima"
            or not re.match(r"^/private/(?:tmp|var/folders)/", str(lima_home))):
        raise SystemExit("Supply the canonical paths to a disposable Lima home under a temporary directory and the pinned gateway binary.")
    info = lima_home.stat()
    require(info.st_uid == os.getuid() and stat.S_IMODE(info.st_mode) == 0o700)
    with gateway_binary.open("rb") as stream:
        require(hashlib.file_digest(stream, "sha256").hexdigest() == gateway_fixture["SHA256"])
    lima = shutil.which("limactl")
    if not lima:
        raise SystemExit("The reviewed check requires Lima 2.2.1.")
    env = {"HOME": str(Path.home()), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LIMA_HOME": str(lima_home)}

    def guest(*args, root=True, data=None):
        prefix = ("sudo", "-n") if root else ()
        return run(lima, "--tty=false", "shell", "--workdir", "/tmp", INSTANCE, *prefix, *args,
                   data=data, env=env)

    os.umask(0o077)
    with TemporaryDirectory(prefix="factory-supervised-gw-", dir="/tmp") as temp:
        work = Path(temp)
        distribution = None
        if verified_distribution is not None:
            distribution = stage_verified_distribution(work, *verified_distribution)
        elif recovery_programs is not None:
            stage_recovery_programs(work, *recovery_programs)
        else:
            build_worker(work, with_delivery=delivery_check)
        reviewed_preview = load_reviewed_preview(work, *reviewed_preview_files) if reviewed_preview_files else None
        installation = None
        installed_digests = {}
        release = None
        if installed:
            require(paired_delivery or (public_task and delivery_check))
            root = (work / "installation").resolve()
            root.mkdir(mode=0o700)
            installation = json.loads(run(work / "factory", "install", "--root", root,
                                          "--factoryd", (work / "factoryd").resolve()))
            if review_source:
                pins = {name: program_digest(work / name) for name in ("factory", "factoryd")}
            elif distribution is not None or recovery_programs is not None:
                pins = distribution["program_sha256"] if distribution is not None else recovery_programs[1]
            else:
                pins = None
            if pins is not None:
                installed_digests, release = verify_installed_pair(
                    root, installation, pins, lambda *args: json.loads(run(*args)))
            for name in ("factory", "factoryd"):
                # Both projects use the installed entry points. The fixture
                # verifies the selected executable bytes separately.
                built = work / name
                built.rename(work / (name + "-uninstalled"))
                built.symlink_to(Path(installation[name]))
        journal = work / "journal"
        journal.mkdir(mode=0o700)
        config = {"schema_version": 1, "state_root": str(journal), "lima_path": lima,
                  "synthetic_gateway": not (projected_sha or public_task), "reviewed_gateway": bool(projected_sha),
                  "lima_home": str(lima_home), "instance": INSTANCE}
        delivery_probe = runpy.run_path(str(REPO / "scripts/check-delivery-fixture.py")) if delivery_check else None
        task_input = None
        if public_task:
            if public_task_quote_preview:
                task_input = reviewed_preview["task"] if reviewed_preview else public_check_digit_task()
            else:
                task_input = (delivery_probe["public_task_input"](output_limit=public_task_output_limit, funded=funded_public_task)
                              if delivery_check else public_minutes_task())
        if public_task:
            config["funded_public_task_gateway" if funded_public_task else "public_task_gateway"] = True
        if funded_public_task:
            task_input["funded_public_task"] = True
        if public_task_model:
            config["public_task_model"] = public_task_model
            task_input["model"] = public_task_model
        text_proposal = bool(projected_sha or public_task)
        public_prompt = native_fixture["CLAMP_PROMPT"] if projected_sha else None
        if public_task_quote_preview:
            public_prompt = reviewed_preview["prompt"] if reviewed_preview else public_task_prompt(task_input)
        base = save(work / "worker.json", config)
        worker = work / "factory-worker"
        recovery = None
        delivery_report = None
        if delivery_check:
            host = 2 if paired_delivery else 1
            projects = ([{"project_id": f"fixture-project-{suffix}", "limit": 1} for suffix in ("a", "b")]
                        if paired_delivery == "separate" else [{"project_id": "fixture-project", "limit": host}])
            limits = save(work / "delivery-capacity.json", {"schema_version": 1, "host": host, "projects": projects})
            enrolled = json.loads(run(worker, "enroll-capacity", "--config", base, "--limits", limits))
            config["capacity_sha256"] = enrolled["capacity_sha256"]
            save(base, config)
        if recovery_check:
            intercept, marker = partition_transport(work, lima)
            config["lima_path"] = str(intercept)
            save(base, config)
            limits = save(work / "capacity.json", {"schema_version": 1, "host": 1,
                          "projects": [{"project_id": "project-test", "limit": 1}]})
            enrolled = json.loads(run(worker, "enroll-capacity", "--config", base, "--limits", limits))
            config["capacity_sha256"] = enrolled["capacity_sha256"]
            plain = save(work / "plain-worker.json", {**config, "synthetic_gateway": False})
            plain_identity = json.loads(run(worker, "doctor", "--config", plain))["identity"]
            recovery = (marker, plain, plain_identity)
            save(base, config)
        first = json.loads(run(worker, "doctor", "--config", base))
        offline_config = {**config, "synthetic_gateway": False, "reviewed_gateway": False, "public_task_gateway": False}
        offline_config.pop("funded_public_task_gateway", None)
        offline_config.pop("public_task_model", None)
        local = save(work / "local-worker.json", offline_config)
        offline = json.loads(run(worker, "doctor", "--config", local))
        require(first["native_available_profile_sha256"] != offline["native_available_profile_sha256"])
        config["native_profile_sha256"] = first["native_available_profile_sha256"]
        save(base, config)
        expect_code("setup_required", worker, "doctor", "--config", base)
        uid = guest("id", "-u", root=False).decode().strip()
        require(uid.isdecimal() and int(uid) > 0)
        guest("mkdir", "-m", "0700", BRIDGE)
        relay = BRIDGE + "/gateway.sock"
        try:
            guest("chown", uid, BRIDGE)
            state = {}
            pool_dir = work / "pool"
            pool_dir.mkdir(mode=0o700)
            pool_limit = 4 if public_task_quote_preview else 2
            if funded_public_task:
                pool_limit = FUNDED_RESERVATION
            if reviewed_preview:
                pool_limit = reviewed_preview["amount_micro_usd"]
            pool = json.loads(run(work / "factory-spend-authz", "init", "--state", pool_dir,
                                  "--limit-micro-usd", str(pool_limit)))
            auth_port = gateway_fixture["free_port"]()
            with ExitStack() as stack:
                compartment = None
                if linux_gateway is not None:
                    release_recipe = runpy.run_path(str(REPO / "scripts/reviewed-provider-release.py"))
                    linux = runpy.run_path(str(REPO / "scripts/check-supervised-linux-gateway.py"))
                    custodian = None
                    if custodian_home is not None:
                        require((custodian_home.is_absolute() and custodian_home == custodian_home.resolve()
                                and custodian_home != lima_home and custodian_home != Path.home() / ".lima"
                                and re.match(r"^/private/(?:tmp|var/folders)/", str(custodian_home))))
                        info = custodian_home.stat()
                        require(info.st_uid == os.getuid() and stat.S_IMODE(info.st_mode) == 0o700)
                        custodian_env = {**env, "LIMA_HOME": str(custodian_home)}

                        def custodian_guest(*args, root=True, data=None):
                            prefix = ("sudo", "-n") if root else ()
                            return run(lima, "--tty=false", "shell", "--workdir", "/tmp", "gateway", *prefix, *args,
                                       data=data, env=custodian_env)

                        tls = gateway_fixture["upstream_tls"](work)
                        origin = stack.enter_context(gateway_fixture["serve"](Upstream, tls=tls, state=state))
                        custodian = (custodian_guest, custodian_home, origin.server_port)
                    route_fixture = native_fixture
                    if funded_public_task:
                        route_fixture = {**native_fixture, "MODEL": LUNA, "CLAMP_PROMPT": public_task_prompt(task_input)}
                    port, compartment = stack.enter_context(linux["supervised_linux"](work, guest, lima_home,
                        linux_gateway, relay, auth_port, gateway_fixture, route_fixture, reviewed_fixture_sse(),
                        canonical_body(release_recipe["public_projection"]()), custodian=custodian))
                else:
                    credential = None
                    if text_proposal:
                        credential = work / "provider-token"
                        credential.write_text("dummy-upstream-only\n")
                        credential.chmod(0o400)
                    tls = gateway_fixture["upstream_tls"](work) if text_only else None
                    peer = (work / "issuer.pem", gateway_fixture["TLS_HOSTNAME"]) if text_only else None
                    upstream = stack.enter_context(gateway_fixture["serve"](Upstream, tls=tls, state=state))
                    port = stack.enter_context(gateway_fixture["gateway"](gateway_binary, work, upstream.server_port, auth_port,
                                                        model=public_task_model or native_fixture["MODEL"], management=False, correlation=True,
                                                        upstream_peer=peer, text_only=text_only, credential_file=credential,
                                                        output_tokens=native_fixture["PROVIDER_OUTPUT_LIMIT"] if text_proposal else 64,
                                                        public_prompt=public_prompt, public_task_message=public_task,
                                                        host_header=gateway_fixture["TLS_HOSTNAME"] if text_proposal else None))
                    if projected_sha or public_task_quote_preview:
                        (work / "route.yaml").chmod(0o400)
                        (work / "issuer.pem").chmod(0o400)
                    ssh_config = lima_home / INSTANCE / "ssh.config"
                    argv = ["/usr/bin/ssh", "-F", str(ssh_config), "-o", "ControlMaster=no",
                            "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=yes", "-NT",
                            "-R", f"{relay}:127.0.0.1:{port}", f"lima-{INSTANCE}"]
                    ssh = stack.enter_context(gateway_fixture["local_process"](argv, work, subprocess.DEVNULL, None))
                    for _ in range(30):
                        require(ssh.poll() is None)
                        try:
                            guest("test", "-S", relay)
                            break
                        except subprocess.CalledProcessError:
                            time.sleep(0.1)
                    else:
                        raise TimeoutError("guest relay did not become ready")
                route_hash = hashlib.sha256((work / "route.yaml").read_bytes()).hexdigest()
                require(guest("stat", "-c", "%a", relay).strip() == b"600")
                try:
                    guest("runuser", "-u", "factoryworker", "--", "test", "-x", BRIDGE)
                except subprocess.CalledProcessError as error:
                    require(error.returncode == 1)
                else:
                    raise RuntimeError("worker can traverse the root companion bridge")
                doctor = json.loads(run(worker, "doctor", "--config", base))
                expected_mode = ("funded_public_task_gateway" if funded_public_task else "public_task_gateway" if public_task
                                 else "reviewed_gateway" if projected_sha else "synthetic_gateway")
                require(doctor["api_auth"] == "missing" and doctor["identity"][expected_mode])
                save(work / "doctor.json", doctor)
                modes = (("wrong-profile", "cancel-before", "partition", "success") if recovery_check
                         else ("success", "denied", "loss" if compartment else "outage", "cap"))
                if preview_export is not None:
                    modes = ("preview",)
                if public_task:
                    modes = ("success", "preview") if public_task_quote_preview else ("success",)
                if reviewed_preview:
                    modes = ("preview",)
                if delivery_check:
                    def builder(flow, progress, foreign_review=None):
                        attempt = builder_input(flow, progress, diagnostic=public_task and not funded_public_task)
                        if attempt and public_task_model:
                            attempt = {**attempt, "model": public_task_model}
                        if public_task_output_limit and progress["call"]["attempt"] == 2:
                            foreign_review = flow.first_builder["review"]
                        if funded_public_task:
                            attempt["funded_public_task"] = True
                        return exercise(flow.work, config, guest, port, auth_port, route_hash, pool_dir, pool,
                                        state, "success", text_only=True, projected_sha=projected_sha,
                                        delivery=flow, progress=progress, paired=bool(paired_delivery),
                                        compartment=compartment if funded_public_task else None, foreign_review=foreign_review, public_task=attempt,
                                        funded_proposal=delivery_probe["FUNDED_PROPOSAL"] if funded_public_task else None,
                                        funded_gateway_sha256=linux["LINUX_SHA256"] if funded_public_task else None,
                                        wait_for_plan=wait_for_plan and progress["call"]["attempt"] == 1)

                    read_reservations = lambda: read_pool(pool_dir)
                    workflow_port = postgres.frontend if postgres else gateway_fixture["free_port"]()
                    if paired_delivery:
                        results, delivery_report = delivery_probe["exercise_pair"](
                            REPO, work, config, workflow_port, save, run, builder,
                            read_reservations, guest, paired_delivery, postgres=postgres)
                        if installation:
                            for path in (work / "receipt.json", work / "peer" / "receipt.json"):
                                receipt = json.loads(path.read_text())
                                require(receipt["state"] == "ACTIVE" and
                                        receipt["installation_id"] == installation["installation_id"])
                            delivery_report["installed_ownership"] = True
                    else:
                        task_flags = {"public_task": True, "output_limit": public_task_output_limit} if public_task else {}
                        if owner_revision:
                            task_flags["owner_revision"] = True
                        if review_source:
                            task_flags["review_source"] = True
                        flow = delivery_probe["DeliveryFixture"](REPO, work, config, workflow_port, save, run,
                                                                 object_format=delivery_object_format,
                                                                 provider_settings=provider_settings, **task_flags)
                        results, delivery_report = flow.exercise(lambda p: builder(flow, p), read_reservations, guest)
                        if provider_settings:
                            delivery_report["synthetic_provider_settings_revision"] = flow.settings_revision
                        if public_task and not funded_public_task:
                            first, second = [item["public_task_projection"] for item in results]
                            require(first["binding"]["prompt_sha256"] != second["binding"]["prompt_sha256"])
                            require(first["request_sha256"] != second["request_sha256"])
                            require(first["matched_upstream"] and second["matched_upstream"])
                            prior = results[0]["receipt"]["observation"]["native"]["provider_result"]["artifact_sha256"]
                            require(second["prior_sha256"] == prior)
                            if public_task_output_limit:
                                require(results[1]["foreign_effect_refused"])
                        if installation:
                            receipt = json.loads((work / "receipt.json").read_text())
                            require(receipt["state"] == "ACTIVE" and
                                    receipt["installation_id"] == installation["installation_id"])
                            delivery_report["installed_ownership"] = True
                    expected_calls = 1 if funded_public_task else 2
                else:
                    results = [exercise(work, config, guest, port, auth_port, route_hash, pool_dir, pool, state,
                                        mode, recovery if mode == "partition" else None, text_only=text_only,
                                        projected_sha=projected_sha, compartment=compartment, public_task=task_input,
                                        public_task_quote_preview=public_task_quote_preview, reviewed_preview=reviewed_preview)
                               for mode in modes]
                    expected_calls = 1 if preview_export or public_task else 3
                    if reviewed_preview:
                        preview, = results
                        require(preview["case"] == "preview" and preview["upstream_requests"] == 0 and preview["pool_reservations"] == 0)
                        require(preview["quote_preview"]["worst_case_micro_usd"] == reviewed_preview["amount_micro_usd"])
                    elif public_task_quote_preview:
                        success, preview = results
                        matched = success["public_task_projection"]
                        require(matched["matched_upstream"] and not preview["public_task_projection"]["matched_upstream"])
                        require(matched["request_sha256"] == preview["quote_preview"]["projection_sha256"])
                        require(success["upstream_requests"] == 1 and preview["upstream_requests"] == 0)
                        require(preview["quote_preview"]["worst_case_micro_usd"] == 3)
                        expected_calls = 2
                require(len({item["review"]["callback_id"] for item in results if item["review"]}) == expected_calls)
                require(len({item["receipt"]["request_digest"] for item in results}) == len(results))
                expected_reservations = (FUNDED_RESERVATION if funded_public_task else
                                         0 if preview_export or reviewed_preview else 1 if public_task and not delivery_check else 2)
                require(sum(row["amount_micro_usd"] for row in read_pool(pool_dir)["reservations"]) == expected_reservations)
                require(hashlib.sha256((work / "route.yaml").read_bytes()).hexdigest() == route_hash)
            correlate_gateway(work, results)
            if preview_export is not None:
                payload = canonical_body(state["projection"])
                require(state["projection"]["input"] == [{"type": "message", "role": "user", "content": [
                    {"type": "input_text", "text": native_fixture["CLAMP_PROMPT"]}]}])
                require(os.path.isabs(preview_export) and Path(preview_export).parent.stat().st_mode & 0o077 == 0)
                with open(preview_export, "xb") as exported:
                    exported.write(payload)
                require(hashlib.sha256(payload).hexdigest() == results[0]["projected_request"]["reviewed_semantic_sha256"])
            report = {"synthetic_only": True, "host_route_sha256": route_hash, "pool": pool, "results": results}
            if recovery_programs is not None:
                report["packaged_program_sha256"] = recovery_programs[1]
            if installed_digests:
                report["installed_program_sha256"] = installed_digests
            if release is not None:
                report["release_generation"] = release
            if delivery_check:
                report["delivery"] = delivery_report
            if distribution:
                report["distribution"] = distribution
            return report
        finally:
            guest("rm", "-f", relay)
            guest("rmdir", BRIDGE)


def parse_public_delivery_options(options):
    parser = argparse.ArgumentParser(prog="check-supervised-gateway.py ABS_LIMA_HOME ABS_AGENTGATEWAY --public-task-delivery",
                                     allow_abbrev=False)
    parser.add_argument("--object-format", choices=("sha1", "sha256"), default="sha1")
    parser.add_argument("--provider-settings", action="store_true",
                        help="Exercise saved synthetic route selection through the installed delivery")
    parser.add_argument("--verified-distribution", nargs=2, metavar=("ARCHIVE", "VERIFIED_SHA256"))
    return parser.parse_args(options)


if __name__ == "__main__":
    if "--public-task-quote-preview" in sys.argv[3:]:
        if sys.argv[3] != "--public-task-quote-preview" or len(sys.argv) not in (4, 6):
            raise SystemExit("Usage: python3 -I scripts/check-supervised-gateway.py "
                             "ABS_LIMA_HOME ABS_AGENTGATEWAY --public-task-quote-preview [ABS_TASK ABS_PRICE_BASIS]")
        fixture_args = tuple(map(Path, sys.argv[1:3]))
        try:
            receipt = check(*fixture_args, text_only=True, public_task=True, public_task_quote_preview=True,
                            reviewed_preview_files=tuple(map(Path, sys.argv[4:])))
        except ValueError as error:
            raise SystemExit(str(error)) from None
        print(json.dumps(receipt, sort_keys=True))
        raise SystemExit(0)
    option = sys.argv[3:] or [""]
    if option[0] == "--funded-public-task-delivery":
        if len(option) != 3:
            raise SystemExit("Usage: python3 -I scripts/check-supervised-gateway.py ABS_LIMA_HOME ABS_AGENTGATEWAY "
                             "--funded-public-task-delivery ABS_LINUX_BIN ABS_GATEWAY_HOME")
        builder_home, gateway = map(Path, sys.argv[1:3])
        linux, custodian = map(Path, option[1:])
        if not linux.is_absolute() or linux != linux.resolve():
            raise SystemExit("use the canonical Linux binary path")
        receipt = check(builder_home, gateway, text_only=True, public_task=True, public_task_model=LUNA, funded_public_task=True,
                        linux_gateway=linux, custodian_home=custodian, delivery_check=True, installed=True)
        print(json.dumps(receipt, sort_keys=True))
        raise SystemExit(0)
    distribution = None
    delivery_object_format = "sha1"
    provider_settings = False
    if option[0] == "--public-task-delivery":
        delivery_options = parse_public_delivery_options(option[1:])
        delivery_object_format = delivery_options.object_format
        provider_settings = delivery_options.provider_settings
        if delivery_options.verified_distribution:
            archive, archive_digest = delivery_options.verified_distribution
            distribution = (Path(archive), archive_digest)
        option = option[:1]
    public_modes = ("--public-task-owner-delivery", "--public-task", "--public-task-delivery", "--public-task-luna", "--public-task-luna-delivery",
                    "--public-task-plan-wait", "--public-task-output-limit-delivery", "--public-task-review-source")
    if (len(sys.argv) < 3 or len(option) not in (1, 2, 3) or
            (len(option) == 3 and option[0] != "--reviewed-routed-gateway") or
            (len(option) == 2 and option[0] not in ("--preview-public-clamp", "--reviewed-linux-gateway", "--paired-delivery", "--installed-paired-delivery")) or
            (option[0] in ("--paired-delivery", "--installed-paired-delivery") and (len(option) != 2 or option[1] not in ("shared", "separate"))) or
            (len(option) == 1 and option[0] not in ("", "--recovery", "--text-only", "--reviewed-provider", "--delivery", *public_modes))):
        raise SystemExit("Usage: python3 -I scripts/check-supervised-gateway.py ABS_LIMA_HOME ABS_AGENTGATEWAY [--recovery|--text-only|--reviewed-provider|--delivery|--public-task|--public-task-delivery [--object-format sha1|sha256] [--verified-distribution ARCHIVE VERIFIED_SHA256]|--public-task-owner-delivery|--public-task-output-limit-delivery|--public-task-luna|--public-task-luna-delivery|--public-task-plan-wait|--public-task-review-source|--paired-delivery shared|separate|--installed-paired-delivery shared|separate|--preview-public-clamp ABS_EXPORT|--reviewed-linux-gateway ABS_LINUX_BIN|--reviewed-routed-gateway ABS_LINUX_BIN ABS_GATEWAY_HOME]")
    fixture_args = tuple(map(Path, sys.argv[1:3]))
    if option[0] == "--preview-public-clamp":
        receipt = check(*fixture_args, text_only=True, projected_sha="preview", preview_export=option[1])
    elif option[0] in ("--reviewed-provider", "--reviewed-linux-gateway", "--reviewed-routed-gateway",
                       "--delivery", "--paired-delivery", "--installed-paired-delivery"):
        with TemporaryDirectory(prefix="factory-price-preview-") as directory:
            export = str(Path(directory).resolve() / "preview.json")
            preflight = check(*fixture_args, text_only=True, projected_sha="preview", preview_export=export)
            projected_sha = preflight["results"][0]["projected_request"]["reviewed_semantic_sha256"]
            linux_mode = option[0] in ("--reviewed-linux-gateway", "--reviewed-routed-gateway")
            linux = Path(option[1]) if linux_mode else None
            if linux is not None and (not linux.is_absolute() or linux != linux.resolve()):
                raise SystemExit("use the canonical Linux binary path")
            custodian = Path(option[2]) if option[0] == "--reviewed-routed-gateway" else None
            installed = option[0] == "--installed-paired-delivery"
            paired = option[1] if option[0] == "--paired-delivery" or installed else None
            receipt = check(*fixture_args, text_only=True, projected_sha=projected_sha,
                            linux_gateway=linux, custodian_home=custodian,
                            delivery_check=option[0] == "--delivery" or bool(paired), paired_delivery=paired, installed=installed)
    elif option[0] in public_modes:
        review_source = option[0] == "--public-task-review-source"
        delivery = option[0].endswith("-delivery") or option[0] == "--public-task-plan-wait" or review_source
        model = LUNA if "-luna" in option[0] else None
        receipt = check(*fixture_args, text_only=True, public_task=True, delivery_check=delivery,
                        installed=delivery, public_task_model=model, wait_for_plan=option[0] == "--public-task-plan-wait",
                        verified_distribution=distribution,
                        owner_revision=option[0] == "--public-task-owner-delivery",
                        public_task_output_limit=option[0] == "--public-task-output-limit-delivery",
                        review_source=review_source, delivery_object_format=delivery_object_format,
                        provider_settings=provider_settings)
    else:
        receipt = check(*fixture_args, recovery_check=option[0] == "--recovery", text_only=option[0] == "--text-only")
    print(json.dumps(receipt, sort_keys=True))
