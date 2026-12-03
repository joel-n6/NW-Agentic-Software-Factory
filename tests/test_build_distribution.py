import gzip
import hashlib
import io
import os
from pathlib import Path
import runpy
import shutil
import tarfile
from tempfile import TemporaryDirectory
import unittest


BUILD = runpy.run_path(str(Path(__file__).resolve().parents[1] / "scripts/build-distribution.py"))


class DistributionTest(unittest.TestCase):
    def test_archive_uses_fixed_metadata_and_checksums(self):
        def pack(parent, stamp):
            binary, license_file = parent / "sample-build", parent / "sample-license"
            binary.write_bytes(b"fixture executable")
            license_file.write_bytes(b"fixture license")
            binary.chmod(0o700)
            os.utime(binary, (stamp, stamp))
            archive = parent / "release.tar.gz"
            BUILD["archive_payload"](archive, {"bin/factory": binary, "LICENSE": license_file})
            return archive

        with TemporaryDirectory() as first, TemporaryDirectory() as second:
            first, second = pack(Path(first), 1), pack(Path(second), 1740)
            packed = first.read_bytes()
            self.assertEqual(packed, second.read_bytes())
            expected_gzip = io.BytesIO()
            with gzip.GzipFile(filename="", mode="wb", fileobj=expected_gzip, mtime=0, compresslevel=6) as stream:
                stream.write(gzip.decompress(packed))
            self.assertEqual(packed, expected_gzip.getvalue())
            with tarfile.open(first, "r:gz") as archive:
                self.assertEqual(archive.getnames(), ["bin", "LICENSE", "SHA256SUMS", "bin/factory"])
                for item in archive.getmembers():
                    self.assertEqual((item.mtime, item.uid, item.gid, item.uname, item.gname), (0, 0, 0, "", ""))
                    self.assertEqual(item.mode, 0o755 if item.name in ("bin", "bin/factory") else 0o644)
                sums = archive.extractfile("SHA256SUMS").read().decode().splitlines()
                expected = [f"{hashlib.sha256(archive.extractfile(name).read()).hexdigest()}  {name}"
                            for name in ("LICENSE", "bin/factory")]
                self.assertEqual(sums, expected)

    def test_dirty_and_hidden_sources_refused(self):
        with TemporaryDirectory() as temp:
            root = Path(temp).resolve()
            git_tool = Path(shutil.which("git")).resolve()
            env = {"PATH": os.environ["PATH"], "HOME": str(root), "GIT_CONFIG_GLOBAL": "/dev/null",
                   "GIT_CONFIG_NOSYSTEM": "1", "GIT_OPTIONAL_LOCKS": "0"}

            def git(*args):
                return BUILD["git"](git_tool, root, env, *args)

            git("init", "-q")
            (root / ".gitignore").write_text("ignored-artifact\n")
            (root / "source.txt").write_text("tracked\n")
            git("add", ".")
            git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                "-c", "commit.gpgsign=false", "commit", "-qm", "Seed distribution fixture")
            revision = git("rev-parse", "HEAD").decode().strip()
            BUILD["check_source"](git_tool, root, env, revision)
            for name in ("untracked-artifact", "ignored-artifact"):
                file = root / name
                file.touch()
                with self.assertRaisesRegex(ValueError, "pristine checkout"):
                    BUILD["check_source"](git_tool, root, env, revision)
                file.unlink()
            git("update-index", "--assume-unchanged", "source.txt")
            with self.assertRaisesRegex(ValueError, "hidden"):
                BUILD["check_source"](git_tool, root, env, revision)


if __name__ == "__main__":
    unittest.main()
