"""Independent loopback-package TLS peer for the isolated Linux gateway drill."""
import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import re
import secrets
import socket
import ssl

ROOT = Path(__file__).resolve().parent
EXPECTED = json.loads((ROOT / "expected.json").read_bytes())
SSE = (ROOT / "peer-sse").read_bytes()


class Peer(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        mode = (ROOT / "case").read_text()
        size = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(size) if 1 <= size <= 65536 else b""
        data = json.loads(raw) if raw else None
        transport = {"host": self.headers.get("Host"), "sni": self.connection.fixture_sni,
                     "tls_version": self.connection.version()}
        dispatch = self.headers.get("X-Client-Request-Id", "")
        matched = (self.path == "/v1/responses" and data == EXPECTED and re.fullmatch(r"[a-f0-9]{64}", dispatch)
                   and self.headers.get_all("Authorization") == ["Bearer dummy-upstream-only"]
                   and set(map(str.lower, self.headers)) == {"host", "accept", "content-type", "content-length",
                                                               "authorization", "x-client-request-id"}
                   and transport == {"host": "approved.test", "sni": "approved.test", "tls_version": "TLSv1.3"})
        provider_id = "req_factory_" + secrets.token_hex(16)
        print(json.dumps({"mode": mode, "matched": bool(matched), "provider_request_id": provider_id,
                          "dispatch": dispatch, "bytes": size, "sha256": hashlib.sha256(raw).hexdigest(), "transport": transport}), flush=True)
        if mode == "loss" and matched:
            self.close_connection = True
            self.connection.shutdown(socket.SHUT_RDWR)
            return
        payload = SSE if matched else b""
        self.send_response(200 if matched else 400)
        if matched:
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("X-Request-Id", provider_id)
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)


context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.minimum_version = ssl.TLSVersion.TLSv1_3
context.set_alpn_protocols(["http/1.1"])
context.set_servername_callback(lambda conn, name, _: setattr(conn, "fixture_sni", name))
context.load_cert_chain(ROOT / "server.pem", ROOT / "server.key")
with HTTPServer(("198.18.101.6", 18443), Peer) as server:
    server.socket = context.wrap_socket(server.socket, server_side=True)
    server.serve_forever()
