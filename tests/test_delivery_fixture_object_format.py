"""Verify the installed fixture restores bundles in the enrolled Git format."""

from contextlib import redirect_stderr
import hashlib
from io import StringIO
from pathlib import Path
import runpy
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest


ROOT = Path(__file__).resolve().parents[1]
DELIVERY = runpy.run_path(str(ROOT / "scripts/check-delivery-fixture.py"))["DeliveryFixture"]
GATEWAY = runpy.run_path(str(ROOT / "scripts/check-supervised-gateway.py"))
PARSE = GATEWAY["parse_public_delivery_options"]


class DeliveryFixtureObjectFormatTest(unittest.TestCase):
    def test_format_option_preserves_default_and_verified_distribution(self):
        self.assertEqual(PARSE([]).object_format, "sha1")
        distribution = ["/tmp/distribution.tar.gz", "a" * 64]
        options = PARSE(["--verified-distribution", *distribution, "--object-format", "sha256"])
        self.assertEqual(options.object_format, "sha256")
        self.assertEqual(options.verified_distribution, distribution)
        with redirect_stderr(StringIO()), self.assertRaises(SystemExit):
            PARSE(["--object-format", "sha512"])

    def test_optimized_python_still_verifies_object_format(self):
        run_restore_test = """
import runpy
import sys
import unittest

case = runpy.run_path(sys.argv[1])["DeliveryFixtureObjectFormatTest"]
result = unittest.TextTestRunner().run(case("test_restore_both_formats_and_refuse_mismatched_enrollment"))
raise SystemExit(not result.wasSuccessful())
"""
        result = subprocess.run(
            [sys.executable, "-I", "-O", "-c", run_restore_test, str(Path(__file__).resolve())],
            capture_output=True, text=True, timeout=10,
        )
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_restore_both_formats_and_refuse_mismatched_enrollment(self):
        for object_format in ("sha1", "sha256"):
            with self.subTest(object_format=object_format), TemporaryDirectory() as temp:
                self.exercise_restore(Path(temp), object_format)

    def exercise_restore(self, work, object_format):
        fixture = DELIVERY(ROOT, work, {}, 0, None, GATEWAY["run"], object_format=object_format)
        fixture.target = work / "source"
        fixture.peer = fixture.target
        git = fixture.git
        git("init", "--quiet", "--template=", f"--object-format={object_format}", fixture.target)
        filename = fixture.target / fixture.file

        def commit(content):
            filename.write_bytes(content)
            git("-C", fixture.target, "add", fixture.file)
            git("-C", fixture.target, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                "commit", "--quiet", "-m", "Synthetic bundle fixture")
            return git("-C", fixture.target, "rev-parse", "HEAD").decode().strip()

        fixture.base = fixture.peer_base = commit(b"pass\n")
        content = b"print(1)\n"
        candidate = commit(content)
        tree = git("-C", fixture.target, "rev-parse", "HEAD^{tree}").decode().strip()
        bundle = work / "candidates" / "candidate.bundle"
        bundle.parent.mkdir()
        git("-C", fixture.target, "bundle", "create", "--version=3", bundle, "HEAD")
        self.assertTrue(bundle.read_bytes().startswith(b"# v3 git bundle\n"))
        git("-C", fixture.target, "checkout", "--quiet", "--detach", fixture.base)
        review = {
            "file": fixture.file, "candidate_revision": candidate, "tree_object_id": tree,
            "blob_sha256": hashlib.sha256(content).hexdigest(),
            "bundle": {"relative_path": bundle.name, "size": bundle.stat().st_size,
                       "sha256": hashlib.sha256(bundle.read_bytes()).hexdigest()},
        }
        restored = fixture.inspect_bundle(review)
        self.assertEqual(git("-C", restored, "rev-parse", "--show-object-format").decode().strip(), object_format)

        opposite_format = "sha256" if object_format == "sha1" else "sha1"
        fixture.object_format = opposite_format
        with self.assertRaisesRegex(AssertionError, "enrolled repository object format"):
            fixture.inspect_bundle(review, directory="mismatched")
        self.assertFalse((work / "mismatched").exists())
        fixture.object_format = object_format

        def git_with_wrong_restore_format(*argv):
            if argv == ("-C", work / "wrong-restore", "rev-parse", "--show-object-format"):
                return opposite_format.encode()
            return git(*argv)

        fixture.git = git_with_wrong_restore_format
        with self.assertRaisesRegex(AssertionError, "independent restore object format"):
            fixture.inspect_bundle(review, directory="wrong-restore")
