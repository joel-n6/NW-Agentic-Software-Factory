#!/usr/bin/env python3
"""Exercise one fixed read-only MCP route through the pinned stock gateway."""

import base64
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import hashlib
import http.client
from itertools import count
from http.server import HTTPServer
import json
import os
from pathlib import Path
import platform
import runpy
import secrets
import signal
import subprocess
import sys
from tempfile import TemporaryDirectory
from threading import Event, Lock, Thread
import time

GATEWAY = runpy.run_path(str(Path(__file__).with_name("check-model-gateway.py")))
VERSION = "2025-06-18"
ISSUER = "https://issuer.fixture.invalid"
AUDIENCE = "fixture-mcp"
ORIGINAL_IDENTITY = ("fixture-run", "fixture-attempt")
REPLACEMENT_IDENTITY = ("replacement-run", "replacement-attempt")
URI = "fixture://approved"
TOOL = "read_fixed"
ANSWER = "synthetic fixed read result"
TOOL_SCHEMA = {"type": "object", "properties": {"resource": {"type": "string", "const": URI}},
               "required": ["resource"], "additionalProperties": False}
TOOL_VIEW = {"name": TOOL, "description": "Read the fixed synthetic record.", "inputSchema": TOOL_SCHEMA}
SCHEMA_HEADER = "x-factory-tool-schema-sha256"
PROBE_HEADER = "x-factory-fixture-probe"
INVALID_PROBES = {
    ("redaction-run", "nonnumeric-attempt"): "non-numeric-fixture-marker",
    ("redaction-run", "overlength-attempt"): "9876543210",
}
DENIAL_OBSERVATION_SECONDS = 0.25
ENROLLMENT = Path(__file__).resolve().parents[1] / "deploy" / "local" / "fixed-mcp-tool.json"


def require(condition, problem):
    if not condition:
        raise RuntimeError(problem)


def encode(value):
    return base64.urlsafe_b64encode(value).rstrip(b"=").decode()


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":")).encode()


def schema_digest(schema):
    return hashlib.sha256(canonical(schema)).hexdigest()


def enrolled_schema():
    contract = json.loads(ENROLLMENT.read_bytes())
    schema = contract.pop("input_schema")
    require(contract == {"server": "fixed", "tool": TOOL, "resource": URI, "protocol": VERSION}
            and isinstance(schema, dict) and schema.get("type") == "object",
            "invalid independently enrolled fixed tool")
    return schema


def issuer(root):
    key = root / "fixture-key.pem"
    issued = []
    env = GATEWAY["local_environment"](root)

    def openssl(*args, data=None):
        return subprocess.run(["/usr/bin/openssl", *args], cwd=root, env=env, input=data,
                              check=True, capture_output=True, timeout=10).stdout

    openssl("genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048",
            "-pkeyopt", "rsa_keygen_pubexp:65537", "-out", key)
    modulus = openssl("rsa", "-in", key, "-noout", "-modulus")
    (root / "jwks.json").write_bytes(canonical({"keys": [{"kty": "RSA", "alg": "RS256", "use": "sig",
        "kid": "fixture", "n": encode(bytes.fromhex(modulus.decode().strip().split("=", 1)[1])), "e": "AQAB"}]}))

    def token(**overrides):
        now = int(time.time())
        claims = {"iss": ISSUER, "aud": AUDIENCE, "sub": "fixture-reader", "jti": "current",
                  "iat": now - 5, "exp": now + 180, "project": "fixture-project", "role": "reader",
                  "run": ORIGINAL_IDENTITY[0], "attempt": ORIGINAL_IDENTITY[1], **overrides}
        body = ".".join(encode(canonical(value)) for value in ({"alg": "RS256", "kid": "fixture"}, claims))
        signature = openssl("dgst", "-sha256", "-sign", key, data=body.encode())
        bearer = f"{body}.{encode(signature)}"
        issued.append(bearer)
        return bearer

    return token, issued


class Upstream(GATEWAY["FixtureHandler"]):
    def accepted_transport(self, body):
        fields = [self.raw_requestline, body]
        fields.extend(f"{name}: {value}".encode("latin-1") for name, value in self.headers.raw_items())
        if any(bearer.encode() in field for bearer in self.server.inbound for field in fields):
            self.server.forwarded_bearer = True
            self.reply(400)
            return False
        if self.path != "/mcp" or self.headers.get("Origin") is not None or \
                self.headers.get_all("Authorization") != [f"Bearer {self.server.key}"]:
            self.server.bad_credentials += 1
            self.reply(403)
            return False
        return True

    def do_GET(self):
        if self.accepted_transport(self.read_body()):
            # The single upstream thread checks all preceding POSTs before acknowledging the drain.
            self.reply(405 if self.server.posts_started == len(self.server.methods) else 500)

    def read_fixed(self):
        server = self.server
        if server.pause_read:
            server.read_arrived.set()
            if not server.release_read.wait(3):
                return {"isError": True, "content": [{"type": "text", "text": "fixture wait expired"}]}
        with server.schema_lock:
            if self.headers.get_all(SCHEMA_HEADER) != [schema_digest(server.schema)]:
                return {"isError": True, "content": [{"type": "text", "text": "tool schema changed"}]}
            server.reads += 1
            return {"isError": False, "content": [{"type": "text", "text": ANSWER}]}

    def do_POST(self):
        self.server.posts_started += 1
        body = self.read_body()
        if not self.accepted_transport(body):
            return
        request = json.loads(body)
        method, params = request["method"], request.get("params", {})
        self.server.methods.append(method)
        probe = (method, tuple(self.headers.get_all(PROBE_HEADER, [])))
        if method in ("tools/call", "resources/read"):
            self.server.attempted_probes.append(probe)
        if self.server.outage and method == "tools/call":
            self.reply(503)
            return
        if "id" not in request:
            self.reply(202)
            return
        if method == "initialize":
            self.server.initializers.add(params["protocolVersion"])
            result = {"protocolVersion": VERSION, "capabilities": {"tools": {}, "resources": {}},
                      "serverInfo": {"name": "synthetic-fixed", "version": "1"}}
        elif method == "tools/list":
            with self.server.schema_lock:
                first = {**TOOL_VIEW, "inputSchema": self.server.schema}
            result = {"tools": [first, {**first, "name": "peer_tool"}]}
        elif method == "resources/list":
            result = {"resources": [{"uri": u, "name": u} for u in (URI, "fixture://peer")]}
        elif method == "tools/call" and params.get("name") == TOOL and params.get("arguments") == {"resource": URI}:
            result = self.read_fixed()
            if result["isError"] is False:
                self.server.completed_probes.append(probe)
        elif method == "resources/read" and params.get("uri") == URI:
            self.server.resource_reads += 1
            self.server.completed_probes.append(probe)
            result = {"contents": [{"uri": URI, "mimeType": "text/plain", "text": ANSWER}]}
        else:
            result = {"isError": True, "content": [{"type": "text", "text": "outside fixture"}]}
        self.reply(200, canonical({"jsonrpc": "2.0", "id": request["id"], "result": result}),
                   Content_Type="application/json")


@contextmanager
def upstream(key, inbound):
    with HTTPServer(("127.0.0.1", 0), Upstream) as server:
        server.key, server.schema, server.methods, server.bad_credentials = key, TOOL_SCHEMA, [], 0
        server.inbound, server.forwarded_bearer = inbound, False
        server.posts_started = 0
        server.outage = False
        server.schema_lock = Lock()
        server.pause_read, server.reads, server.resource_reads = False, 0, 0
        server.attempted_probes, server.completed_probes = [], []
        server.read_arrived, server.release_read = Event(), Event()
        server.initializers = set()
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server
        finally:
            server.shutdown()
            thread.join(timeout=5)


def write_route(path, port, upstream_port, key, active_jti, schema, *, identity=ORIGINAL_IDENTITY):
    run, attempt = identity
    claims = ('jwt.sub == "fixture-reader" && jwt.project == "fixture-project" && jwt.role == "reader" && '
              f'jwt.run == {json.dumps(run)} && jwt.attempt == {json.dumps(attempt)} '
              f'&& jwt.jti == {json.dumps(active_jti)}')
    condition = ('!(has(mcp.params.arguments) && size(mcp.params.arguments) == 1 && '
                 'has(mcp.params.arguments.resource) && type(mcp.params.arguments.resource) == string && '
                 f'mcp.params.arguments.resource == "{URI}")')
    probe = f'request.headers["{PROBE_HEADER}"]'
    logged_probe = f'"{PROBE_HEADER}" in request.headers && {probe}.matches("^[1-9][0-9]{{0,8}}$") ? {probe} : ""'
    route = {"config": {"logging": {"format": "json", "level": "info"}, "adminAddr": "off",
                        "statsAddr": "off", "readinessAddr": "off"},
             "frontendPolicies": {"accessLog": {"remove": ["error", "mcp.resource.uri"],
                                                 "add": {"factory.run": "jwt.run", "factory.attempt": "jwt.attempt",
                                                         "factory.probe": logged_probe}}},
             "gateways": {"fixture": {"port": port, "bindAddress": "127.0.0.1"}},
             "routes": [{"name": "mcp-only", "gateways": ["fixture"], "matches": [{"path": {"exact": "/mcp"}}],
                         "policies": {"jwtAuth": {"issuer": ISSUER, "audiences": [AUDIENCE],
                                                  "jwks": {"file": "./jwks.json"}},
                                      "mcpAuthorization": {"rules": [
                                          f'{claims} && mcp.methodName in ["tools/list", "tools/call"] && mcp.tool.target == "fixed" && mcp.tool.name == "{TOOL}"',
                                          f'{claims} && mcp.methodName in ["resources/list", "resources/read"] && mcp.resource.name == "{URI}"']},
                                      "mcpGuardrails": {"processors": [{"kind": "expression",
                                          "methods": {"tools/call": "request"}, "condition": condition,
                                          "reject": "resource outside fixture"}]},
                                      "backendAuth": {"key": key}, "retry": {"attempts": 0, "codes": []}},
                         "backends": [{"mcp": {"failureMode": "failClosed", "prefixMode": "conditional",
                                               "targets": [{"name": "fixed",
                                                   "mcp": {"host": f"http://127.0.0.1:{upstream_port}/mcp"}}]}}]}]}
    mcp_route = route["routes"][0]
    processors = mcp_route["policies"]["mcpGuardrails"]["processors"]
    expected = canonical(schema).decode("ascii")
    processors.append({"kind": "expression", "methods": {"tools/list": "response"},
                       "condition": ('!has(mcp.result.tools) || '
                                     f'mcp.result.tools.exists(t, t.name == "{TOOL}" && t.inputSchema != {expected})'),
                       "reject": "tool schema changed"})
    target = mcp_route["backends"][0]["mcp"]["targets"][0]
    target["policies"] = {"requestHeaderModifier": {"set": {SCHEMA_HEADER: schema_digest(schema)}}}
    path.write_bytes(canonical(route))


def read_chunked_body(stream):
    # The pinned fixture emits no chunk extensions or trailers.
    body = bytearray()
    while True:
        line = stream.readline(11)
        digits = line.removesuffix(b"\r\n")
        require(line.endswith(b"\r\n") and 0 < len(digits) <= 8
                and all(byte in b"0123456789abcdefABCDEF" for byte in digits),
                "MCP fixture received invalid chunk framing")
        size = int(digits, 16)
        if size == 0:
            require(stream.read(2) == b"\r\n", "MCP fixture received an incomplete chunk terminator")
            return bytes(body)
        require(len(body) + size <= 65536, "MCP fixture reply exceeded its bound")
        chunk = stream.read(size + 2)
        require(len(chunk) == size + 2 and chunk.endswith(b"\r\n"),
                "MCP fixture received an incomplete chunk")
        body.extend(chunk[:-2])


def read_reply_body(response):
    lengths = response.headers.get_all("Content-Length", [])
    encodings = response.headers.get_all("Transfer-Encoding", [])
    if encodings:
        require(not lengths and response.chunked and len(encodings) == 1
                and encodings[0].lower() == "chunked", "MCP fixture received invalid response framing")
        return read_chunked_body(response.fp)
    length = None
    if lengths:
        require(len(lengths) == 1 and lengths[0].isascii() and lengths[0].isdigit() and len(lengths[0]) <= 5,
                "MCP fixture received invalid response framing")
        length = int(lengths[0])
        require(length <= 65536, "MCP fixture reply exceeded its bound")
    body = response.read(65537)
    require(len(body) <= 65536, "MCP fixture reply exceeded its bound")
    require(length is None or len(body) == length, "MCP fixture received an incomplete response")
    return body


def single_sse_data(body):
    events = []
    fields = []
    for line in body.splitlines():
        name, _, value = line.partition(b":")
        if name == b"data":
            fields.append(value.removeprefix(b" "))
        elif not line and fields:
            events.append(b"\n".join(fields))
            fields.clear()
    require(len(events) == 1 and not fields, "fixed MCP fixture expected exactly one complete SSE data event")
    return events[0]


def unique_members(pairs):
    result = dict(pairs)
    require(len(result) == len(pairs), "MCP response has duplicate JSON members")
    return result


class Client:
    request_ids = count(1)

    def __init__(self, port, token):
        self.port, self.token, self.session = port, token, None
        self.request_id = None

    def rpc(self, method, params=None, path="/mcp", claimed_schema=None, *, probe=None):
        rpc = {"jsonrpc": "2.0", "method": method, "params": params or {}}
        if method != "notifications/initialized":
            self.request_id = next(self.request_ids)
            rpc["id"] = self.request_id
        headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
                   "Authorization": f"Bearer {self.token}", "MCP-Protocol-Version": VERSION}
        if probe is not None:
            headers[PROBE_HEADER] = probe
        elif method in ("tools/call", "resources/read"):
            headers[PROBE_HEADER] = str(self.request_id)
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        if claimed_schema is not None:
            headers[SCHEMA_HEADER] = claimed_schema
        with_connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
        try:
            with_connection.request("POST", path, canonical(rpc), headers)
            response = with_connection.getresponse()
            status = response.status
            session = response.getheader("Mcp-Session-Id")
            require(not self.session or not session or session == self.session,
                    "gateway changed the active MCP session")
            if session:
                self.session = session
            try:
                body = read_reply_body(response)
            finally:
                response.close()
            if "text/event-stream" in response.getheader("Content-Type", ""):
                body = single_sse_data(body)
            if not body or (status >= 400 and not body.startswith(b"{")):
                return status, {}
            return status, json.loads(body, object_pairs_hook=unique_members)
        finally:
            with_connection.close()

    def initialize(self):
        status, result = self.rpc("initialize", {"protocolVersion": VERSION, "capabilities": {},
                                                 "clientInfo": {"name": "stdlib-fixture", "version": "1"}})
        require(status == 200 and result["result"]["protocolVersion"] == VERSION, "MCP version negotiation differed")
        require(bool(self.session), "gateway did not establish a stateful MCP session")
        require(self.rpc("notifications/initialized")[0] == 202, "initialization notification refused")


def rejected(reply):
    status, body = reply
    return status >= 400 or "error" in body or body.get("result", {}).get("isError") is True


def invoke(client, arguments, name=TOOL):
    return client.rpc("tools/call", {"name": name, "arguments": arguments})


def discover(client, kind):
    status, body = client.rpc(kind + "/list")
    require(status == 200 and body.keys() == {"jsonrpc", "id", "result"}
            and body["jsonrpc"] == "2.0" and type(body["id"]) is int and body["id"] == client.request_id
            and isinstance(body["result"], dict) and body["result"].keys() == {kind}
            and isinstance(body["result"][kind], list), "MCP discovery did not return a correlated result")
    return body["result"][kind]


def expect_tools(client, expected):
    require(discover(client, "tools") == expected, "discovery differs from the enrolled descriptor")


def expect_hidden(client):
    expect_tools(client, [])
    require(discover(client, "resources") == [], "inactive token could discover resources")


def read_counts(server):
    return (server.methods.count("tools/call"), server.methods.count("resources/read"),
            server.reads, server.resource_reads)


def drain_upstream(server):
    # The single-threaded peer answers this only after preceding connections.
    connection = http.client.HTTPConnection("127.0.0.1", server.server_port, timeout=5)
    try:
        connection.request("GET", "/mcp", headers={"Authorization": f"Bearer {server.key}"})
        response = connection.getresponse()
        require(response.status == 405 and response.read(1) == b"", "could not drain the fixed upstream")
    finally:
        connection.close()


def observe_denied_reads(process, server, expected):
    # Check for deferred traffic while the gateway can still dispatch it.
    time.sleep(DENIAL_OBSERVATION_SECONDS)
    require(process.poll() is None, "gateway stopped during the denial observation")
    drain_upstream(server)
    require(process.poll() is None, "gateway stopped before the denial observation completed")
    require(read_counts(server) == expected, "an inactive grant reached the running upstream")


def expect_fixed_reads(client, server):
    before = read_counts(server)
    attempts = len(server.attempted_probes)
    completions = len(server.completed_probes)
    status, body = invoke(client, {"resource": URI})
    tool_probe = str(client.request_id)
    expected = {"jsonrpc": "2.0", "id": client.request_id,
                "result": {"content": [{"type": "text", "text": ANSWER}], "isError": False}}
    require(status == 200 and body == expected and type(body["id"]) is int
            and body["result"]["isError"] is False, "fixed tool did not return the correlated synthetic result")
    status, body = client.rpc("resources/read", {"uri": URI})
    expected = {"jsonrpc": "2.0", "id": client.request_id,
                "result": {"contents": [{"uri": URI, "mimeType": "text/plain", "text": ANSWER}]}}
    require(status == 200 and body == expected and type(body["id"]) is int,
            "fixed resource read did not return the correlated synthetic result")
    probes = [("tools/call", (tool_probe,)), ("resources/read", (str(client.request_id),))]
    require(read_counts(server) == tuple(total + 1 for total in before)
            and server.attempted_probes[attempts:] == server.completed_probes[completions:] == probes,
            "positive probe IDs did not match their distinct fixed upstream reads")
    return {method: probe[0] for method, probe in probes}


def expect_policy_denials(client, *, probe=None):
    operations = (("tools/call", {"name": TOOL, "arguments": {"resource": URI}}),
                  ("resources/read", {"uri": URI}))
    probes = {}
    for method, arguments in operations:
        status, body = client.rpc(method, arguments, probe=probe)
        error = body.get("error", {})
        require(status == 400 and body.keys() == {"jsonrpc", "id", "error"}
                and body["jsonrpc"] == "2.0" and type(body["id"]) is int and body["id"] == client.request_id
                and error == {"code": -32602, "message": "unknown resource"} and type(error["code"]) is int,
                "inactive grant did not receive the pinned gateway's error-only policy denial")
        probes[method] = str(client.request_id)
    return probes


def denied_session(port, bearer):
    client = Client(port, bearer)
    client.initialize()
    expect_hidden(client)
    return client, expect_policy_denials(client)


class ReloadDeadlineExceeded(RuntimeError):
    pass


@contextmanager
def bounded_reload(seconds):
    deadline = time.monotonic() + seconds

    def expire(_signum=None, _frame=None):
        raise ReloadDeadlineExceeded("MCP grant transition exceeded its wall-clock limit")

    def check_time():
        if time.monotonic() >= deadline:
            expire()

    require(signal.getitimer(signal.ITIMER_REAL) == (0, 0), "the fixture needs an unused process alarm")
    previous = signal.signal(signal.SIGALRM, expire)
    try:
        signal.setitimer(signal.ITIMER_REAL, max(0.000001, deadline - time.monotonic()))
        yield check_time
        check_time()
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, previous)


def exercise(port, server, mint, good_token):
    client = Client(port, good_token)
    client.initialize()
    expect_tools(client, [TOOL_VIEW])
    status, body = client.rpc("resources/list")
    require(status == 200 and [r["uri"] for r in body["result"]["resources"]] == [URI], "resource discovery was not scoped")
    expect_fixed_reads(client, server)
    # A dedicated signed identity makes the audit event observable without
    # relying on the marker the logger is supposed to discard.
    before_redaction = read_counts(server)
    prior_attempts = len(server.attempted_probes)
    for (run, attempt), marker in INVALID_PROBES.items():
        redaction_probe = Client(port, mint(run=run, attempt=attempt))
        redaction_probe.initialize()
        status, body = redaction_probe.rpc("tools/list", probe=marker)
        require(status == 200 and body == {"jsonrpc": "2.0", "id": redaction_probe.request_id, "result": {"tools": []}},
                "redaction probe did not return a correlated discovery result")
        expect_policy_denials(redaction_probe, probe=marker)
    drain_upstream(server)
    require(read_counts(server) == before_redaction, "a denied redaction read reached the upstream")

    prior = server.methods.count("tools/call"), server.methods.count("resources/read")
    for arguments in ({"resource": "fixture://peer"}, {}, {"resource": 17}, {"resource": URI, "extra": True}):
        status, body = invoke(client, arguments)
        require(status == 200 and body.get("result", {}).get("isError") is True, "argument guard did not return MCP isError")
    require(rejected(invoke(client, {"resource": URI}, "peer_tool")), "unlisted tool call did not reject")
    require(rejected(client.rpc("resources/read", {"uri": "fixture://peer"})), "foreign resource did not reject")
    require(prior == (server.methods.count("tools/call"), server.methods.count("resources/read")),
            "a denied invocation reached the upstream")
    authorized_calls = server.methods.count("tools/call"), server.methods.count("resources/read")
    for claims in ({"project": "peer"}, {"role": "reviewer"}, {"run": "peer-run"}, {"attempt": "peer-attempt"}):
        other = Client(port, mint(**claims))
        other.initialize()
        expect_tools(other, [])
        status, resources = other.rpc("resources/list")
        require(status == 200 and resources["result"]["resources"] == [], "foreign claims saw resource discovery")
        require(rejected(invoke(other, {"resource": URI})), "foreign claim called the cached tool identity")
        require(rejected(other.rpc("resources/read", {"uri": URI})), "foreign claim read the fixed resource")
    require((server.methods.count("tools/call"), server.methods.count("resources/read")) == authorized_calls,
            "foreign claims reached the fixed tool or resource")
    old_count = len(server.methods)
    for claims in ({"aud": "peer-mcp"}, {"exp": int(time.time()) - 300}):
        require(Client(port, mint(**claims)).rpc("tools/list")[0] in (401, 403), "invalid bearer was not rejected over HTTP")
    require(client.rpc("tools/list", path="/other")[0] == 404 and len(server.methods) == old_count,
            "invalid credentials or a foreign route reached the upstream")

    server.outage = True
    require(rejected(invoke(client, {"resource": URI})), "upstream outage produced a successful result")
    outage_probe = ("tools/call", (str(client.request_id),))
    server.outage = False
    tool_calls, resource_calls, tool_reads, resource_reads = before_redaction
    expected = (tool_calls + 1, resource_calls, tool_reads, resource_reads)
    drain_upstream(server)
    require(read_counts(server) == expected and server.attempted_probes[prior_attempts:] == [outage_probe],
            "the outage probe was not the only upstream read attempt during denial and outage checks")
    return client, expected


def exercise_schema_pin(port, server, token, schema):
    client = Client(port, token)
    client.initialize()
    expect_tools(client, [TOOL_VIEW])
    arguments = {"name": TOOL, "arguments": {"resource": URI}}
    changed = {**schema, "required": []}

    forged = schema_digest(changed)
    prior = server.reads
    require(not rejected(client.rpc("tools/call", arguments, claimed_schema=forged)) and server.reads == prior + 1,
            "reviewed route did not replace the caller's different schema pin")

    # Stop one forwarded call after gateway admission and before the upstream
    # takes the lock for the atomic schema check and the fixed-resource read.
    server.pause_read = True
    prior = server.reads
    with ThreadPoolExecutor(max_workers=1) as executor:
        pending = executor.submit(client.rpc, "tools/call", arguments, claimed_schema=forged)
        try:
            require(server.read_arrived.wait(2), "forwarded call never reached the operation barrier")
            with server.schema_lock:
                server.schema = changed
        finally:
            server.release_read.set()
        racing = pending.result(timeout=5)
    server.pause_read = False
    expected = {"isError": True, "content": [{"type": "text", "text": "tool schema changed"}]}
    require(racing[0] == 200 and racing[1].get("result") == expected and server.reads == prior,
            "concurrent schema change did not prevent the fixed read")
    require(rejected(client.rpc("tools/list")), "fresh discovery exposed the changed schema under enforced route")
    require(rejected(client.rpc("tools/call", arguments, claimed_schema=forged)) and server.reads == prior,
            "cached invocation crossed the schema boundary")

    with server.schema_lock:
        server.schema = schema
    expect_tools(client, [TOOL_VIEW])
    require(not rejected(client.rpc("tools/call", arguments)) and server.reads == prior + 1,
            "restoring the enrolled schema did not restore the fixed read")


def verify_audit(path, tokens, key, probes_by_decision, *, check_redaction=False):
    text = path.read_text()
    events = [json.loads(line) for line in text.splitlines() if line.startswith("{")]
    require(not any(value in text for value in (*tokens, key, ANSWER, URI, "fixture://peer", *INVALID_PROBES.values())),
            "audit logged an input or result")
    if check_redaction:
        for identity in INVALID_PROBES:
            redaction_events = [item for item in events
                                if (item.get("factory.run"), item.get("factory.attempt")) == identity]
            for method, status in (("tools/list", 200), ("tools/call", 400), ("resources/read", 400)):
                observed = [item for item in redaction_events if item.get("mcp.method.name") == method]
                require(len(observed) == 1 and observed[0].get("http.status") == status
                        and observed[0].get("factory.probe") in (None, ""),
                        "invalid probe did not produce a redacted, attributed audit event")
    for status, (run, attempt), probes in probes_by_decision:
        for method, probe in probes.items():
            observed = [item for item in events if item.get("factory.probe") == probe]
            require(len(observed) == 1 and observed[0].get("mcp.method.name") == method
                    and observed[0].get("http.status") == status
                    and observed[0].get("factory.run") == run and observed[0].get("factory.attempt") == attempt
                    and (status != 200 or method != "tools/call" or observed[0].get("gen_ai.tool.name") == TOOL),
                    "audit could not attribute the named read decision to its trusted run and attempt")


def main():
    if len(sys.argv) != 2 or platform.system() != "Darwin" or platform.machine() != "arm64":
        raise SystemExit("Usage on macOS arm64: python3 -I scripts/check-mcp-gateway.py ABS_AGENTGATEWAY_1_8_0")
    binpath = Path(sys.argv[1])
    require(binpath.is_absolute(), "use the absolute path to the pinned gateway")
    with binpath.open("rb") as binary:
        require(hashlib.file_digest(binary, "sha256").hexdigest() == GATEWAY["SHA256"], "gateway SHA-256 differs")
    schema = enrolled_schema()
    os.umask(0o077)
    with TemporaryDirectory(prefix="factory-mcp-", dir="/tmp") as directory:
        root = Path(directory).resolve()
        mint, tokens = issuer(root)
        key = secrets.token_urlsafe(32)
        good_token = mint()
        with upstream(key, tokens) as server:
            port = GATEWAY["free_port"]()
            route = root / "mcp.yaml"
            write_route(route, port, server.server_port, key, "current", schema)
            sandbox = GATEWAY["reviewed_sandbox"](port, server.server_port, f"localhost:{server.server_port}")
            next_claims = {"run": REPLACEMENT_IDENTITY[0], "attempt": REPLACEMENT_IDENTITY[1]}
            next_token = mint(jti="next", **next_claims)
            retired_id_token = mint(jti="current", **next_claims)
            with GATEWAY["gateway_process"](binpath, root, route, [port], sandbox) as process:
                cached, before = exercise(port, server, mint, good_token)
                original_session = cached.session
                replacement = Client(port, next_token)
                replacement.initialize()
                expect_hidden(replacement)
                before_denied = expect_policy_denials(replacement)
                require(before == read_counts(server), "replacement session reached the upstream before grant reload")

                staged = root / "replacement.yaml"
                write_route(staged, port, server.server_port, key, "next", schema, identity=REPLACEMENT_IDENTITY)
                expect_tools(cached, [TOOL_VIEW])
                require([resource["uri"] for resource in discover(cached, "resources")] == [URI],
                        "original session did not see the enrolled resource before the swap")
                original_probes = expect_fixed_reads(cached, server)
                with bounded_reload(5) as check_time:
                    os.replace(staged, route)
                    while True:
                        check_time()
                        require(process.poll() is None, "gateway stopped during grant reload")
                        views = discover(replacement, "tools")
                        if views == [TOOL_VIEW]:
                            break
                        require(views == [], "replacement saw an unexpected tool inventory")
                        time.sleep(0.025)
                    require([resource["uri"] for resource in discover(replacement, "resources")] == [URI],
                            "replacement resource discovery differs from the enrolled resource")
                    replacement_probes = expect_fixed_reads(replacement, server)
                    fresh_replacement = Client(port, next_token)
                    fresh_replacement.initialize()
                    expect_tools(fresh_replacement, [TOOL_VIEW])
                    require([resource["uri"] for resource in discover(fresh_replacement, "resources")] == [URI],
                            "fresh replacement session did not discover the enrolled resource")
                    fresh_replacement_probes = expect_fixed_reads(fresh_replacement, server)
                    expected = tuple(total + 3 for total in before)
                    cached_denied = expect_policy_denials(cached)
                    expect_hidden(cached)
                    require(cached.session == original_session, "cached probes did not retain the original MCP session")
                    retired, fresh_denied = denied_session(port, good_token)
                    retired_id, retired_id_denied = denied_session(port, retired_id_token)
                    require(len({original_session, replacement.session, fresh_replacement.session,
                                 retired.session, retired_id.session}) == 5,
                            "transition probes need distinct MCP sessions")
                observe_denied_reads(process, server, expected)
                confirmed_cached_denied = expect_policy_denials(cached)
                confirmed_fresh_denied = expect_policy_denials(retired)
                confirmed_retired_id_denied = expect_policy_denials(retired_id)
                confirmed_replacement_probes = expect_fixed_reads(replacement, server)
                confirmed_fresh_replacement_probes = expect_fixed_reads(fresh_replacement, server)
                expected = tuple(total + 2 for total in expected)
                observe_denied_reads(process, server, expected)
            drain_upstream(server)
            require(expected == read_counts(server), "an inactive session reached the upstream before shutdown")
            verify_audit(root / "gateway.log", tokens, key, (
                (200, ORIGINAL_IDENTITY, original_probes),
                (200, REPLACEMENT_IDENTITY, replacement_probes),
                (200, REPLACEMENT_IDENTITY, fresh_replacement_probes),
                (200, REPLACEMENT_IDENTITY, confirmed_replacement_probes),
                (200, REPLACEMENT_IDENTITY, confirmed_fresh_replacement_probes),
                (400, REPLACEMENT_IDENTITY, before_denied),
                (400, REPLACEMENT_IDENTITY, retired_id_denied),
                (400, ORIGINAL_IDENTITY, cached_denied),
                (400, ORIGINAL_IDENTITY, fresh_denied),
                (400, ORIGINAL_IDENTITY, confirmed_cached_denied),
                (400, ORIGINAL_IDENTITY, confirmed_fresh_denied),
                (400, REPLACEMENT_IDENTITY, confirmed_retired_id_denied),
            ), check_redaction=True)
            # Recheck the same replacement policy after an ordinary restart.
            with GATEWAY["gateway_process"](binpath, root, route, [port], sandbox) as process:
                new = Client(port, next_token)
                new.initialize()
                expect_tools(new, [TOOL_VIEW])
                require([resource["uri"] for resource in discover(new, "resources")] == [URI],
                        "resource discovery differs after restart")
                restart_probes = expect_fixed_reads(new, server)
                exercise_schema_pin(port, server, next_token, schema)

                before_restart_denials = read_counts(server)
                restart_retired, restart_denied = denied_session(port, good_token)
                restart_retired_id, restart_id_denied = denied_session(port, retired_id_token)
                require(len({new.session, restart_retired.session, restart_retired_id.session}) == 3,
                        "restart probes need distinct MCP sessions")
                observe_denied_reads(process, server, before_restart_denials)
            drain_upstream(server)
            require(before_restart_denials == read_counts(server), "retired grant reached the restarted upstream")
            verify_audit(root / "gateway.log", tokens, key, (
                (200, REPLACEMENT_IDENTITY, restart_probes),
                (400, ORIGINAL_IDENTITY, restart_denied),
                (400, REPLACEMENT_IDENTITY, restart_id_denied),
            ))
            require(server.bad_credentials == 0, "upstream received anything other than its dedicated fixture credential")
            require(not server.forwarded_bearer, "inbound bearer escaped into an upstream request")
            initialized = sorted(server.initializers)
            require(initialized == [VERSION], "gateway upstream initialize version changed")
        print(json.dumps({"engine": "Agentgateway 1.8.0", "mcp_protocol": VERSION, "upstream_initialize_versions": initialized,
                          "artifact_sha256": GATEWAY["SHA256"], "synthetic_only": True,
                          "fixed_tool_and_resource": True, "arguments_denied_before_upstream": True,
                          "foreign_claims_wrong_audience_expiry_denied": True, "replaced_grant_denied_after_restart": True,
                          "cached_grant_denied_after_live_reload": True,
                          "discovery_rejects_schema_drift": True, "outage_no_retry": True,
                          "fixed_upstream_blocks_drifted_and_racing_calls": True, "schema_sha256": schema_digest(schema),
                          "inbound_bearer_absent_from_upstream_requests": True,
                          "separate_upstream_auth_and_redacted_audit": True}, sort_keys=True))


if __name__ == "__main__":
    main()
