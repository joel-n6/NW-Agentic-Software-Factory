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
import subprocess
import sys
from tempfile import TemporaryDirectory
from threading import Thread
import time

SHA256 = "06e7baa793d07482e97e17baa225595b2f2880374ad28275d0955b2f84ece17b"
ROUTE = "/v1/responses"
MODEL = "fixture-model"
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
def serve(handler, **state):
    with HTTPServer(("127.0.0.1", 0), handler) as server:
        vars(server).update(state)
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server
        finally:
            server.shutdown()
            thread.join(timeout=2)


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


@contextmanager
def gateway(binary, directory, upstream, authorizer, *, model=MODEL, management=True, correlation=False):
    ports = {}
    reserved = {upstream, authorizer}
    names = ("ADMIN", "STATS", "READY", "GATEWAY") if management else ("GATEWAY",)
    for name in names:
        while (port := free_port()) in reserved:
            pass
        ports[f"{name}_PORT"] = port
        reserved.add(port)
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
    if not management:
        for name in ("ADMIN", "STATS", "READY"):
            config = config.replace(f'"127.0.0.1:{name}_PORT"', '"off"')
    for name, port in {**ports, "UPSTREAM_PORT": upstream, "AUTHORIZE_PORT": authorizer}.items():
        config = config.replace(name, str(port))
    path = directory / "route.yaml"
    path.write_text(config)
    argv = ["/usr/bin/sandbox-exec", "-p", LOOPBACK, str(binary), "-f", str(path)]
    subprocess.run(argv + ["--validate-only"], cwd=directory, env=local_environment(directory),
                   check=True, timeout=10, stdout=subprocess.DEVNULL)
    with (directory / "gateway.log").open("wb") as logs, local_process(argv, directory, logs, logs) as child:
        expected = {f"127.0.0.1:{port}" for port in ports.values()}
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
        assert len(first + rest) <= 65536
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
    with TemporaryDirectory(prefix="factory-model-gateway-") as temp, serve(Upstream, calls=[], fault=None) as upstream:
        temp = Path(temp)
        state = temp / "spend"
        state.mkdir(mode=0o700)
        pool = json.loads(subprocess.check_output(
            [str(spend), "init", "--state", str(state), "--limit-micro-usd", str(1 + len(FAULTS))],
            cwd=temp, env=local_environment(temp), timeout=5,
        ))
        ledger = state / "reservations.json"
        auth_port = free_port()
        stream_token, stream_grant = synthetic_grant(temp, pool, "stream")
        faults = {fault: synthetic_grant(temp, pool, fault) for fault in FAULTS}
        with gateway(binary, temp, upstream.server_port, auth_port) as port:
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
        # Each failure has unknown billed usage. Check that both processes
        # restart without making any accepted grant reusable.
        assert ledger.read_bytes() == after_fault
        with gateway(binary, temp, upstream.server_port, auth_port) as port:
            for fault, (token, grant) in faults.items():
                with authorizer(spend, temp, state, grant, auth_port):
                    assert request(port, token)[0] == 409, fault
            excess_token, excess_grant = synthetic_grant(temp, pool, "exhausted")
            with authorizer(spend, temp, state, excess_grant, auth_port):
                assert request(port, excess_token)[0] == 429
        assert ledger.read_bytes() == after_fault and upstream.calls == [True] * (1 + len(FAULTS))
    print("Native Responses SSE and separate dummy credentials verified.")
    print("Each upstream fault received one request. Reservations survived restart, retries were denied, and the full pool denied fresh work.")


if __name__ == "__main__":
    if len(sys.argv) != 3 or not all(Path(value).is_absolute() for value in sys.argv[1:]):
        raise SystemExit("Usage: python3 -I scripts/check-model-gateway.py ABS_AGENTGATEWAY ABS_FACTORY_SPEND_AUTHZ")
    check(Path(sys.argv[1]), Path(sys.argv[2]))
