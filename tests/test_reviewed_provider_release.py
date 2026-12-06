from contextlib import contextmanager, redirect_stdout
from datetime import datetime, timedelta, timezone
import io
import json
from pathlib import Path
import runpy
import sys
import tarfile
import time
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

release = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/reviewed-provider-release.py"))
GLOBALS = release["prepare"].__globals__


class ReviewedReleaseTest(unittest.TestCase):
    def setUp(self):
        temporary = TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.work = Path(temporary.name).resolve()
        self.bin = Path(sys.executable).resolve()
        self.token = b"sk-fixture-only-token-123456"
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
                                    peer="8.8.8.8", listen=18191, callback=18192, observed_model="gpt-6.2-sol",
                                    upstream_credential_sha256=release["digest"](self.token))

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
        manifest, _, egress, _, _ = release["verified_release"](self.work, pins["release_sha256"], file, digest)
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

    def test_release_captures_each_pinned_staging_input_once(self):
        pins = self.prepare()
        file, digest = self.approval(pins)
        verify = release["verified_release"]
        capture = Mock(wraps=release["sealed_bytes"])
        credential = Mock(side_effect=AssertionError("release validation must be keyless"))
        with patch.dict(verify.__globals__, {"sealed_bytes": capture, "credential_bytes": credential}):
            manifest, _, _, _, assets = verify(self.work, pins["release_sha256"], file, digest)
        reads = capture.call_args_list
        for name in ("route.yaml", "roots.pem"):
            self.assertEqual(sum(call.args[0] == self.work / name for call in reads), 1)
        self.assertEqual({
            "route.yaml": manifest["host_route_sha256"],
            "issuer.pem": manifest["tls_peer_policy_sha256"],
        }, {name: release["digest"](data) for name, data in assets.items()})
        credential.assert_not_called()
        self.assertFalse((self.work / "upstream.token").exists())
        self.assertEqual(manifest["upstream_credential_sha256"], release["digest"](self.token))
        self.assertEqual(manifest["credential_source"], "macos-keychain-v1")
        self.assertEqual(manifest["schema_version"], 2)
        for saved in self.work.iterdir():
            if saved.is_file():
                self.assertNotIn(self.token.strip(), saved.read_bytes())

    def test_occupied_trace_refused_before_approval_or_keychain_access(self):
        self.args.pool = self.args.review_dir = self.work
        (self.work / "gateway.log").symlink_to(self.work / "missing")
        lookup = Mock()
        with patch.dict(GLOBALS, {"credential_bytes": lookup}), self.assertRaisesRegex(ValueError, "fresh gateway trace"):
            release["activate"](self.args)
        lookup.assert_not_called()

    def test_preparation_requires_independent_pin_without_resolving_credential(self):
        self.args.upstream_credential_sha256 = None
        credential = Mock(side_effect=AssertionError("preparation must be keyless"))
        with patch.dict(GLOBALS, {"credential_bytes": credential}):
            with self.assertRaises(ValueError):
                self.prepare()
            self.assertFalse((self.work / "release.json").exists())
            self.args.upstream_credential_sha256 = release["digest"](self.token)
            self.prepare()
        credential.assert_not_called()

    def test_legacy_host_file_is_refused_before_preparation_or_verification(self):
        token_file = self.seal("upstream.token", self.token)
        lookup = Mock(side_effect=AssertionError("credential lookup must not run"))
        with patch.dict(GLOBALS, {"credential_bytes": lookup}):
            with self.assertRaises(ValueError) as failure:
                self.prepare()
            self.assertNotIn(self.token, str(failure.exception).encode())
            self.assertFalse((self.work / "release.json").exists())
            self.assertEqual(token_file.read_bytes(), self.token)
            token_file.unlink()
            pins = self.prepare()
            file, digest = self.approval(pins)
            token_file.symlink_to(self.work / "missing")
            with self.assertRaises(ValueError):
                release["verified_release"](self.work, pins["release_sha256"], file, digest)
        lookup.assert_not_called()

    def test_old_release_schema_is_refused_even_with_matching_pin(self):
        pins = self.prepare()
        file, digest = self.approval(pins)
        manifest_path = self.work / "release.json"
        previous = json.loads(manifest_path.read_bytes())
        previous["schema_version"] = 1
        del previous["credential_source"]
        manifest_path.unlink()
        data = release["canonical"](previous)
        self.seal("release.json", data)
        lookup = Mock(side_effect=AssertionError("credential lookup must not run"))
        with patch.dict(GLOBALS, {"credential_bytes": lookup}):
            with self.assertRaises(ValueError):
                release["verified_release"](self.work, release["digest"](data), file, digest)
        lookup.assert_not_called()

    def test_activation_refuses_rotated_credential_before_touching_guests(self):
        pins = self.prepare()
        self.args.enrollment, self.args.enrollment_sha256 = self.approval(pins)
        self.args.release_sha256 = pins["release_sha256"]
        self.args.pool = self.work / "pool"
        self.args.review_dir = self.work / "review"
        self.args.pool.mkdir(mode=0o700)
        self.args.review_dir.mkdir(mode=0o700)
        rotated = b"sk-fixture-rotated-token-123456"
        seen = []

        def read_credential():
            self.assertEqual(seen, ["builder checked", "authorizer ready"])
            return rotated

        @contextmanager
        def ready_authorizer(_command, _directory, _stdout, _stderr):
            seen.append("authorizer ready")
            output = release["canonical"]({"address": "127.0.0.1:18192",
                                           "review_socket": str(self.args.review_dir / "review.sock")})
            yield SimpleNamespace(stdout=io.BytesIO(output))

        lookup = Mock(side_effect=read_credential)
        with patch.dict(GLOBALS, {"credential_bytes": lookup}), \
                patch.dict(release["LINUX"], {"verify_builder_runtime": lambda _guest: seen.append("builder checked")}), \
                patch.dict(release["GATEWAY"], {"local_process": ready_authorizer}), \
                patch("subprocess.check_output", return_value=b"limactl version 2.2.1\n"), \
                patch("select.select", return_value=([True], [], [])), \
                patch("subprocess.run") as guest:
            with self.assertRaisesRegex(ValueError, "upstream credential differs") as failure:
                release["activate"](self.args)
        lookup.assert_called_once_with()
        guest.assert_not_called()
        self.assertNotIn(rotated, str(failure.exception).encode())
        self.assertFalse((self.work / "upstream.token").exists())
        self.assertNotIn(rotated, (self.work / "authorizer.log").read_bytes())

    def test_custodian_archive_uses_the_approved_inputs(self):
        pins = self.prepare()
        file, digest = self.approval(pins)
        manifest, _, _, _, assets = release["verified_release"](self.work, pins["release_sha256"], file, digest)
        assets["upstream.token"] = self.token
        staging = self.work / "staging"
        staging.mkdir(mode=0o700)
        linux = release["LINUX"]["supervised_linux"]

        class Staged(Exception):
            pass

        def guest(*args, data=None, root=True):
            if args[0] == "test":
                return b""
            if args == ("findmnt", "-rn", "-o", "FSTYPE"):
                return b"tmpfs\n"
            if args == ("findmnt", "-rn", "-T", "/run", "-o", "TARGET,FSTYPE"):
                return b"/run tmpfs\n"
            if args[0:2] == ("/bin/bash", "-c") and args[-1] == "factory-worker-credential":
                return b"builder-credential-storage=tmpfs\n"
            if args[0] == "/bin/bash":
                if args[4] == "asset-state":
                    return b"measured\n"
                if args[4] == "cleanup":
                    return b""
                if args[4] == "setup-external":
                    with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as archive:
                        self.assertEqual(archive.getnames(), list(assets))
                        for member in archive.getmembers():
                            self.assertEqual(archive.extractfile(member).read(), assets[member.name])
                    raise Staged()
            self.fail(f"unexpected custodian operation {args[0]}")

        def stage(snapshot):
            return linux(staging, guest, self.args.builder_home, self.bin, "/unused-relay", 18192,
                         None, None, None, None, custodian=(guest, self.args.gateway_home, None),
                         approved=manifest, lease_expiry=int(time.time()) + 60, approved_assets=snapshot)

        with patch.dict(linux.__wrapped__.__globals__, {
            "LINUX_SHA256": release["measured_binary"](self.bin),
            "boot_id": Mock(side_effect=["builder", "custodian"]),
            "relay_uid": lambda guest: "501",
        }):
            with self.assertRaisesRegex(ValueError, "snapshots differ"):
                with stage({**assets, "issuer.pem": b"different synthetic trust bytes"}):
                    self.fail("invalid snapshot reached readiness")
            with self.assertRaisesRegex(ValueError, "snapshots differ"):
                with stage({**assets, "upstream.token": b"different-synthetic-key"}):
                    self.fail("unapproved credential reached readiness")
            with self.assertRaises(Staged):
                with stage(assets):
                    self.fail("mock setup unexpectedly reached readiness")

    def test_approved_trace_keeps_only_typed_correlation_fields(self):
        model = "gpt-6.2-sol"
        valid = {"factory.dispatch_id": "a" * 64, "factory.provider_request_id": "req_fixture",
                 "gen_ai.request.model": model, "gen_ai.response.model": model,
                 "gen_ai.usage.input_tokens": 7, "gen_ai.usage.output_tokens": 3}
        rows = [
            {**valid, "headers": {"Authorization": self.token.decode()}, "prompt": "sensitive fixture message"},
            {**valid, "factory.provider_request_id": "req_" + self.token.decode()},
            {**valid, "gen_ai.response.model": "unexpected-model"},
        ]
        raw = self.token + b"\n" + b"\n".join(release["canonical"](row) for row in rows)
        trace = release["LINUX"]["approved_trace"](raw, {"model": model, "observed_model": model}, self.token)
        self.assertEqual([json.loads(line) for line in trace.splitlines()], [valid])
        self.assertNotIn(self.token, trace)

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
