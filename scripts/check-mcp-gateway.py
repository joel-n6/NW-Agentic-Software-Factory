#!/usr/bin/env python3
"""Exercise one fixed read-only MCP route through the pinned stock gateway."""

import base64
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import hashlib
import http.client
from http.server import HTTPServer
import json
import os
from pathlib import Path
import platform
import runpy
import secrets
import subprocess
import sys
from tempfile import TemporaryDirectory
from threading import Event, Lock, Thread
import time

GATEWAY = runpy.run_path(str(Path(__file__).with_name("check-model-gateway.py")))
VERSION = "2025-06-18"
ISSUER = "https://issuer.fixture.invalid"
AUDIENCE = "fixture-mcp"
URI = "fixture://approved"
TOOL = "read_fixed"
ANSWER = "synthetic fixed read result"
TOOL_SCHEMA = {"type": "object", "properties": {"resource": {"type": "string", "const": URI}},
               "required": ["resource"], "additionalProperties": False}
TOOL_VIEW = {"name": TOOL, "description": "Read the fixed synthetic record.", "inputSchema": TOOL_SCHEMA}
SCHEMA_HEADER = "x-factory-tool-schema-sha256"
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
                  "run": "fixture-run", "attempt": "fixture-attempt", **overrides}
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
            self.reply(405)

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
        body = self.read_body()
        if not self.accepted_transport(body):
            return
        request = json.loads(body)
        method, params = request["method"], request.get("params", {})
        self.server.methods.append(method)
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
        elif method == "resources/read" and params.get("uri") == URI:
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
        server.outage = False
        server.schema_lock = Lock()
        server.pause_read, server.reads = False, 0
        server.read_arrived, server.release_read = Event(), Event()
        server.initializers = set()
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server
        finally:
            server.shutdown()
            thread.join(timeout=5)


def write_route(path, port, upstream_port, key, active_jti, schema):
    claims = ('jwt.sub == "fixture-reader" && jwt.project == "fixture-project" && jwt.role == "reader" && '
              f'jwt.run == "fixture-run" && jwt.attempt == "fixture-attempt" && jwt.jti == "{active_jti}"')
    condition = ('!(has(mcp.params.arguments) && size(mcp.params.arguments) == 1 && '
                 'has(mcp.params.arguments.resource) && type(mcp.params.arguments.resource) == string && '
                 f'mcp.params.arguments.resource == "{URI}")')
    route = {"config": {"logging": {"format": "json", "level": "info"}, "adminAddr": "off",
                        "statsAddr": "off", "readinessAddr": "off"},
             "frontendPolicies": {"accessLog": {"remove": ["error", "mcp.resource.uri"],
                                                 "add": {"factory.run": "jwt.run", "factory.attempt": "jwt.attempt"}}},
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


class Client:
    def __init__(self, port, token):
        self.port, self.token, self.session, self.next = port, token, None, 0

    def rpc(self, method, params=None, path="/mcp", claimed_schema=None):
        self.next += 1
        rpc = {"jsonrpc": "2.0", "method": method, "params": params or {}}
        if method != "notifications/initialized":
            rpc["id"] = self.next
        headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
                   "Authorization": f"Bearer {self.token}", "MCP-Protocol-Version": VERSION}
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        if claimed_schema is not None:
            headers[SCHEMA_HEADER] = claimed_schema
        with_connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
        try:
            with_connection.request("POST", path, canonical(rpc), headers)
            response = with_connection.getresponse()
            status = response.status
            self.session = response.getheader("Mcp-Session-Id") or self.session
            body = response.read(65537)
            require(len(body) <= 65536, "MCP fixture reply exceeded its bound")
            if "text/event-stream" in response.getheader("Content-Type", ""):
                body = next((line[6:] for line in body.splitlines() if line.startswith(b"data: ")), b"")
            if not body or (status >= 400 and not body.startswith(b"{")):
                return status, {}
            return status, json.loads(body)
        finally:
            with_connection.close()

    def initialize(self):
        status, result = self.rpc("initialize", {"protocolVersion": VERSION, "capabilities": {},
                                                 "clientInfo": {"name": "stdlib-fixture", "version": "1"}})
        require(status == 200 and result["result"]["protocolVersion"] == VERSION, "MCP version negotiation differed")
        require(self.rpc("notifications/initialized")[0] == 202, "initialization notification refused")


def rejected(reply):
    status, body = reply
    return status >= 400 or "error" in body or body.get("result", {}).get("isError") is True


def invoke(client, arguments, name=TOOL):
    return client.rpc("tools/call", {"name": name, "arguments": arguments})


def expect_tools(client, expected):
    status, body = client.rpc("tools/list")
    require(status == 200 and body["result"]["tools"] == expected, "discovery differs from the enrolled descriptor")


def exercise(port, server, mint, good_token):
    client = Client(port, good_token)
    client.initialize()
    expect_tools(client, [TOOL_VIEW])
    status, body = client.rpc("resources/list")
    require(status == 200 and [r["uri"] for r in body["result"]["resources"]] == [URI], "resource discovery was not scoped")
    status, body = invoke(client, {"resource": URI})
    require(status == 200 and body["result"] == {"content": [{"type": "text", "text": ANSWER}], "isError": False},
            "fixed tool did not return the synthetic result")
    status, body = client.rpc("resources/read", {"uri": URI})
    require(status == 200 and body["result"]["contents"][0]["text"] == ANSWER, "fixed resource read failed")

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
    old_count = server.methods.count("tools/call")
    require(rejected(invoke(client, {"resource": URI})), "upstream outage produced a successful result")
    require(server.methods.count("tools/call") == old_count + 1, "outage unexpectedly repeated the call")
    server.outage = False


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


def verify_audit(path, tokens, key):
    text = path.read_text()
    events = [json.loads(line) for line in text.splitlines() if line.startswith("{")]
    require(not any(value in text for value in (*tokens, key, ANSWER, URI, "fixture://peer")),
            "audit logged an input or result")
    require(any(item.get("mcp.method.name") == "tools/call" and item.get("gen_ai.tool.name") == TOOL
                and item.get("factory.run") == "fixture-run" and item.get("factory.attempt") == "fixture-attempt"
                for item in events), "audit could not find trusted run and attempt claims")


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
            with GATEWAY["gateway_process"](binpath, root, route, [port], sandbox):
                exercise(port, server, mint, good_token)
            verify_audit(root / "gateway.log", tokens, key)
            # Change the reviewed one-grant allowlist. A previously discovered
            # tool name grants no permission on the replacement policy.
            next_token = mint(jti="next")
            write_route(route, port, server.server_port, key, "next", schema)
            with GATEWAY["gateway_process"](binpath, root, route, [port], sandbox):
                old = Client(port, good_token)
                old.initialize()
                expect_tools(old, [])
                old_count = server.methods.count("tools/call")
                require(rejected(invoke(old, {"resource": URI})), "replaced grant still called a cached tool")
                require(server.methods.count("tools/call") == old_count, "replaced grant reached the upstream")
                new = Client(port, next_token)
                new.initialize()
                expect_tools(new, [TOOL_VIEW])
                require(not rejected(invoke(new, {"resource": URI})), "current replacement grant could not read")
                exercise_schema_pin(port, server, next_token, schema)
            verify_audit(root / "gateway.log", tokens, key)
            require(server.bad_credentials == 0, "upstream received anything other than its dedicated fixture credential")
            require(not server.forwarded_bearer, "inbound bearer escaped into an upstream request")
            initialized = sorted(server.initializers)
            require(initialized == [VERSION], "gateway upstream initialize version changed")
        print(json.dumps({"engine": "Agentgateway 1.8.0", "mcp_protocol": VERSION, "upstream_initialize_versions": initialized,
                          "artifact_sha256": GATEWAY["SHA256"], "synthetic_only": True,
                          "fixed_tool_and_resource": True, "arguments_denied_before_upstream": True,
                          "foreign_claims_wrong_audience_expiry_denied": True, "replaced_grant_denied_after_restart": True,
                          "discovery_rejects_schema_drift": True, "outage_no_retry": True,
                          "fixed_upstream_blocks_drifted_and_racing_calls": True, "schema_sha256": schema_digest(schema),
                          "inbound_bearer_absent_from_upstream_requests": True,
                          "separate_upstream_auth_and_redacted_audit": True}, sort_keys=True))


if __name__ == "__main__":
    main()
