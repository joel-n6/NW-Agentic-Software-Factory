"""Exercise the pinned Agentgateway binary with local synthetic endpoints only."""

from contextlib import contextmanager, suppress
from datetime import datetime, timedelta, timezone
import hashlib
import http.client
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import platform
import secrets
import select
import socket
import ssl
import subprocess
import sys
from tempfile import TemporaryDirectory
from threading import Thread
import time

SHA256 = "06e7baa793d07482e97e17baa225595b2f2880374ad28275d0955b2f84ece17b"
ROUTE = "/v1/responses"
MODEL = "fixture-model"
TLS_HOSTNAME = "approved.test"
TOOL = {"type": "function", "name": "get_fixture", "parameters": {"type": "object"}}
REQUEST = {"model": MODEL, "input": "Synthetic request", "tools": [TOOL], "stream": True,
           "max_output_tokens": 400, "service_tier": "priority", "store": True}
RAW_REQUEST = json.dumps(REQUEST, indent=2).encode() + b"\n"
UPSTREAM_REQUEST = {**REQUEST, "max_output_tokens": 64, "service_tier": "default", "store": False}
UPSTREAM_HEADERS = {"accept", "authorization", "content-length", "content-type", "host"}
USAGE = {"input_tokens": 18, "output_tokens": 8, "total_tokens": 26,
         "input_tokens_details": {"cached_tokens": 3}, "output_tokens_details": {"reasoning_tokens": 2}}
EVENTS = [
    {"type": "response.created", "response": {"id": "resp_fixture", "model": MODEL}},
    {"type": "response.function_call_arguments.delta", "item_id": "fc_fixture", "output_index": 0, "delta": "{}"},
    {"type": "response.completed", "response": {"id": "resp_fixture", "object": "response", "model": MODEL,
        "status": "completed", "output": [{"type": "function_call", "id": "fc_fixture", "call_id": "call_fixture",
             "name": TOOL["name"], "arguments": "{}", "status": "completed"}], "usage": USAGE}},
]
SSE = [("data: " + json.dumps(event) + "\n\n").encode() for event in EVENTS]
ERROR_RESPONSES = {"outage": (503, "7"), "rate-limit": (429, "9")}
FAULTS = (*ERROR_RESPONSES, "disconnect", "partial-stream")
CEL_PROMPT_ESCAPES = {
    cp: rf"\u{cp:04x}" for cp in (ord("$"), *range(0x7F, 0xA0), 0x2028, 0x2029, 0xFFFE, 0xFFFF)
}
LOOPBACK = """
(version 1)
(allow default)
(deny network-bind)
(allow network-bind (local ip "localhost:*"))
(deny network-outbound)
(allow network-outbound (remote ip "localhost:*"))
"""


class FixtureHandler(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def read_body(self):
        size = int(self.headers.get("Content-Length", "0"))
        if not 0 <= size <= 65536:
            return b""
        body = self.rfile.read(size)
        return body if len(body) == size else b""

    def reply(self, status, body=b"", **headers):
        self.send_response(status)
        self.send_header("Content-Length", str(len(body)))
        for name, value in headers.items():
            self.send_header(name.replace("_", "-"), value)
        self.end_headers()
        if body:
            self.wfile.write(body)


class Upstream(FixtureHandler):
    def do_POST(self):
        body = self.read_body()
        matched = False
        with suppress(json.JSONDecodeError, UnicodeDecodeError):
            matched = (
                self.path == ROUTE and json.loads(body) == UPSTREAM_REQUEST
                and isinstance(self.connection, ssl.SSLSocket) and self.connection.version() == "TLSv1.3"
                and self.headers.get_all("Authorization") == ["Bearer dummy-upstream-only"]
                and set(map(str.lower, self.headers)) == UPSTREAM_HEADERS
            )
        self.server.calls.append(matched)
        if not matched:
            self.reply(400)
            return
        fault = self.server.fault
        if fault in ERROR_RESPONSES:
            status, retry_after = ERROR_RESPONSES[fault]
            self.reply(status, json.dumps({"error": {"code": fault}}).encode(),
                       Content_Type="application/json", Retry_After=retry_after)
            return
        if fault == "disconnect":
            self.close_connection = True
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(sum(map(len, SSE))))
        self.end_headers()
        self.wfile.write(SSE[0])
        self.wfile.flush()
        time.sleep(0.4)
        if fault == "partial-stream":
            self.close_connection = True
            return
        self.wfile.write(b"".join(SSE[1:]))


@contextmanager
def serve(handler, *, tls=None, **state):
    with HTTPServer(("127.0.0.1", 0), handler) as server:
        if tls is not None:
            server.socket = tls.wrap_socket(server.socket, server_side=True)
        vars(server).update(state)
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server
        finally:
            server.shutdown()
            thread.join(timeout=2)


def upstream_tls(directory):
    config = directory / "tls.cnf"
    config.write_text(f"""[req]
distinguished_name = subject
[subject]
[ca]
basicConstraints = critical,CA:TRUE
keyUsage = critical,keyCertSign
[server]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature,keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = DNS:{TLS_HOSTNAME}
""")

    def openssl(*args):
        subprocess.run(["/usr/bin/openssl", *args], cwd=directory, env=local_environment(directory),
                       check=True, timeout=15, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)

    for name in ("issuer", "unrelated"):
        openssl("req", "-new", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                "-subj", f"/CN=Fixture {name}", "-config", config, "-extensions", "ca",
                "-keyout", f"{name}.key", "-out", f"{name}.pem")
    openssl("req", "-new", "-newkey", "rsa:2048", "-nodes", "-subj", f"/CN={TLS_HOSTNAME}",
            "-config", config, "-keyout", "server.key", "-out", "server.csr")
    openssl("x509", "-req", "-in", "server.csr", "-CA", "issuer.pem", "-CAkey", "issuer.key",
            "-set_serial", "1", "-days", "1", "-extfile", config, "-extensions", "server", "-out", "server.pem")
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.minimum_version = ssl.TLSVersion.TLSv1_3
    context.set_alpn_protocols(["http/1.1"])

    def observe_server_name(connection, hostname, _context):
        connection.factory_server_name = hostname

    context.set_servername_callback(observe_server_name)
    context.load_cert_chain(directory / "server.pem", directory / "server.key")
    return context


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def local_environment(directory):
    return {"HOME": str(directory), "PATH": "/usr/bin:/bin", "LC_ALL": "C"}


@contextmanager
def local_process(argv, directory, stdout, stderr):
    child = subprocess.Popen(argv, cwd=directory, env=local_environment(directory),
                             stdin=subprocess.DEVNULL, stdout=stdout, stderr=stderr)
    try:
        yield child
    finally:
        if child.poll() is None:
            child.terminate()
            try:
                child.wait(timeout=6)
            except subprocess.TimeoutExpired:
                child.kill()
                child.wait(timeout=2)
        if child.stdout is not None:
            child.stdout.close()


def synthetic_grant(directory, pool, label):
    token = secrets.token_urlsafe(32)
    issued = datetime.now(timezone.utc).replace(microsecond=0)
    digest = lambda value: hashlib.sha256(value).hexdigest()
    date = lambda value: value.isoformat().replace("+00:00", "Z")
    grant = {
        "schema_version": 1, "pool": pool,
        "launch": {"scope": {"project_id": "fixture", "repository_id": "gateway", "source_id": "synthetic"},
                   "run": {"workflow_id": "gateway-fixture", "run_id": label},
                   "step_id": "inference", "attempt_id": "one", "launch_id": "one"},
        "route": ROUTE, "model": MODEL, "credential_sha256": digest(token.encode()),
        "request_sha256": digest(RAW_REQUEST), "request_bytes": len(RAW_REQUEST),
        "pricing_basis_sha256": digest(b"synthetic fixture units only"), "worst_case_micro_usd": 1,
        "not_before": date(issued - timedelta(seconds=1)), "expires_at": date(issued + timedelta(minutes=5)),
    }
    path = directory / (label + "-grant.json")
    path.write_text(json.dumps(grant))
    path.chmod(0o600)
    return token, path


@contextmanager
def authorizer(binary, directory, state, grant, port):
    address = f"127.0.0.1:{port}"
    argv = ["/usr/bin/sandbox-exec", "-p", LOOPBACK, str(binary), "serve", "--state", str(state),
            "--grant", str(grant), "--listen", address]
    with local_process(argv, directory, subprocess.PIPE, None) as child:
        ready, _, _ = select.select([child.stdout], [], [], 5)
        if not ready or json.loads(child.stdout.readline()) != {"address": address}:
            raise RuntimeError("spend authorizer did not announce its loopback listener")
        yield


def reviewed_sandbox(listen, callback, upstream_address):
    return f'''(version 1)
(allow default)
(deny network-bind)
(allow network-bind (local ip "localhost:{listen}"))
(deny network-outbound)
(allow network-outbound (remote ip "localhost:{callback}"))
(allow network-outbound (remote ip "{upstream_address}"))
'''


def render_gateway(ports, upstream_address, authorizer, *, model=MODEL, management=True, correlation=False,
                   upstream_peer=None, text_only=False, output_tokens=64, public_prompt=None,
                   credential_file=None, host_header=None, public_task_message=False):
    prompt_slot = "__FACTORY_REVIEWED_CEL_PROMPT_LITERAL__"
    template = Path(__file__).resolve().parents[1] / "deploy/local/model-gateway-fixture.yaml"
    config = template.read_text().replace(MODEL, model)
    if correlation:
        config = config.replace("config:\n", """frontendPolicies:
  accessLog:
    add:
      factory.dispatch_id: 'extauthz.factory_dispatch_id'
      factory.provider_request_id: 'response.headers["x-request-id"]'
config:
""", 1)
        model_rule = f'request.body).model == "{model}"'
        config = config.replace(model_rule, model_rule +
                                ' && has(extauthz.factory_dispatch_id) && extauthz.factory_dispatch_id != ""')
        config = config.replace("    bindAddress: 127.0.0.1\n", """    bindAddress: 127.0.0.1
    authorization:
      rules:
      - require: '!("x-client-request-id" in request.headers) && !("x-factory-dispatch-id" in request.headers)'
""", 1)
        config = config.replace("content-encoding]", "content-encoding, x-client-request-id, x-factory-dispatch-id]")
        config = config.replace("        http:\n", """        http:
          metadata:
            factory_dispatch_id: 'response.headers["x-factory-dispatch-id"]'
""", 1)
        config = config.replace("    retry:\n", """        set:
          x-client-request-id: 'extauthz.factory_dispatch_id'
    retry:
""", 1)
    if text_only:
        if not correlation or upstream_peer is None:
            raise ValueError("text-only synthetic projection requires bound TLS and correlation")
        message_filter = 'item.type == "message"'
        if public_prompt is not None or public_task_message:
            message_filter += ' && item.role == "user" && size(item.content) == 1'
        if public_task_message:
            message_filter += ' && item.content[0].text.startsWith("Propose one change to the public file ")'
        if public_prompt is not None:
            message_filter += f' && item.content[0].text == {prompt_slot}'
        config = config.replace("max_output_tokens: 64", f"max_output_tokens: {output_tokens}")
        config = config.replace("    retry:\n", f"""        body: >-
          {{"model": {json.dumps(model)}, "stream": true, "store": false, "service_tier": "default",
          "max_output_tokens": {output_tokens}, "tools": [], "tool_choice": "none", "parallel_tool_calls": false,
          "input": json(request.body).input.filter(item, {message_filter}).map(item,
          {{"type": "message", "role": item.role, "content": item.content.map(part,
          {{"type": "input_text", "text": part.text}})}})}}
    retry:
""", 1)
    if upstream_peer is not None:
        root, hostname = upstream_peer
        config = config.replace("    backendAuth:\n", f"""    backendTLS:
      root: {json.dumps(str(root))}
      hostname: {json.dumps(hostname)}
      alpn: [http/1.1]
    backendAuth:
""", 1)
    if credential_file is not None:
        config = config.replace("      key: dummy-upstream-only", f"      key: {{file: {json.dumps(str(credential_file))}}}")
    if not management:
        for name in ("ADMIN", "STATS", "READY"):
            config = config.replace(f'"127.0.0.1:{name}_PORT"', '"off"')
    config = config.replace("127.0.0.1:UPSTREAM_PORT", upstream_address)
    if host_header is not None:
        config = config.replace("    transformations:\n", f"""    urlRewrite:
      authority:
        full: {json.dumps(host_header)}
    transformations:
""", 1)
        config = config.replace('"accept":"text/event-stream"',
                                '"accept":"text/event-stream","host":' + json.dumps(host_header))
    callback = f"127.0.0.1:{authorizer}" if isinstance(authorizer, int) else f"unix:{authorizer}"
    config = config.replace("127.0.0.1:AUTHORIZE_PORT", callback)
    for name, port in ports.items():
        config = config.replace(name, str(port))
    if text_only and public_prompt is not None:
        if config.count(prompt_slot) != 1:
            raise ValueError("fixture route requires exactly one reviewed prompt slot")
        # Add the literal after substituting the route placeholders. Escape
        # dollars before Agentgateway expands the environment and characters
        # the YAML loader may reject or fold. CEL restores their literal values.
        prompt_literal = json.dumps(public_prompt, ensure_ascii=False).translate(CEL_PROMPT_ESCAPES)
        config = config.replace(prompt_slot, prompt_literal, 1)
    return config


@contextmanager
def gateway_process(binary, directory, path, listen_ports, sandbox):
    argv = ["/usr/bin/sandbox-exec", "-p", sandbox, str(binary), "-f", str(path)]
    try:
        subprocess.run(argv + ["--validate-only"], cwd=directory, env=local_environment(directory),
                       check=True, timeout=10, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except (OSError, subprocess.SubprocessError):
        raise RuntimeError("gateway route validation failed") from None
    with (directory / "gateway.log").open("wb") as logs, local_process(argv, directory, logs, logs) as child:
        expected = {f"127.0.0.1:{port}" for port in listen_ports}
        deadline = time.monotonic() + 4
        while True:
            if child.poll() is not None:
                raise RuntimeError("gateway exited before opening its listeners")
            scan = subprocess.run(
                ["/usr/sbin/lsof", "-nP", "-a", "-p", str(child.pid), "-iTCP", "-sTCP:LISTEN"],
                env=local_environment(directory), capture_output=True, text=True, timeout=4,
            )
            # lsof exits 1 while the process has no matching socket.
            if scan.returncode not in (0, 1):
                raise RuntimeError("could not inspect gateway listeners")
            actual = {line.split()[-2] for line in scan.stdout.splitlines() if line.endswith("(LISTEN)")}
            if actual - expected:
                raise RuntimeError(f"unexpected gateway listener: {sorted(actual - expected)}")
            if actual == expected:
                break
            if time.monotonic() >= deadline:
                raise TimeoutError(f"missing gateway listeners: {sorted(expected - actual)}")
            time.sleep(0.025)
        yield child


@contextmanager
def gateway(binary, directory, upstream, authorizer, *, model=MODEL, management=True, correlation=False,
            upstream_peer=None, text_only=False, output_tokens=64, public_prompt=None, credential_file=None, host_header=None, public_task_message=False):
    ports = {}
    reserved = {upstream, authorizer}
    names = ("ADMIN", "STATS", "READY", "GATEWAY") if management else ("GATEWAY",)
    for name in names:
        while (port := free_port()) in reserved:
            pass
        ports[f"{name}_PORT"] = port
        reserved.add(port)
    config = render_gateway(ports, f"127.0.0.1:{upstream}", authorizer, model=model, management=management,
                            correlation=correlation, upstream_peer=upstream_peer, text_only=text_only,
                            output_tokens=output_tokens, public_prompt=public_prompt, credential_file=credential_file,
                            host_header=host_header, public_task_message=public_task_message)
    path = directory / "route.yaml"
    path.write_text(config)
    sandbox = LOOPBACK
    if host_header is not None:
        if management or not credential_file:
            raise ValueError("reviewed gateway requires one listener and a file-backed credential")
        sandbox = reviewed_sandbox(ports["GATEWAY_PORT"], authorizer, f"localhost:{upstream}")
    with gateway_process(binary, directory, path, ports.values(), sandbox):
        yield ports["GATEWAY_PORT"]


def request(port, token, path=ROUTE, body=RAW_REQUEST, *, allow_truncated=False, extra_headers=None):
    client = http.client.HTTPConnection("127.0.0.1", port, timeout=4)
    try:
        client.request("POST", path, body=body,
                       headers={"Authorization": "Bearer " + token, "Content-Type": "application/json",
                                "OpenAI-Organization": "dummy-worker-organization", "X-API-Key": "dummy-worker-key",
                                **(extra_headers or {})})
        response = client.getresponse()
        first = response.readline()
        first_at = time.monotonic()
        try:
            rest = response.read(65537)
        except http.client.IncompleteRead as error:
            if not allow_truncated:
                raise
            rest = error.partial
        if len(first + rest) > 65536:
            raise ValueError("gateway response exceeds the fixture bound")
        return response.status, response.headers, first + rest, time.monotonic() - first_at
    finally:
        client.close()


def check_fault(port, token, fault):
    code, headers, raw, _ = request(port, token, allow_truncated=fault == "partial-stream")
    if fault in ERROR_RESPONSES:
        status, retry_after = ERROR_RESPONSES[fault]
        assert code == status and headers["Retry-After"] == retry_after
        assert json.loads(raw) == {"error": {"code": fault}}
    elif fault == "disconnect":
        assert code == 503 and headers["Retry-After"] is None, (fault, code)
    else:
        assert code == 200 and headers["Content-Type"].startswith("text/event-stream")
        actual = [json.loads(line[6:]) for line in raw.splitlines() if line.startswith(b"data: ")]
        assert actual == EVENTS[:1]


def check(binary, spend):
    if (platform.system(), platform.machine()) != ("Darwin", "arm64"):
        raise SystemExit("The fixture is verified on macOS arm64.")
    with binary.open("rb") as stream:
        digest = hashlib.sha256()
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
        if digest.hexdigest() != SHA256:
            raise SystemExit("Expected the exact Agentgateway v1.8.0 darwin-arm64 release.")
    with TemporaryDirectory(prefix="factory-model-gateway-") as directory, serve(
        Upstream, tls=upstream_tls(Path(directory)), calls=[], fault=None,
    ) as upstream:
        temp = Path(directory)
        verified_peer = (temp / "issuer.pem", TLS_HOSTNAME)
        wrong_peers = (
            ("wrong-issuer", (temp / "unrelated.pem", TLS_HOSTNAME), "UnknownIssuer"),
            ("wrong-name", (temp / "issuer.pem", "other.test"), "certificate not valid for name"),
        )
        limit = 1 + len(FAULTS) + len(wrong_peers)
        state = temp / "spend"
        state.mkdir(mode=0o700)
        pool = json.loads(subprocess.check_output(
            [str(spend), "init", "--state", str(state), "--limit-micro-usd", str(limit)],
            cwd=temp, env=local_environment(temp), timeout=5,
        ))
        ledger = state / "reservations.json"
        auth_port = free_port()
        stream_token, stream_grant = synthetic_grant(temp, pool, "stream")
        faults = {fault: synthetic_grant(temp, pool, fault) for fault in FAULTS}
        with gateway(binary, temp, upstream.server_port, auth_port, upstream_peer=verified_peer) as port:
            with authorizer(spend, temp, state, stream_grant, auth_port):
                assert request(port, stream_token, "/v1/models")[0] == 404
                assert request(port, "wrong-synthetic-token")[0] == 403
                assert request(port, stream_token, ROUTE + "?other=fixture")[0] == 403
                altered = RAW_REQUEST.replace(b"Synthetic request", b"Synthetic Request", 1)
                assert len(altered) == len(RAW_REQUEST) and altered != RAW_REQUEST
                assert request(port, stream_token, body=altered)[0] == 403
                assert not upstream.calls and not json.loads(ledger.read_bytes())["reservations"]
                code, headers, raw, delay = request(port, stream_token)
                assert code == 200 and headers["Content-Type"].startswith("text/event-stream")
                actual = [json.loads(line[6:]) for line in raw.splitlines() if line.startswith(b"data: ")]
                assert actual == EVENTS and delay >= 0.2
                assert request(port, stream_token)[0] == 409 and upstream.calls == [True]
                retained = json.loads(ledger.read_bytes())["reservations"]
                assert len(retained) == 1 and retained[0]["amount_micro_usd"] == 1
            assert request(port, faults["outage"][0])[0] == 403 and upstream.calls == [True]

            for count, (fault, (token, grant)) in enumerate(faults.items(), start=2):
                upstream.fault = fault
                with authorizer(spend, temp, state, grant, auth_port):
                    check_fault(port, token, fault)
                    after_fault = ledger.read_bytes()
                    current = json.loads(after_fault)["reservations"]
                    assert current[:-1] == retained and current[-1]["amount_micro_usd"] == 1, fault
                    assert request(port, token)[0] == 409, fault
                    assert ledger.read_bytes() == after_fault and upstream.calls == [True] * count, fault
                    retained = current
        # Sparse SSE is forwarded successfully, but its reported usage does not establish a returned model.
        rows = [json.loads(line) for line in (temp / "gateway.log").read_text().splitlines() if line.startswith("{")]
        completed = [row for row in rows if row.get("gen_ai.usage.input_tokens") == USAGE["input_tokens"]]
        assert len(completed) == 1 and completed[0].get("gen_ai.usage.output_tokens") == USAGE["output_tokens"]
        assert "gen_ai.response.model" not in completed[0]
        assert ledger.read_bytes() == after_fault
        upstream.fault = None
        for label, peer, diagnostic in wrong_peers:
            token, grant = faults[label] = synthetic_grant(temp, pool, label)
            with gateway(binary, temp, upstream.server_port, auth_port, upstream_peer=peer) as port:
                with authorizer(spend, temp, state, grant, auth_port):
                    assert request(port, token)[0] == 503, label
                    after_fault = ledger.read_bytes()
                    current = json.loads(after_fault)["reservations"]
                    assert current[:-1] == retained and current[-1]["amount_micro_usd"] == 1, label
                    assert request(port, token)[0] == 409, label
                    assert ledger.read_bytes() == after_fault and upstream.calls == [True] * (1 + len(FAULTS)), label
                    retained = current
            assert diagnostic in (temp / "gateway.log").read_text(), label

        # Retry even peer refusals against a restarted gateway with valid TLS.
        # Every reservation stays booked when usage is uncertain.
        with gateway(binary, temp, upstream.server_port, auth_port, upstream_peer=verified_peer) as port:
            with authorizer(spend, temp, state, stream_grant, auth_port):
                assert request(port, stream_token)[0] == 409
            for fault, (token, grant) in faults.items():
                with authorizer(spend, temp, state, grant, auth_port):
                    assert request(port, token)[0] == 409, fault
            excess_token, excess_grant = synthetic_grant(temp, pool, "exhausted")
            with authorizer(spend, temp, state, excess_grant, auth_port):
                assert request(port, excess_token)[0] == 429
        assert ledger.read_bytes() == after_fault and upstream.calls == [True] * (1 + len(FAULTS))
    print("Native Responses SSE, bounded overrides, separate dummy credentials, and the configured TLS peer verified.")
    print("Untrusted TLS peers received no HTTP request; all fault reservations survived restart and the pool denied fresh work.")


if __name__ == "__main__":
    if len(sys.argv) != 3 or not all(Path(value).is_absolute() for value in sys.argv[1:]):
        raise SystemExit("Usage: python3 -I scripts/check-model-gateway.py ABS_AGENTGATEWAY ABS_FACTORY_SPEND_AUTHZ")
    check(Path(sys.argv[1]), Path(sys.argv[2]))
