"""Simulated recorder commands exercise transitions and on-disk safety."""

from datetime import datetime, timezone
import hashlib
import io
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
with patch.object(sys, "path", [str(SCRIPTS), *sys.path]):
    import comparison_clock as clock


TASK = {"id": "sample", "base_revision": "b" * 40, "manifest_sha256": "c" * 64, "first_arm": "factory"}


class ComparisonClockTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.study_dir = Path(temporary.name)
        self.path = self.study_dir / "sample.factory.jsonl"
        self.feedback = io.StringIO()
        study_bytes = (json.dumps({"version": 1, "tasks": [TASK]}) + "\n").encode()
        (self.study_dir / "study.json").write_bytes(study_bytes)
        self.study_sha = hashlib.sha256(study_bytes).hexdigest()
        self.checkout = self.study_dir / "checkout"
        self.checkout.mkdir()
        template = self.study_dir / "empty-git-template"
        template.mkdir()
        self.git_env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
        self.git_env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
                            GIT_TEMPLATE_DIR=str(template))
        subprocess.run(["git", "-C", str(self.checkout), "init", "-q"], check=True, env=self.git_env)
        (self.checkout / "sample.py").write_text("value = 1\n")
        subprocess.run(["git", "-C", str(self.checkout), "add", "sample.py"], check=True,
                       env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "-c", "user.name=Fixture",
                        "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                        "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "initial"],
                       check=True, env=self.git_env)
        self.base = subprocess.check_output(
            ["git", "-C", str(self.checkout), "rev-parse", "--verify", "HEAD^{commit}"],
            text=True, env=self.git_env).strip()

    def assignment(self, manifest, first_arm="manual", base=None, reviewed_sha256=None):
        reviewed_sha256 = reviewed_sha256 or hashlib.sha256(manifest.read_bytes()).hexdigest()
        return ("sample", self.base if base is None else base, str(manifest), reviewed_sha256, first_arm,
                str(self.checkout))

    def replay(self, commands, task="sample", arm="factory"):
        return clock.record(self.study_dir, task, arm, io.BytesIO(commands), self.feedback,
                            allow_unpinned_legacy=True)

    def events(self):
        return [json.loads(line) for line in self.path.read_bytes().splitlines()]

    def test_bounds_transitions_and_allows_different_overlapping_intervals(self):
        commands = (
            b"begin researcher review\n"
            b"start\n"
            b"start\n"
            b"blocked\n"
            b"begin researcher approve\n"
            b"begin researcher approve\n"
            b"begin researcher notes\n"
            b"begin second approve\n"
            b"end unknown approve\n"
            b"finish accepted complete\n"
            b"end researcher approve\n"
            b"end second approve\n"
            b"end researcher notes\n"
            b"finish accepted complete\n"
        )
        self.assertEqual(self.replay(commands), 0)
        header, *events = self.events()
        self.assertEqual({k: v for k, v in header.items() if k != "utc"}, {
            "event": "session", "version": 1, "study_sha256": self.study_sha, "task": "sample", "arm": "factory",
        })
        self.assertEqual([event["event"] for event in events],
                         ["start", "begin", "begin", "begin", "end", "end", "end", "finish"])
        self.assertEqual(events[-1]["outcome"], "accepted")
        self.assertEqual(events[-1]["effort"], "complete")
        times = [event["ns"] for event in events]
        self.assertEqual(times, sorted(times))
        self.assertGreaterEqual(times[0], 0)
        for event in (header, *events):
            self.assertTrue(event["utc"].endswith("Z"))
            timestamp = datetime.fromisoformat(event["utc"].replace("Z", "+00:00"))
            self.assertEqual(timestamp.tzinfo, timezone.utc)
        self.assertEqual(stat.S_IMODE(self.path.stat().st_mode), 0o600)

    def test_blocked_is_terminal_and_has_no_start(self):
        self.assertEqual(self.replay(b"blocked\nstart\n"), 0)
        header, final = self.events()
        self.assertEqual(header["event"], "session")
        self.assertEqual(final["event"], "blocked")
        self.assertEqual(set(final), {"event", "ns", "utc"})

    def test_isolated_cli_piped_rehearsal_reports_no_measured_human_effort(self):
        recording = subprocess.run(
            [sys.executable, "-I", SCRIPTS / "comparison_clock.py", "record", self.study_dir,
             "sample", "factory", "--allow-unpinned-legacy"],
            input=b"start\nfinish failed unknown\n", capture_output=True, check=True, timeout=5,
        )
        self.assertEqual(recording.stdout, b"")
        self.assertIn(b"Recorded start.", recording.stderr)
        self.assertIn(b"Recorded finish.", recording.stderr)
        result = subprocess.check_output(
            [sys.executable, "-I", SCRIPTS / "comparison_report.py", self.study_dir,
             "--allow-unpinned-legacy"], timeout=5,
        )
        task, = json.loads(result)["tasks"]
        factory = task["arms"]["factory"]
        self.assertEqual(factory["state"], "finished")
        self.assertEqual(factory["outcome"], "failed")
        self.assertGreaterEqual(factory["elapsed_ns"], 0)
        self.assertIsNone(factory["person_ns"])
        self.assertEqual(task["arms"]["manual"]["state"], "unstarted")

    def test_legacy_study_needs_a_pin_or_explicit_opt_in_before_recording(self):
        with self.assertRaisesRegex(ValueError, "independently retained"):
            clock.record(self.study_dir, "sample", "factory", io.BytesIO(b"blocked\n"), self.feedback)
        self.assertFalse(self.path.exists())
        self.assertEqual(clock.record(self.study_dir, "sample", "factory", io.BytesIO(b"blocked\n"),
                                      self.feedback, self.study_sha), 0)

    def test_freeze_binds_both_arms_to_the_retained_manifest_bytes(self):
        manifest = self.study_dir / "inputs.json"
        raw = json.dumps({"base_revision": self.base, "task": "synthetic"}).encode()
        manifest.write_bytes(raw)
        trial = self.study_dir / "fresh"
        assignment = [self.assignment(manifest)]
        digest = clock.freeze(trial, assignment)
        frozen = trial / "sample.manifest.json"
        self.assertEqual(frozen.read_bytes(), raw)
        self.assertEqual(stat.S_IMODE(frozen.stat().st_mode), 0o600)
        self.assertEqual(clock.load_study(trial, digest)[0], digest)
        report = clock.REPORT["build_report"](trial, digest)
        self.assertEqual(report["tasks"][0]["frozen_manifest"], "verified")
        self.assertEqual(report["study_pin"], "verified")
        self.assertEqual(clock.verified_manifest(trial, "sample", digest), raw)
        export = subprocess.run([sys.executable, "-I", SCRIPTS / "comparison_clock.py",
                                 "manifest", trial, "sample", "--study-sha256", digest],
                                capture_output=True, check=True, timeout=5)
        self.assertEqual(export.stdout, raw)
        cli_trial = self.study_dir / "cli-fresh"
        cli_freeze = subprocess.run(
            [sys.executable, "-I", SCRIPTS / "comparison_clock.py", "freeze", cli_trial,
             "--task", "sample", self.base, manifest, hashlib.sha256(raw).hexdigest(),
             "manual", self.checkout], capture_output=True, check=True, timeout=5)
        self.assertEqual(clock.load_study(cli_trial, cli_freeze.stdout.decode().strip())[0],
                         cli_freeze.stdout.decode().strip())
        with self.assertRaises(FileExistsError):
            clock.freeze(trial, assignment)
        self.assertEqual(clock.record(trial, "sample", "manual", io.BytesIO(b"blocked\n"), self.feedback, digest), 0)
        manifest.write_bytes(b"edited source no longer used")
        self.assertEqual(clock.load_study(trial, digest)[0], digest)
        frozen.write_bytes(raw + b"\n")
        with self.assertRaisesRegex(ValueError, "frozen task manifest differs"):
            clock.record(trial, "sample", "factory", io.BytesIO(b"start\n"), self.feedback, digest)
        with self.assertRaisesRegex(ValueError, "frozen task manifest differs"):
            clock.verified_manifest(trial, "sample", digest)
        self.assertFalse((trial / "sample.factory.jsonl").exists())

    def test_freeze_rejects_moving_or_short_base_before_writing(self):
        manifest = self.study_dir / "moving.json"
        trial = self.study_dir / "fresh"
        for base in ("main", self.base[:12]):
            manifest.write_text(json.dumps({"base_revision": base}))
            with self.assertRaisesRegex(ValueError, "full HEAD commit ID"):
                clock.freeze(trial, [self.assignment(manifest, base=base)])
            self.assertFalse(trial.exists())

    def test_freeze_requires_the_supplied_worktree_root(self):
        manifest = self.study_dir / "input.json"
        manifest.write_text(json.dumps({"base_revision": self.base}))
        nested = self.checkout / "uninitialized-child"
        nested.mkdir()
        trial = self.study_dir / "fresh"
        with self.assertRaisesRegex(ValueError, "not a Git worktree root"):
            clock.freeze(trial, [("sample", self.base, str(manifest), hashlib.sha256(manifest.read_bytes()).hexdigest(),
                                  "manual", str(nested))])
        self.assertFalse(trial.exists())

        outside = self.study_dir / "outside"
        outside.mkdir()
        with patch.dict(os.environ, {"GIT_DIR": str(self.checkout / ".git"),
                                     "GIT_WORK_TREE": str(self.checkout)}):
            with self.assertRaisesRegex(ValueError, "Cannot verify the pinned checkout"):
                clock.freeze(trial, [("sample", self.base, str(manifest), hashlib.sha256(manifest.read_bytes()).hexdigest(),
                                      "manual", str(outside))])
        self.assertFalse(trial.exists())

    def test_freeze_rejects_changes_since_manifest_review(self):
        manifest = self.study_dir / "reviewed.json"
        manifest.write_text(json.dumps({"base_revision": self.base, "checks": ["original"]}))
        reviewed_sha256 = hashlib.sha256(manifest.read_bytes()).hexdigest()
        manifest.write_text(json.dumps({"base_revision": self.base, "checks": ["changed"]}))
        trial = self.study_dir / "fresh"
        with self.assertRaisesRegex(ValueError, "frozen task manifest differs"):
            clock.freeze(trial, [self.assignment(manifest, reviewed_sha256=reviewed_sha256)])
        self.assertFalse(trial.exists())

    def test_checkout_rejects_replacement_refs_and_changed_tree(self):
        self.assertEqual(clock.verify_checkout(self.checkout, self.base), self.base)
        observed = subprocess.run([sys.executable, "-I", SCRIPTS / "comparison_clock.py",
                                   "verify-checkout", self.checkout, self.base],
                                  capture_output=True, check=True, timeout=5)
        self.assertEqual(observed.stdout.decode().strip(), self.base)

        subprocess.run(["git", "-C", str(self.checkout), "update-ref",
                        "refs/replace/" + self.base, self.base], check=True, env=self.git_env)
        with self.assertRaisesRegex(ValueError, "replacement refs"):
            clock.verify_checkout(self.checkout, self.base)
        subprocess.run(["git", "-C", str(self.checkout), "update-ref", "-d",
                        "refs/replace/" + self.base], check=True, env=self.git_env)

        (self.checkout / "sample.py").write_text("value = 2\n")
        with self.assertRaisesRegex(ValueError, "Checkout has changes"):
            clock.verify_checkout(self.checkout, self.base)

    def test_checkout_rejects_ignored_files_and_hidden_index_entries(self):
        (self.checkout / ".git" / "info").mkdir(exist_ok=True)
        (self.checkout / ".git" / "info" / "exclude").write_text("*.tmp\n")
        ignored = self.checkout / "leftover.tmp"
        ignored.write_text("stale\n")
        with self.assertRaisesRegex(ValueError, "Checkout has changes"):
            clock.verify_checkout(self.checkout, self.base)
        ignored.unlink()

        subprocess.run(["git", "-C", str(self.checkout), "update-index", "--assume-unchanged",
                        "sample.py"], check=True, env=self.git_env)
        with self.assertRaisesRegex(ValueError, "hidden or unmerged index"):
            clock.verify_checkout(self.checkout, self.base)
        subprocess.run(["git", "-C", str(self.checkout), "update-index", "--no-assume-unchanged",
                        "sample.py"], check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "update-index", "--skip-worktree",
                        "sample.py"], check=True, env=self.git_env)
        with self.assertRaisesRegex(ValueError, "hidden or unmerged index"):
            clock.verify_checkout(self.checkout, self.base)

    def test_checkout_checks_file_mode_even_when_local_config_disables_it(self):
        script = self.checkout / "sample.py"
        script.chmod(script.stat().st_mode | stat.S_IXUSR)
        subprocess.run(["git", "-C", str(self.checkout), "add", "sample.py"],
                       check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "-c", "user.name=Fixture",
                        "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                        "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "make executable"],
                       check=True, env=self.git_env)
        base = subprocess.check_output(["git", "-C", str(self.checkout), "rev-parse", "HEAD"],
                                       text=True, env=self.git_env).strip()
        subprocess.run(["git", "-C", str(self.checkout), "config", "core.fileMode", "false"],
                       check=True, env=self.git_env)
        script.chmod(script.stat().st_mode & ~stat.S_IXUSR)
        with self.assertRaisesRegex(ValueError, "Checkout has changes"):
            clock.verify_checkout(self.checkout, base)
        script.chmod((script.stat().st_mode & ~0o111) | stat.S_IXGRP | stat.S_IXOTH)
        with self.assertRaisesRegex(ValueError, "Checkout has changes"):
            clock.verify_checkout(self.checkout, base)

    def test_checkout_rejects_submodules(self):
        subprocess.run(["git", "-C", str(self.checkout), "update-index", "--add", "--cacheinfo",
                        "160000," + self.base + ",dependency"], check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "-c", "user.name=Fixture",
                        "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                        "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "add gitlink"],
                       check=True, env=self.git_env)
        base = subprocess.check_output(["git", "-C", str(self.checkout), "rev-parse", "HEAD"],
                                       text=True, env=self.git_env).strip()
        with self.assertRaisesRegex(ValueError, "Checkout has submodules"):
            clock.verify_checkout(self.checkout, base)
        subprocess.run(["git", "-C", str(self.checkout), "config", "diff.ignoreSubmodules", "all"],
                       check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "update-index", "--force-remove",
                        "dependency"], check=True, env=self.git_env)
        with self.assertRaisesRegex(ValueError, "Checkout has changes"):
            clock.verify_checkout(self.checkout, base)

    def test_checkout_rejects_fifo_without_blocking(self):
        if not hasattr(os, "mkfifo"):
            self.skipTest("FIFO unavailable")
        tracked = self.checkout / "sample.py"
        tracked.unlink()
        os.mkfifo(tracked)
        with self.assertRaisesRegex(ValueError, "tracked file type"):
            clock.verify_checkout(self.checkout, self.base)

    def test_checkout_rejects_symlink_placeholder(self):
        link = self.checkout / "reference"
        link.symlink_to("sample.py")
        subprocess.run(["git", "-C", str(self.checkout), "add", "reference"],
                       check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "-c", "user.name=Fixture",
                        "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                        "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "add symlink"],
                       check=True, env=self.git_env)
        base = subprocess.check_output(["git", "-C", str(self.checkout), "rev-parse", "HEAD"],
                                       text=True, env=self.git_env).strip()
        subprocess.run(["git", "-C", str(self.checkout), "config", "core.symlinks", "false"],
                       check=True, env=self.git_env)
        link.unlink()
        link.write_text("sample.py")
        with self.assertRaisesRegex(ValueError, "Checkout has changes"):
            clock.verify_checkout(self.checkout, base)

    def test_checkout_rejects_tracked_symlink_outside_tree(self):
        outside = self.study_dir / "shared.py"
        outside.write_text("value = 1\n")
        link = self.checkout / "shared.py"
        link.symlink_to("../shared.py")
        subprocess.run(["git", "-C", str(self.checkout), "add", "shared.py"],
                       check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "-c", "user.name=Fixture",
                        "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                        "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "add external link"],
                       check=True, env=self.git_env)
        base = subprocess.check_output(["git", "-C", str(self.checkout), "rev-parse", "HEAD"],
                                       text=True, env=self.git_env).strip()
        with self.assertRaisesRegex(ValueError, "symlink outside"):
            clock.verify_checkout(self.checkout, base)

    def test_checkout_rejects_nested_git_metadata(self):
        package = self.checkout / "package"
        package.mkdir()
        (package / "module.py").write_text("value = 1\n")
        subprocess.run(["git", "-C", str(self.checkout), "add", "package/module.py"],
                       check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "-c", "user.name=Fixture",
                        "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                        "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "add package"],
                       check=True, env=self.git_env)
        base = subprocess.check_output(["git", "-C", str(self.checkout), "rev-parse", "HEAD"],
                                       text=True, env=self.git_env).strip()
        (package / ".git").write_text("gitdir: ../elsewhere\n")
        with self.assertRaisesRegex(ValueError, "nested Git metadata"):
            clock.verify_checkout(self.checkout, base)

    def test_checkout_rejects_empty_directory(self):
        (self.checkout / "extra").mkdir()
        with self.assertRaisesRegex(ValueError, "unexpected directories"):
            clock.verify_checkout(self.checkout, self.base)

    def test_checkout_rejects_symlink_to_git_metadata(self):
        link = self.checkout / "metadata"
        link.symlink_to(".git/config")
        subprocess.run(["git", "-C", str(self.checkout), "add", "metadata"],
                       check=True, env=self.git_env)
        subprocess.run(["git", "-C", str(self.checkout), "-c", "user.name=Fixture",
                        "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
                        "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "add metadata link"],
                       check=True, env=self.git_env)
        base = subprocess.check_output(["git", "-C", str(self.checkout), "rev-parse", "HEAD"],
                                       text=True, env=self.git_env).strip()
        with self.assertRaisesRegex(ValueError, "outside the pinned tree"):
            clock.verify_checkout(self.checkout, base)

    def test_checkout_rejects_shared_hard_link(self):
        outside = self.study_dir / "shared.py"
        outside.write_bytes((self.checkout / "sample.py").read_bytes())
        (self.checkout / "sample.py").unlink()
        os.link(outside, self.checkout / "sample.py")
        with self.assertRaisesRegex(ValueError, "shared hard links"):
            clock.verify_checkout(self.checkout, self.base)

    def test_git_scan_output_limit(self):
        command = [sys.executable, "-c", "import sys; sys.stdout.write('x' * 4096)"]
        with patch.object(clock, "MAX_GIT_OUTPUT_BYTES", 1024):
            with self.assertRaisesRegex(ValueError, "size limit"):
                clock.run_git_bounded(command, os.environ.copy())

    def test_checkout_rejects_git_scan_warning(self):
        original = clock.run_git_bounded

        def warn_on_untracked_scan(command, env):
            if "--others" in command:
                return b"", b"warning: unable to access path"
            return original(command, env)

        with patch.object(clock, "run_git_bounded", side_effect=warn_on_untracked_scan):
            with self.assertRaisesRegex(ValueError, "could not fully scan"):
                clock.verify_checkout(self.checkout, self.base)

    def test_checkout_rejects_checkout_conversion_bytes(self):
        subprocess.run(["git", "-C", str(self.checkout), "config", "core.autocrlf", "true"],
                       check=True, env=self.git_env)
        (self.checkout / "sample.py").write_bytes(b"value = 1\r\n")
        with self.assertRaisesRegex(ValueError, "tracked bytes differ"):
            clock.verify_checkout(self.checkout, self.base)

    def test_checkout_rechecks_head_after_file_scan(self):
        original = clock.run_git_bounded
        head_reads = 0

        def move_head_on_second_read(command, env):
            nonlocal head_reads
            if "HEAD^{commit}" in command:
                head_reads += 1
                if head_reads == 2:
                    return b"f" * len(self.base) + b"\n", b""
            return original(command, env)

        with patch.object(clock, "run_git_bounded", side_effect=move_head_on_second_read):
            with self.assertRaisesRegex(ValueError, "HEAD changed"):
                clock.verify_checkout(self.checkout, self.base)

    def test_checkout_rejects_case_only_path_change(self):
        (self.checkout / "sample.py").rename(self.checkout / "SAMPLE.py")
        with self.assertRaisesRegex(ValueError, "path spelling"):
            clock.verify_checkout(self.checkout, self.base)

    def test_checkout_rejects_index_change_after_initial_diff(self):
        original = clock.run_git_bounded
        staged = False

        def stage_before_index_read(command, env):
            nonlocal staged
            if "--stage" in command and not staged:
                staged = True
                (self.checkout / "sample.py").write_text("value = 2\n")
                subprocess.run(["git", "-C", str(self.checkout), "add", "sample.py"],
                               check=True, env=self.git_env)
            return original(command, env)

        with patch.object(clock, "run_git_bounded", side_effect=stage_before_index_read):
            with self.assertRaisesRegex(ValueError, "index differs"):
                clock.verify_checkout(self.checkout, self.base)

    def test_freeze_accepts_alternate_case_checkout_on_case_insensitive_volume(self):
        alias = self.checkout.with_name(self.checkout.name.upper())
        if not alias.exists() or not os.path.samefile(alias, self.checkout):
            self.skipTest("checkout volume is case-sensitive")
        manifest = self.study_dir / "reviewed.json"
        manifest.write_text(json.dumps({"base_revision": self.base}))
        task, base, source, digest, arm, _ = self.assignment(manifest)
        trial = self.study_dir / "fresh"
        clock.freeze(trial, [(task, base, source, digest, arm, str(alias))])
        self.assertTrue(trial.exists())

    def test_frozen_study_requires_original_pin_at_record_and_report(self):
        manifest = self.study_dir / "inputs.json"
        manifest.write_text(json.dumps({"base_revision": self.base, "task": "synthetic"}))
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])

        with self.assertRaisesRegex(ValueError, "independently retained"):
            clock.record(trial, "sample", "manual", io.BytesIO(b"blocked\n"), self.feedback)
        with self.assertRaisesRegex(ValueError, "independently retained"):
            clock.record(trial, "sample", "manual", io.BytesIO(b"blocked\n"), self.feedback,
                         allow_unpinned_legacy=True)
        with self.assertRaisesRegex(ValueError, "independently retained"):
            clock.REPORT["build_report"](trial)

        plan_file = trial / "study.json"
        plan = json.loads(plan_file.read_bytes())
        plan["tasks"][0]["first_arm"] = "factory"
        plan_file.write_text(json.dumps(plan))
        with self.assertRaisesRegex(ValueError, "differs from the retained"):
            clock.record(trial, "sample", "manual", io.BytesIO(b"blocked\n"), self.feedback, digest)
        with self.assertRaisesRegex(ValueError, "differs from the retained"):
            clock.REPORT["build_report"](trial, digest)
        self.assertFalse((trial / "sample.manual.jsonl").exists())

    def test_freeze_rejects_a_manifest_from_another_base_before_writing(self):
        manifest = self.study_dir / "wrong-base.json"
        manifest.write_text(json.dumps({"base_revision": "different-base"}))
        trial = self.study_dir / "fresh"
        with self.assertRaisesRegex(ValueError, "assigned base revision"):
            clock.freeze(trial, [self.assignment(manifest)])
        self.assertFalse(trial.exists())

    def test_freeze_rejects_a_manifest_with_a_different_arm_order(self):
        manifest = self.study_dir / "wrong-order.json"
        manifest.write_text(json.dumps({"base_revision": self.base, "planned_first_arm": "factory"}))
        trial = self.study_dir / "fresh"
        with self.assertRaisesRegex(ValueError, "assigned first arm"):
            clock.freeze(trial, [self.assignment(manifest)])
        self.assertFalse(trial.exists())

    def test_load_rejects_a_frozen_manifest_with_conflicting_arm_order(self):
        manifest = self.study_dir / "planned.json"
        manifest.write_text(json.dumps({"base_revision": self.base, "planned_first_arm": "manual"}))
        trial = self.study_dir / "fresh"
        clock.freeze(trial, [self.assignment(manifest)])
        plan_file = trial / "study.json"
        plan = json.loads(plan_file.read_bytes())
        plan["tasks"][0]["first_arm"] = "factory"
        changed = json.dumps(plan).encode()
        plan_file.write_bytes(changed)
        with self.assertRaisesRegex(ValueError, "assigned first arm"):
            clock.load_study(trial, hashlib.sha256(changed).hexdigest())

    def test_freeze_syncs_parent_before_returning_digest(self):
        manifest = self.study_dir / "planned.json"
        manifest.write_text(json.dumps({"base_revision": self.base}))
        parent = self.study_dir.stat()
        observed_parent = []
        original_fsync = os.fsync

        def sync(fd):
            info = os.fstat(fd)
            if (info.st_dev, info.st_ino) == (parent.st_dev, parent.st_ino):
                observed_parent.append(True)
            return original_fsync(fd)

        with patch.object(clock.os, "fsync", side_effect=sync):
            clock.freeze(self.study_dir / "fresh", [self.assignment(manifest)])
        self.assertEqual(observed_parent, [True])

    def test_freeze_resolves_symlinked_parent_before_writing_study(self):
        manifest = self.study_dir / "planned.json"
        manifest.write_text(json.dumps({"base_revision": self.base}))
        alias = self.study_dir / "parent-alias"
        alias.symlink_to(self.study_dir, target_is_directory=True)
        trial = alias / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        self.assertEqual(clock.load_study(self.study_dir / "fresh", digest)[0], digest)
        self.assertEqual(clock.load_study(trial, digest)[0], digest)

    def test_oversized_study_is_rejected_before_reading_manifests(self):
        trial = self.study_dir / "too-large"
        reads = []

        def read(source, limit):
            reads.append((source, limit))
            return b'{"base_revision":"synthetic"}'

        assignments = ((f"task-{index}", self.base, "ignored.json", "0" * 64,
                        "manual", str(self.checkout))
                       for index in range(2000))
        with patch.dict(clock.REPORT, {"read_file": read}):
            with self.assertRaisesRegex(ValueError, "record limit"):
                clock.freeze(trial, assignments)
        self.assertEqual(reads, [])
        self.assertFalse(trial.exists())

    def test_unknown_effort_preserves_open_interval(self):
        self.assertEqual(self.replay(b"start\nbegin actor review\nfinish abandoned unknown\n"), 0)
        _, _, begin, finish = self.events()
        self.assertEqual((begin["actor"], begin["activity"]), ("actor", "review"))
        self.assertEqual((finish["outcome"], finish["effort"]), ("abandoned", "unknown"))

    def test_unterminated_commands_save_a_partial_session_without_synthetic_end(self):
        self.assertEqual(self.replay(b"start\nbegin actor review\nfinish accepted unknown"), 1)
        self.assertEqual([event["event"] for event in self.events()], ["session", "start", "begin"])
        self.assertIn("unfinished", self.feedback.getvalue())

    def test_invalid_monotonic_event_is_rejected_by_the_shared_session(self):
        with patch.object(clock.time, "monotonic_ns", side_effect=(100, 200, 199, 300)):
            self.assertEqual(self.replay(b"start\nbegin actor review\nfinish failed complete\n"), 0)
        _, start, finish = self.events()
        self.assertEqual((start["ns"], finish["ns"]), (100, 200))
        self.assertIn("invalid monotonic event time", self.feedback.getvalue())

    def test_rejects_oversized_and_invalid_commands_without_losing_the_next_line(self):
        large = b"start " + b"x" * (clock.MAX_COMMAND_BYTES * 2) + b"\n"
        controls = b"start\nbegin bad_actor review\nbegin actor \xff\nfinish failed unknown\n"
        self.assertEqual(self.replay(large + controls), 0)
        self.assertEqual([event["event"] for event in self.events()], ["session", "start", "finish"])

    def test_never_replaces_an_existing_empty_or_corrupt_session(self):
        for original in (b"", b"corrupt\n"):
            with self.subTest(original=original):
                self.path.write_bytes(original)
                with self.assertRaisesRegex(ValueError, "already exists"):
                    self.replay(b"blocked\n")
                self.assertEqual(self.path.read_bytes(), original)

    def test_rejects_unknown_task_and_session_symlink_without_writing(self):
        with self.assertRaisesRegex(ValueError, "registered task"):
            self.replay(b"blocked\n", task="../sample")
        self.assertFalse(self.path.exists())
        outside = self.study_dir / "unknown-target"
        self.path.symlink_to(outside)
        with self.assertRaisesRegex(ValueError, "already exists"):
            self.replay(b"blocked\n")
        self.assertTrue(self.path.is_symlink())
        self.assertFalse(outside.exists())

    def test_confirmations_follow_fsync_and_event_limit_preserves_terminal_slot(self):
        durable_lines = []
        original_fsync = os.fsync

        def sync(fd):
            original_fsync(fd)
            if stat.S_ISREG(os.fstat(fd).st_mode):
                durable_lines.append(self.events()[-1]["event"])

        class ObservingFeedback(io.StringIO):
            def write(output, value):
                if value.startswith("Recorded "):
                    self.assertEqual(value.removeprefix("Recorded ").rstrip("."), durable_lines[-1])
                return super().write(value)

        self.feedback = ObservingFeedback()
        with patch.object(clock, "MAX_EVENTS", 4), patch.object(clock.os, "fsync", side_effect=sync):
            commands = b"start\nbegin actor repair\nend actor repair\nfinish unresolved unknown\n"
            self.assertEqual(self.replay(commands), 0)
        self.assertEqual(durable_lines, ["session", "start", "begin", "finish"])
        self.assertIn("terminal event only", self.feedback.getvalue())
