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
    def test_temporal_pins_agree_across_ci_install_and_recovery(self):
        repo = BUILD["REPO"]
        pins = dict(line.split("=", 1) for line in (repo / "deploy/local/versions.env").read_text().splitlines()
                    if line.startswith("TEMPORAL_"))
        install = runpy.run_path(str(repo / "scripts/check-distribution-install.py"))
        restore = runpy.run_path(str(repo / "scripts/check-postgres-restore.py"))
        cli, server = pins["TEMPORAL_CLI_VERSION"], pins["TEMPORAL_SERVER_VERSION"]
        self.assertEqual(install["TEMPORAL_VERSION_PREFIX"], f"temporal version {cli} (Server {server},")
        self.assertEqual((restore["CLI"], restore["SERVER"]), (cli, server))
        self.assertEqual(restore["ASSETS"]["cli"][2], pins["TEMPORAL_CLI_DARWIN_ARM64_SHA256"])

    def test_doctor_must_match_the_requested_repository_and_installed_pair(self):
        validate = runpy.run_path(str(BUILD["REPO"] / "scripts/check-distribution-install.py"))["check_readiness"]
        enrollment = dict(scope={"repository_id": "alpha"}, base_revision="base", namespace="default")
        pair = dict(factory="cli", factoryd="daemon")
        ready = dict(installation_id="installed", factory_sha256="cli", factoryd_sha256="daemon",
                     registry_integrity="verified", ownership="unclaimed", scope=enrollment["scope"],
                     base_revision="base", temporal_namespace="default", namespace_id="ns", retention_seconds=259200)
        validate(ready, enrollment, "installed", pair, "unclaimed")
        for field in ready:
            with self.subTest(field=field), self.assertRaises(ValueError):
                validate({**ready, field: ""}, enrollment, "installed", pair, "unclaimed")
        with self.assertRaises(ValueError):
            validate(ready, enrollment, "installed", pair, "matching-claim")

    def test_review_archive_requires_both_original_project_exports(self):
        install = runpy.run_path(str(BUILD["REPO"] / "scripts/check-distribution-install.py"))
        verify = install["verify_review_archive"]
        save = install["save_review_archive"]
        exports = [b'{"run":{"run_id":"a"}}', b'{"run":{"run_id":"b"}}']
        with TemporaryDirectory() as temp:
            directory = Path(temp) / "reviews"
            with self.assertRaisesRegex(ValueError, "one review export"):
                save(directory, exports[:1])
            save(directory, exports)
            verify(directory, exports)
            self.assertEqual(directory.stat().st_mode & 0o777, 0o700)
            second = directory / "review-2.json"
            second.unlink()
            with self.assertRaises(FileNotFoundError):
                verify(directory, exports)
            for replacement in (exports[0], exports[1] + b" ", b"invalid"):
                second.write_bytes(replacement)
                with self.assertRaisesRegex(ValueError, "review export 2 changed"):
                    verify(directory, exports)
            second.write_bytes(exports[1])
            verify(directory, exports)

    def test_stage_verified_delivery_uses_exact_signed_source_and_programs(self):
        stage = runpy.run_path(str(BUILD["REPO"] / "scripts/check-supervised-gateway.py"))["stage_verified_distribution"]
        with TemporaryDirectory() as temp:
            root = Path(temp).resolve()
            source = root / "source"
            source.mkdir()
            git = Path("/usr/bin/git")
            env = {"PATH": "/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null"}
            BUILD["git"](git, source, env, "init", "-q")
            BUILD["git"](git, source, env, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                         "-c", "commit.gpgsign=false", "commit", "-qm", "Seed source", "--allow-empty")
            revision = BUILD["git"](git, source, env, "rev-parse", "HEAD").decode()
            revision_file = root / "REVISION"
            revision_file.write_text(revision)
            programs = {name: root / name for name in BUILD["PROGRAMS"]}
            for name, file in programs.items():
                file.write_text(f"synthetic bytes for {name}")
            payload = {"REVISION": revision_file, **{"bin/" + name: file for name, file in programs.items()}}
            archive = root / "candidate.tar.gz"
            BUILD["archive_payload"](archive, payload)
            expected = BUILD["digest"](archive)
            work = root / "work"
            work.mkdir()
            result = stage(work, archive, expected, source=source)
            self.assertEqual(result, {"source_revision": revision.strip(), "archive_sha256": expected,
                                      "program_sha256": {name: BUILD["digest"](file) for name, file in programs.items()}})
            for name, file in programs.items():
                self.assertEqual((work / name).read_bytes(), file.read_bytes())
                self.assertEqual((work / name).stat().st_mode & 0o777, 0o700)
            with self.assertRaisesRegex(AssertionError, "archive checksum differs"):
                stage(work, archive, "0" * 64, source=source)
            altered = root / "altered.tar.gz"
            with tarfile.open(archive, "r:gz") as original, tarfile.open(altered, "w:gz") as tampered:
                for member in original:
                    content = original.extractfile(member) if member.isfile() else None
                    if member.name == "bin/factory":
                        content = io.BytesIO(b"changed binary with a stale checksum")
                        member.size = len(content.getbuffer())
                    tampered.addfile(member, content)
            fresh = root / "fresh-work"
            fresh.mkdir()
            with self.assertRaisesRegex(AssertionError, "program checksum differs for factory"):
                stage(fresh, altered, BUILD["digest"](altered), source=source)
            revision_file.write_text("wrong source revision\n")
            foreign = root / "foreign.tar.gz"
            BUILD["archive_payload"](foreign, payload)
            with self.assertRaisesRegex(AssertionError, "revision differs"):
                stage(work, foreign, BUILD["digest"](foreign), source=source)
            (source / "untracked-helper.py").touch()
            with self.assertRaisesRegex(ValueError, "pristine checkout"):
                stage(work, archive, expected, source=source)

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
            git("tag", "v0.1.0-alpha.1")
            with TemporaryDirectory() as scratch:
                clean = Path(scratch).resolve() / "source"
                BUILD["checkout_revision"](git_tool, root, env, clean, revision)
                self.assertEqual(BUILD["git"](git_tool, clean, env, "tag"), b"")
                self.assertEqual(BUILD["git"](git_tool, clean, env, "remote"), b"")
                self.assertEqual((clean / "source.txt").read_text(), "tracked\n")
                self.assertEqual(git("tag"), b"v0.1.0-alpha.1\n")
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
