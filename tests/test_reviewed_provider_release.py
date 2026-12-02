from contextlib import redirect_stdout
from datetime import datetime, timedelta, timezone
import io
import json
from pathlib import Path
import runpy
import sys
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import patch

release = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/reviewed-provider-release.py"))


class ReviewedReleaseTest(unittest.TestCase):
    def setUp(self):
        temporary = TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.work = Path(temporary.name).resolve()
        self.bin = Path(sys.executable).resolve()
        self.token = b"synthetic-upstream-fixture-key\n"
        self.seal("upstream.token", self.token)
        self.seal("roots.pem", b"fixture trust bytes; this test does not start TLS")
        gateway = release["LINUX"]
        original = gateway["LINUX_SHA256"]
        self.addCleanup(gateway.__setitem__, "LINUX_SHA256", original)
        gateway["LINUX_SHA256"] = release["measured_binary"](self.bin)
        builder_home, gateway_home = self.work / "builder-home", self.work / "gateway-home"
        for home, name in ((builder_home, "factory-f03"), (gateway_home, "gateway")):
            home.mkdir(mode=0o700)
            (home / name).mkdir(mode=0o700)
            (home / name / "lima.yaml").write_text("mounts: []\n")
        self.args = SimpleNamespace(directory=self.work, gateway=self.bin, authorizer=self.bin, lima=self.bin,
                                    builder_home=builder_home, gateway_home=gateway_home,
                                    peer="8.8.8.8", listen=18191, callback=18192, observed_model="gpt-6.2-sol")

    def seal(self, name, data):
        path = self.work / name
        release["create_sealed"](path, data)
        return path

    def prepare(self):
        with redirect_stdout(io.StringIO()) as out:
            release["prepare"](self.args)
        return json.loads(out.getvalue())

    def approval(self, pins, **changes):
        terms = {"model": "gpt-6.2-sol", "route": "/v1/responses",
                 "expires_at": (datetime.now(timezone.utc) + timedelta(minutes=1)).isoformat()}
        q = {"host_route_sha256": pins["host_route_sha256"], "tls_peer_policy_sha256": pins["tls_peer_policy_sha256"],
             "projected_request_sha256": pins["projection_sha256"], "model": "gpt-6.2-sol", "dispatches": 1,
             "max_output_tokens": 512, **changes}
        data = release["canonical"]({"host_route_sha256": pins["host_route_sha256"], "reviewed_quote": q, "terms": terms,
            "reviewed_files": {"route": str(self.work / "route.yaml"), "tls_peer_policy": str(self.work / "roots.pem")}})
        return self.seal("terms.json", data), release["digest"](data)

    def test_exact_measured_route_and_terms_before_opening_any_listener(self):
        pins = self.prepare()
        file, digest = self.approval(pins)
        manifest, _, egress, _ = release["verified_release"](self.work, pins["release_sha256"], file, digest)
        plan = json.loads(egress)
        self.assertEqual((plan["destination"], plan["port"], plan["interface"]), ("8.8.8.8/32", 443, "eth0"))
        self.assertEqual(plan["callback"], 18192)
        route = (self.work / "route.yaml").read_bytes()
        self.assertIn(b'hostname: "api.openai.com"', route)
        self.assertIn(b'"host":"api.openai.com"', route)
        self.assertIn(b'host: "8.8.8.8:443"', route.replace(b"hostOverride:", b"host:"))
        self.assertNotIn(self.token.strip(), route)
        self.assertEqual(manifest["projection_sha256"], pins["projection_sha256"])
        for bad in ("0" * 64, "f" * 64):
            with self.assertRaises(ValueError):
                release["verified_release"](self.work, bad, file, digest)
        file.unlink()
        wrong, wrong_digest = self.approval(pins, max_output_tokens=513)
        with self.assertRaises(ValueError):
            release["verified_release"](self.work, pins["release_sha256"], wrong, wrong_digest)
        file.unlink()
        file, digest = self.approval(pins)
        (self.work / "roots.pem").chmod(0o600)
        with self.assertRaises(ValueError):
            release["verified_release"](self.work, pins["release_sha256"], file, digest)

    def test_non_global_peer_or_ambiguous_ports_are_refused(self):
        for ip in ("127.0.0.1", "10.1.2.3", "192.0.2.1", "api.openai.com", "::1", "224.0.0.1"):
            with self.subTest(ip=ip), self.assertRaises(ValueError):
                release["transport"](self.work, ip, 18191, 18192)
        with self.assertRaises(ValueError):
            release["transport"](self.work, "8.8.8.8", 18191, 18191)

    def test_terminal_result_requires_the_independently_reserved_callback(self):
        dispatch = "d" * 64
        model = "gpt-6.2-sol"
        usage = {"input_tokens": 3, "output_tokens": 2}
        response = {"request_id": "fixture-request", "model": model, "usage": usage}
        row = {"factory.provider_request_id": response["request_id"], "factory.dispatch_id": dispatch,
               "gen_ai.request.model": model, "gen_ai.response.model": model,
               "gen_ai.usage.input_tokens": 3, "gen_ai.usage.output_tokens": 2}
        (self.work / "gateway.log").write_text(json.dumps(row) + "\n")
        manifest = {"model": model, "observed_model": model, "authorizer": self.bin}
        pool, terms = self.work / "pool", self.work / "terms.json"
        with patch("subprocess.check_output") as read:
            read.return_value = json.dumps({"dispatch_id": dispatch}).encode()
            trace = release["terminal_trace"](self.work, manifest, response, pool, terms)
            self.assertEqual(trace["dispatch_id"], dispatch)
            read.assert_called_once_with([self.bin, "reserved-dispatch", "--state", str(pool),
                                          "--enrollment", str(terms)], timeout=5)
            read.return_value = json.dumps({"dispatch_id": "e" * 64}).encode()
            with self.assertRaisesRegex(ValueError, "reserved callback"):
                release["terminal_trace"](self.work, manifest, response, pool, terms)
