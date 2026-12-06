from contextlib import contextmanager, redirect_stdout
from datetime import datetime, timedelta, timezone
import io
import json
from pathlib import Path
import runpy
import subprocess
import sys
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch


RELEASE = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/reviewed-provider-release.py"))
GLOBALS = RELEASE["prepare"].__globals__
MODEL = "gpt-6-luna"


class FundedPublicTaskReleaseTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(TemporaryDirectory())).resolve()
        self.release = self.directory("release")
        self.parent = self.directory("owner-ledger")
        self.worker = self.directory("worker")
        self.child = self.directory("child")
        self.review = self.directory("review")
        builder, gateway = self.directory("builder-home"), self.directory("gateway-home")
        for home, instance in ((builder, "factory-f03"), (gateway, "gateway")):
            (home / instance).mkdir(mode=0o700)
            (home / instance / "lima.yaml").write_text("mounts: []\n")
        self.token = b"sk-fixture-only-funded-token-123456"
        binary = Path(sys.executable).resolve()
        self.enterContext(patch.dict(RELEASE["LINUX"], {"LINUX_SHA256": RELEASE["measured_binary"](binary)}))
        now = datetime.now(timezone.utc)
        self.expiry = (now + timedelta(minutes=3)).isoformat()
        prompt = ('Propose one change to the public file tests/sample.py.\n'
                  'Text with `$record`, "quotes", and bindAddress: 127.0.0.1.')
        projection = RELEASE["public_projection"](MODEL, prompt)
        self.binding = {"task_sha256": "a" * 64, "prompt_sha256": RELEASE["digest"](prompt.encode()),
                        "model": MODEL, "funded_public_task": True}
        self.evidence = {
            "ref": {"scope": {"project_id": "synthetic"}, "attempt_id": "one"},
            "request_sha256": "b" * 64, "deadline": self.expiry, "prompt": prompt,
            "projection": {"binding": self.binding, "request_sha256": self.hash_json(projection)},
        }
        self.price = {"schema_version": 1, "model": MODEL, "expires_at": self.expiry}
        self.launch = self.seal(self.release / "task-launch.json", RELEASE["canonical"]({"fixture": "reviewed launch"}))
        self.price_path = self.seal(self.release / "task-price-basis.json", RELEASE["canonical"](self.price))
        self.seal(self.release / "roots.pem", b"isolated TLS trust fixture")
        self.args = SimpleNamespace(
            directory=self.release, gateway=binary, authorizer=binary, lima=binary, builder_home=builder,
            gateway_home=gateway, peer="8.8.8.8", listen=18191, callback=18192, observed_model=MODEL,
            funded_public_task=True, task_price_basis_sha256=self.hash_json(self.price),
            upstream_credential_sha256=RELEASE["digest"](self.token), pool=self.child, review_dir=self.review,
        )
        self.owner = self.enterContext(patch.dict(GLOBALS, {"owner_check": Mock(side_effect=self.authorizer)}))["owner_check"]
        self.credential = self.enterContext(patch.dict(GLOBALS, {
            "credential_bytes": Mock(side_effect=AssertionError("unexpected credential lookup")),
        }))["credential_bytes"]

    def directory(self, name):
        path = self.root / name
        path.mkdir(mode=0o700)
        return path

    def seal(self, path, raw):
        RELEASE["create_sealed"](path, raw)
        return path

    def hash_json(self, obj):
        return RELEASE["digest"](RELEASE["canonical"](obj))

    def authorizer(self, command, _error):
        if command[1] == "public-task-projection":
            self.assertEqual(command[2:], ["--request", str(self.launch)])
            return dict(self.evidence)
        if command[1] in ("verify-task-funding", "fund-task"):
            self.assertEqual(command[command.index("--child-state") + 1], str(self.child))
            return self.funding
        if command[1] == "validate-funded-enrollment":
            self.assertEqual(command[2:], ["--enrollment", str(self.args.enrollment), "--state", str(self.child)])
            return {"reserved_micro_usd": 64000}
        self.fail("unexpected authorizer operation")

    def prepare(self):
        with redirect_stdout(io.StringIO()) as output:
            RELEASE["prepare"](self.args)
        self.pins = json.loads(output.getvalue())
        self.args.release_sha256 = self.pins["release_sha256"]
        enrollment = {
            "host_route_sha256": self.pins["host_route_sha256"],
            "reviewed_files": {"route": str(self.release / "route.yaml"), "tls_peer_policy": str(self.release / "roots.pem")},
            "reviewed_quote": {
                "host_route_sha256": self.pins["host_route_sha256"],
                "tls_peer_policy_sha256": self.pins["tls_peer_policy_sha256"],
                "projected_request_sha256": self.pins["projection_sha256"],
                "model": MODEL, "dispatches": 1, "max_output_tokens": 512, "expires_at": self.expiry,
            },
            "terms": {"model": MODEL, "route": "/v1/responses", "launch": self.evidence["ref"],
                      "expires_at": self.expiry, "pool": {"pool_id": "d" * 64}, "worst_case_micro_usd": 64000},
            "funded_public_task": {"projection": self.evidence["projection"], "price_basis": self.price},
            "worker": {"state_root": str(self.worker), "request_sha256": self.evidence["request_sha256"]},
        }
        self.args.enrollment = self.seal(self.release / "sealed-enrollment.json", RELEASE["canonical"](enrollment))
        self.args.enrollment_sha256 = self.hash_json(enrollment)
        pool = {"schema_version": 1, "pool_id": "c" * 64, "limit_micro_usd": 100000}
        self.args.parent_state = self.parent
        self.args.parent_pool = self.seal(self.parent / "pool.json", RELEASE["canonical"](pool))
        self.args.parent_pool_sha256 = self.hash_json(pool)
        self.funding = {"schema_version": 1, "parent_pool_id": pool["pool_id"], "child_pool_id": "d" * 64,
                        "allocation_sha256": "e" * 64, "release_sha256": self.args.release_sha256,
                        "enrollment_sha256": self.args.enrollment_sha256, "reserved_micro_usd": 64000}
        self.args.parent_receipt = self.seal(self.parent / "debit.json", RELEASE["canonical"](self.funding))
        self.args.parent_receipt_sha256 = self.hash_json(self.funding)
        return enrollment

    def approve(self):
        with redirect_stdout(io.StringIO()) as output:
            RELEASE["seal_funded_approval"](self.args)
        self.args.approval_sha256 = json.loads(output.getvalue())["approval_sha256"]

    def test_reserve_validates_exact_release_before_touching_the_aggregate(self):
        self.prepare()
        with redirect_stdout(io.StringIO()) as output:
            RELEASE["reserve_funded_task"](self.args)
        self.assertEqual(json.loads(output.getvalue()), self.funding)
        self.assertFalse((self.release / "upstream.token").exists())
        self.credential.assert_not_called()
        self.owner.reset_mock()
        self.args.release_sha256 = "0" * 64
        with self.assertRaisesRegex(ValueError, "release approval digest mismatch"):
            RELEASE["reserve_funded_task"](self.args)
        self.owner.assert_not_called()

    def test_draft_and_approval_are_keyless_and_legacy_cannot_open_funded(self):
        self.prepare()
        self.approve()
        self.assertFalse((self.release / "upstream.token").exists())
        self.assertFalse(list(self.parent.glob("funded-task-activation-*")))
        self.credential.assert_not_called()
        self.assertIn(b'$record'.replace(b"$", rb"\u0024"), (self.release / "route.yaml").read_bytes())
        self.assertIn(b"and bindAddress: 127.0.0.1.", (self.release / "route.yaml").read_bytes())
        self.assertIn(b"bindAddress: 198.18.101.2\n", (self.release / "route.yaml").read_bytes())
        self.assertNotIn(self.token, (self.release / "release.json").read_bytes())
        self.assertNotIn(self.evidence["prompt"].encode(), (self.release / "release.json").read_bytes())
        with self.assertRaisesRegex(ValueError, "same explicit funding mode"):
            RELEASE["verified_release"](self.release, self.args.release_sha256, self.args.enrollment, self.args.enrollment_sha256)

    def test_unverified_swapped_and_cross_scope_funding_fail_closed(self):
        enrollment = self.prepare()
        wrong = self.seal(self.parent / "swapped.json", RELEASE["canonical"]({**self.funding, "allocation_sha256": "0" * 64}))
        original, original_sha = self.args.parent_receipt, self.args.parent_receipt_sha256
        self.args.parent_receipt, self.args.parent_receipt_sha256 = wrong, RELEASE["digest"](wrong.read_bytes())
        with self.assertRaisesRegex(ValueError, "parent debit differs"):
            RELEASE["seal_funded_approval"](self.args)
        self.args.parent_receipt, self.args.parent_receipt_sha256 = original, original_sha
        self.args.parent_state = self.child
        with self.assertRaisesRegex(ValueError, "must be separate"):
            RELEASE["parent_funding"](self.release, self.args, {"authorizer": "/fixture"}, enrollment, self.child)
        self.assertFalse((self.release / "funded-task-approval.json").exists())

    def test_changed_or_expired_release_is_rejected_before_approval(self):
        self.prepare()
        self.price_path.unlink()
        self.seal(self.price_path, b"{}")
        with self.assertRaisesRegex(ValueError, "price basis differs"):
            self.approve()
        self.price_path.unlink()
        self.seal(self.price_path, RELEASE["canonical"](self.price))
        future = datetime.fromisoformat(self.expiry) + timedelta(seconds=1)
        with patch.dict(GLOBALS, {"datetime": SimpleNamespace(fromisoformat=datetime.fromisoformat, now=lambda _: future)}):
            with self.assertRaisesRegex(ValueError, "ten minutes"):
                self.approve()
        self.assertFalse((self.release / "funded-task-approval.json").exists())

    def test_activation_reads_credential_only_after_child_validation_readiness_and_claim(self):
        self.prepare()
        self.approve()
        marker = self.parent / ("funded-task-activation-" + self.funding["allocation_sha256"] + ".json")
        seen = []

        def read():
            self.assertTrue(marker.exists())
            seen.append("credential")
            return self.token

        self.credential.side_effect = read

        @contextmanager
        def authorizer(command, _directory, _stdout, _stderr):
            self.assertIn("--funded-public-task-gateway", command)
            flags = dict(zip(command[3::2], command[4::2], strict=True))
            for key, value in (("parent-state", self.parent), ("parent-pool", self.args.parent_pool),
                               ("parent-pool-sha256", self.args.parent_pool_sha256),
                               ("release-sha256", self.args.release_sha256),
                               ("enrollment-sha256", self.args.enrollment_sha256),
                               ("parent-receipt", self.args.parent_receipt),
                               ("parent-receipt-sha256", self.args.parent_receipt_sha256)):
                self.assertEqual(flags["--" + key], str(value))
            self.assertEqual(self.owner.call_args_list[-1][0][0][1], "validate-funded-enrollment")
            self.assertFalse(marker.exists())
            seen.append("ready")
            yield SimpleNamespace(stdout=io.BytesIO(json.dumps({
                "address": "127.0.0.1:18192", "review_socket": str(self.review / "review.sock"),
            }).encode()))

        class StagingReached(Exception):
            pass

        def stage(*args, approved_assets, **kwargs):
            self.assertEqual(approved_assets["upstream.token"], self.token)
            raise StagingReached()

        linux = {"verify_builder_runtime": lambda _guest: seen.append("builder checked"),
                 "relay_uid": Mock(return_value="501"), "supervised_linux": stage}
        with patch.dict(RELEASE["GATEWAY"], {"local_process": authorizer}), patch.dict(RELEASE["LINUX"], linux), \
                patch("subprocess.check_output", return_value=b"limactl version 2.2.1\n"), \
                patch("subprocess.run"), \
                patch("select.select", return_value=([True], [], [])):
            with self.assertRaises(StagingReached):
                RELEASE["activate"](self.args)
            self.assertEqual(seen, ["builder checked", "ready", "credential"])
            self.credential.assert_called_once_with()
            self.assertFalse((self.release / "upstream.token").exists())
            self.assertNotIn(self.token, marker.read_bytes())
            self.assertEqual(marker.stat().st_mode & 0o777, 0o400)
            parent = json.loads((self.release / "funded-task-approval.json").read_bytes())["funding"]
            with self.assertRaisesRegex(ValueError, "already attempted"):
                RELEASE["claim_funded_activation"](parent, self.args.approval_sha256)

    def test_rejected_child_validation_does_not_open_credential_or_claim(self):
        self.prepare()
        self.approve()
        delegate = self.owner.side_effect
        def refuse(command, error):
            if command[1] == "validate-funded-enrollment":
                raise ValueError(error)
            return delegate(command, error)
        self.owner.side_effect = refuse
        with self.assertRaisesRegex(ValueError, "child pool or worker enrollment"):
            RELEASE["activate"](self.args)
        self.assertFalse(list(self.parent.glob("funded-task-activation-*")))
        self.assertFalse((self.release / "authorizer.log").exists())
        self.credential.assert_not_called()

    def test_parent_recheck_refuses_changed_authority_before_credential(self):
        self.prepare()
        self.approve()
        original = self.parent.rename(self.root / "previous-ledger")
        replacement = self.directory("owner-ledger")
        self.seal(replacement / self.args.parent_pool.name, (original / self.args.parent_pool.name).read_bytes())
        self.seal(replacement / self.args.parent_receipt.name, (original / self.args.parent_receipt.name).read_bytes())
        # Even if the child observes byte-identical files, the separately
        # measured owner approval still binds the original ledger directory.
        with self.assertRaisesRegex(ValueError, "owner approval differs"):
            RELEASE["activate"](self.args)
        self.assertFalse(list(replacement.glob("funded-task-activation-*")))
        self.assertFalse((self.release / "authorizer.log").exists())
        self.credential.assert_not_called()

    def test_authorizer_error_is_redacted(self):
        with patch("subprocess.run", side_effect=subprocess.CalledProcessError(1, ["fixture"],
                   output=self.token, stderr=self.token)):
            with self.assertRaisesRegex(ValueError, "^redacted rejection$") as error:
                RELEASE["owner_check"](["fixture"], "redacted rejection")
        self.assertTrue(error.exception.__suppress_context__)


if __name__ == "__main__":
    unittest.main()
