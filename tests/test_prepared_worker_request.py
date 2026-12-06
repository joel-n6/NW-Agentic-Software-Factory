"""Make reviewed Sol requests carry the broker setting before signing."""
import json
import os
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import unittest


REPO = Path(__file__).resolve().parents[1]
PROFILE = runpy.run_path(str(REPO / "scripts/check-native-profile-fixture.py"))


class PreparedWorkerRequest(unittest.TestCase):
    def test_reviewed_sol_request_mirrors_broker_mode_from_doctor(self):
        self.addCleanup(os.umask, os.umask(0o077))
        with TemporaryDirectory() as folder:
            root = Path(folder)
            bundle = root / "bundle"
            bundle.mkdir()
            policy = "a" * 64
            (bundle / "manifest.json").write_text(json.dumps({
                "policy_sha256": policy, "launch": {"launch_id": "public-task"},
                "digest": "b" * 64, "subject_revision": "fixture",
                "inputs": [{"path": "config.toml", "sha256": "c" * 64}],
            }))
            doctor = root / "doctor.json"
            identity = {"reviewed_gateway": True, "runner_id": "fixture", "boot_id": "fixture",
                        "native_profile_sha256": "d" * 64}
            for mode in ("omitted", False, True):
                with self.subTest(mode=mode):
                    if mode != "omitted":
                        identity["credential_broker"] = mode
                    doctor.write_text(json.dumps({"identity": identity, "available_policy_sha256": policy}))
                    PROFILE["write_worker_request"](bundle, doctor, root / "out", 0)
                    request = json.loads((root / "out" / "launch.json").read_text())
                    self.assertEqual(request["kind"], "codex-reviewed-responses")
                    self.assertEqual(request["policy_sha256"], policy)
                    if mode is True:
                        self.assertIs(request["credential_broker"], True)
                    else:
                        self.assertNotIn("credential_broker", request)
