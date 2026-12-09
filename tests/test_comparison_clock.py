"""Simulated recorder commands exercise transitions and on-disk safety."""

from datetime import datetime, timezone
import errno
import hashlib
import io
import json
import os
import signal
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import Mock, patch


SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
with patch.object(sys, "path", [str(SCRIPTS), *sys.path]):
    import comparison_clock as clock
    from comparison_pack import MAX_OBJECT_BYTES, object_header


TASK = {"id": "sample", "base_revision": "b" * 40, "manifest_sha256": "c" * 64, "first_arm": "factory"}


class ComparisonClockTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.study_dir = Path(temporary.name)
        self.path = self.study_dir / "sample.factory.jsonl"
        self.feedback = io.StringIO()
        self.checkout = self.study_dir / "checkout"
        self.checkout.mkdir()
        template = self.study_dir / "empty-git-template"
        template.mkdir()
        self.git_env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
        self.git_env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
                            GIT_ATTR_NOSYSTEM="1", GIT_TEMPLATE_DIR=str(template))
        subprocess.run(["git", "-C", str(self.checkout), "init", "-q"], check=True, env=self.git_env)
        self.git("config", "--local", "core.attributesFile", os.devnull)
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
        manifest = self.reviewed_inputs(self.study_dir / "sample.manifest.json")
        assignment = dict(TASK, base_revision=self.base, manifest_sha256=hashlib.sha256(manifest).hexdigest())
        study_bytes = (json.dumps({"version": 2, "tasks": [assignment]}) + "\n").encode()
        (self.study_dir / "study.json").write_bytes(study_bytes)
        self.study_sha = hashlib.sha256(study_bytes).hexdigest()

    def make_bundle(self):
        self.bundle = self.study_dir / "base.bundle"
        self.git("bundle", "create", str(self.bundle), "HEAD")
        return hashlib.sha256(self.bundle.read_bytes()).hexdigest()

    def git(self, *args, input_bytes=None):
        return subprocess.check_output(["git", "-C", str(self.checkout), *args],
                                       env=self.git_env, input=input_bytes)

    def assignment(self, manifest, first_arm="manual", base=None, reviewed_sha256=None):
        reviewed_sha256 = reviewed_sha256 or hashlib.sha256(manifest.read_bytes()).hexdigest()
        return ("sample", self.base if base is None else base, str(manifest), reviewed_sha256, first_arm)

    def reviewed_inputs(self, manifest, **extra):
        manifest.write_text(json.dumps({"base_revision": self.base,
                                        "base_bundle_sha256": self.make_bundle(), **extra}))
        return manifest.read_bytes()

    def replay(self, commands, task="sample", arm="factory"):
        return clock.record(self.study_dir, task, arm, io.BytesIO(commands), self.feedback,
                            self.study_sha)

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
             "sample", "factory", "--study-sha256", self.study_sha],
            input=b"start\nfinish failed unknown\n", capture_output=True, check=True, timeout=5,
        )
        self.assertEqual(recording.stdout, b"")
        self.assertIn(b"Recorded start.", recording.stderr)
        self.assertIn(b"Recorded finish.", recording.stderr)
        result = subprocess.check_output(
            [sys.executable, "-I", SCRIPTS / "comparison_report.py", self.study_dir,
             "--study-sha256", self.study_sha], timeout=5,
        )
        task, = json.loads(result)["tasks"]
        factory = task["arms"]["factory"]
        self.assertEqual(factory["state"], "finished")
        self.assertEqual(factory["outcome"], "failed")
        self.assertGreaterEqual(factory["elapsed_ns"], 0)
        self.assertIsNone(factory["person_ns"])
        self.assertEqual(task["arms"]["manual"]["state"], "unstarted")

    def test_legacy_study_can_be_read_but_cannot_record_a_new_session(self):
        legacy = json.dumps({"version": 1, "tasks": [TASK]}).encode()
        (self.study_dir / "study.json").write_bytes(legacy)
        digest = hashlib.sha256(legacy).hexdigest()
        with self.assertRaisesRegex(ValueError, "independently retained"):
            clock.record(self.study_dir, "sample", "factory", io.BytesIO(b"blocked\n"), self.feedback)
        with self.assertRaisesRegex(ValueError, "pinned version 2 study"):
            clock.record(self.study_dir, "sample", "factory", io.BytesIO(b"blocked\n"), self.feedback, digest)
        self.assertFalse(self.path.exists())
        report = clock.REPORT["build_report"](self.study_dir, allow_unpinned_legacy=True)
        self.assertEqual(report["tasks"][0]["id"], "sample")

    def test_freeze_binds_both_arms_to_the_retained_manifest_bytes(self):
        manifest = self.study_dir / "inputs.json"
        raw = self.reviewed_inputs(manifest, task="synthetic")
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
        self.assertEqual(report["study_version"], 2)
        self.assertEqual(clock.verified_manifest(trial, "sample", digest), raw)
        export = subprocess.run([sys.executable, "-I", SCRIPTS / "comparison_clock.py",
                                 "manifest", trial, "sample", "--study-sha256", digest],
                                capture_output=True, check=True, timeout=5)
        self.assertEqual(export.stdout, raw)
        cli_trial = self.study_dir / "cli-fresh"
        cli_freeze = subprocess.run(
            [sys.executable, "-I", SCRIPTS / "comparison_clock.py", "freeze", cli_trial,
             "--task", "sample", self.base, manifest, hashlib.sha256(raw).hexdigest(),
             "manual"], capture_output=True, check=True, timeout=5)
        self.assertEqual(clock.load_study(cli_trial, cli_freeze.stdout.decode().strip())[0],
                         cli_freeze.stdout.decode().strip())
        self.assertEqual(clock.freeze(trial, assignment), digest)
        self.assertEqual(clock.record(trial, "sample", "manual", io.BytesIO(b"blocked\n"), self.feedback, digest), 0)
        manifest.write_bytes(b"edited source no longer used")
        self.assertEqual(clock.load_study(trial, digest)[0], digest)
        frozen.write_bytes(raw + b"\n")
        with self.assertRaisesRegex(ValueError, "frozen task manifest differs"):
            clock.record(trial, "sample", "factory", io.BytesIO(b"start\n"), self.feedback, digest)
        with self.assertRaisesRegex(ValueError, "frozen task manifest differs"):
            clock.verified_manifest(trial, "sample", digest)
        self.assertFalse((trial / "sample.factory.jsonl").exists())

    def test_stage_uses_frozen_bundle_and_creates_independent_checkouts(self):
        manifest = self.study_dir / "inputs.json"
        raw = self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        (self.checkout / "sample.py").write_text("value = 99\n")
        manual = subprocess.run(
            [sys.executable, "-I", SCRIPTS / "comparison_clock.py", "stage", trial, "sample",
             self.bundle, self.study_dir, "--study-sha256", digest],
            capture_output=True, check=True, timeout=10)
        first = Path(os.fsdecode(manual.stdout).strip())
        second = clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
        self.assertNotEqual(first, second)
        self.assertEqual((first.parent / "manifest.json").read_bytes(), raw)
        self.assertEqual(stat.S_IMODE((first.parent / "manifest.json").stat().st_mode), 0o600)
        self.assertEqual((first / "sample.py").read_bytes(), b"value = 1\n")
        (first / "sample.py").write_bytes(b"edited\n")
        self.assertEqual((second / "sample.py").read_bytes(), b"value = 1\n")
        self.assertEqual(subprocess.check_output(["git", "-C", second, "rev-parse", "HEAD"],
                                                      env=self.git_env).decode().strip(),
                         self.base)
        self.assertEqual(subprocess.check_output(["git", "-C", second, "remote"], env=self.git_env), b"")
        self.assertFalse((second.parent / "base.bundle").exists())

    def test_stage_imports_sha256_bundle_at_the_pinned_revision(self):
        self.checkout = self.study_dir / "sha256-source"
        self.checkout.mkdir()
        self.git("init", "--quiet", "--object-format=sha256")
        (self.checkout / "sample.py").write_bytes(b"value = 1\n")
        self.git("add", "sample.py")
        self.git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                 "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "initial")
        self.base = self.git("rev-parse", "--verify", "HEAD^{commit}").decode().strip()
        manifest = self.study_dir / "sha256-inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "sha256-trial"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        staged = clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
        self.checkout = staged
        self.assertEqual(self.git("rev-parse", "--show-object-format").strip(), b"sha256")
        self.assertEqual(self.git("rev-parse", "HEAD").decode().strip(), self.base)
        self.assertEqual((staged / "sample.py").read_bytes(), b"value = 1\n")

    def test_stage_accepts_git_history_with_an_empty_subtree(self):
        empty_tree = self.git("mktree", input_bytes=b"").strip()
        entries = self.git("ls-tree", self.base) + b"040000 tree " + empty_tree + b"\tempty\n"
        tree = self.git("mktree", input_bytes=entries).decode().strip()
        prior = self.base
        self.base = self.git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                             "-c", "commit.gpgsign=false", "commit-tree", tree, "-p", prior,
                             "-m", "retain an empty tree").decode().strip()
        self.git("update-ref", "HEAD", self.base, prior)
        manifest = self.study_dir / "empty-tree-inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "empty-tree-trial"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        staged = clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
        self.checkout = staged
        self.assertEqual(self.git("rev-parse", "HEAD").decode().strip(), self.base)
        self.assertIn(b"\tempty\n", self.git("ls-tree", "HEAD"))
        self.assertFalse((staged / "empty").exists())
        self.assertEqual((staged / "sample.py").read_bytes(), b"value = 1\n")

    def test_stage_ignores_host_attributes_and_keeps_tracked_attributes(self):
        (self.checkout / "tracked.txt").write_bytes(b"tracked\n")
        (self.checkout / ".gitattributes").write_text("tracked.txt text eol=crlf\n")
        self.git("add", "tracked.txt", ".gitattributes")
        self.git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                 "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "attributes")
        self.base = self.git("rev-parse", "HEAD").decode().strip()
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        xdg = self.study_dir / "xdg"
        (xdg / "git").mkdir(parents=True)
        (xdg / "git" / "attributes").write_text("*.py text eol=crlf\n")
        with patch.dict(os.environ, {"XDG_CONFIG_HOME": str(xdg)}):
            arm = clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
        self.assertEqual((arm / "sample.py").read_bytes(), b"value = 1\n")
        self.assertEqual((arm / "tracked.txt").read_bytes(), b"tracked\r\n")
        with patch.object(clock, "MAX_ATTRIBUTE_SOURCE_BYTES", 0):
            with self.assertRaisesRegex(ValueError, "tracked attribute source size limit"):
                clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
        self.assertEqual([path.resolve() for path in self.study_dir.glob("comparison-*")], [arm.parent])

    def test_imported_frozen_study_requires_bundle_pin_before_recording(self):
        manifest = self.study_dir / "sample.manifest.json"
        manifest.write_text(json.dumps({"base_revision": self.base}))
        task = {"id": "sample", "base_revision": self.base, "first_arm": "factory",
                "manifest_sha256": hashlib.sha256(manifest.read_bytes()).hexdigest()}
        plan = json.dumps({"version": 2, "tasks": [task]}).encode()
        (self.study_dir / "study.json").write_bytes(plan)
        pin = hashlib.sha256(plan).hexdigest()
        with self.assertRaisesRegex(ValueError, "must pin base_bundle_sha256"):
            clock.record(self.study_dir, "sample", "factory", io.BytesIO(b"start\n"),
                         self.feedback, pin)
        self.assertFalse(self.path.exists())
        with self.assertRaisesRegex(ValueError, "must pin base_bundle_sha256"):
            clock.REPORT["build_report"](self.study_dir, pin)

    def test_stage_refuses_changed_bundle_or_wrong_base_and_removes_partial_stage(self):
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        changed = self.study_dir / "changed.bundle"
        changed.write_bytes(self.bundle.read_bytes() + b"changed")
        with self.assertRaisesRegex(ValueError, "differs from the reviewed manifest"):
            clock.stage_checkout(trial, "sample", digest, changed, self.study_dir)
        wrong_base = "1" * len(self.base)
        self.reviewed_inputs(manifest, base_revision=wrong_base)
        bad = self.study_dir / "wrong-base"
        digest = clock.freeze(bad, [self.assignment(manifest, base=wrong_base)])
        with self.assertRaisesRegex(ValueError, "only the assigned commit"):
            clock.stage_checkout(bad, "sample", digest, self.bundle, self.study_dir)
        self.assertEqual(list(self.study_dir.glob("comparison-*")), [])

    def test_stage_checks_pack_limits_before_running_git(self):
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        bounds = clock.inspect_bundle_pack.__globals__
        for bound, reason in (("MAX_PACK_OBJECTS", "pack header or object count"),
                              ("MAX_EXPANDED_BYTES", "expanded history limit")):
            with self.subTest(bound=bound), patch.dict(bounds, {bound: 1}):
                with patch.object(clock.subprocess, "Popen") as popen:
                    with self.assertRaisesRegex(ValueError, reason):
                        clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
                popen.assert_not_called()
                self.assertEqual(list(self.study_dir.glob("comparison-*")), [])

    def test_comparison_pack_decodes_five_byte_sizes_at_supported_boundaries(self):
        headers = (("b080808001", 32 * 1024 * 1024), ("b080808004", MAX_OBJECT_BYTES))
        for encoded, size in headers:
            with self.subTest(size=size):
                self.assertEqual(object_header(io.BytesIO(bytes.fromhex(encoded))), (3, size))

    def test_comparison_bundle_header_requires_complete_unfiltered_history(self):
        header = self.study_dir / "header-only.bundle"
        for line, message in ((b"@filter=blob:none", "cannot declare filters"),
                              (b"-" + self.base.encode(), "without prerequisites")):
            with self.subTest(line=line):
                header.write_bytes(b"# v3 git bundle\n" + line + b"\n\n")
                with self.assertRaisesRegex(ValueError, message):
                    clock.inspect_bundle_pack(header, self.base)

    def test_stage_counts_reconstructed_deltas_in_reviewed_pack(self):
        tracked = self.checkout / "draft.txt"
        paragraphs = [f"Public fixture paragraph {index}." for index in range(1000)]
        for revision in (1, 2, 3):
            paragraphs[20] = f"Public revision {revision}"
            tracked.write_text("\n".join(paragraphs) + "\n")
            self.git("add", "draft.txt")
            self.git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                     "commit", "-qm", f"draft {revision}")
        self.base = self.git("rev-parse", "HEAD").decode().strip()
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        bounds = clock.inspect_bundle_pack.__globals__
        inflate = Mock(wraps=bounds["inflate_object"])
        delta_size = Mock(wraps=bounds["delta_output_size"])
        with patch.dict(bounds, {"inflate_object": inflate, "delta_output_size": delta_size}):
            clock.inspect_bundle_pack(self.bundle, self.base)
        stored = sum(call.args[1] for call in inflate.call_args_list)
        self.assertGreater(delta_size.call_count, 0)
        with patch.dict(bounds, {"MAX_EXPANDED_BYTES": stored}):
            with patch.object(clock.subprocess, "Popen") as popen:
                with self.assertRaisesRegex(ValueError, "expanded history limit"):
                    clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
            popen.assert_not_called()

    def test_stage_sigterm_cancels_active_child_and_cleans_up(self):
        self.check_stage_cancellation(signal.SIGTERM)

    def test_stage_sighup_cancels_active_child_and_cleans_up(self):
        self.check_stage_cancellation(signal.SIGHUP)

    def check_stage_cancellation(self, signum):
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        bin_dir = self.study_dir / "bin"
        bin_dir.mkdir()
        pid_file = self.study_dir / "git.pid"
        git = bin_dir / "git"
        git.write_text('#!/bin/sh\nprintf "%s\\n" "$$" > "$TEST_GIT_PID"\nexec /bin/sleep 30\n')
        git.chmod(0o700)
        env = dict(self.git_env, PATH=str(bin_dir) + os.pathsep + os.environ["PATH"],
                   TEST_GIT_PID=str(pid_file))
        command = [sys.executable, "-I", SCRIPTS / "comparison_clock.py", "stage", trial,
                   "sample", self.bundle, self.study_dir, "--study-sha256", digest]
        with subprocess.Popen(command, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as stage:
            try:
                deadline = time.monotonic() + 4
                while (not pid_file.exists() or not pid_file.stat().st_size) and time.monotonic() < deadline:
                    time.sleep(0.02)
                pid = int(pid_file.read_text())
                stage.send_signal(signum)
                _, errors = stage.communicate(timeout=4)
                self.assertEqual(stage.returncode, 128 + signum, errors)
                state = subprocess.run(["/bin/ps", "-p", str(pid), "-o", "stat="],
                                       capture_output=True, text=True, timeout=4)
                self.assertTrue(state.returncode == 1 or state.stdout.strip().startswith("Z"))
                self.assertEqual(list(self.study_dir.glob("comparison-*")), [])
            finally:
                if stage.poll() is None:
                    stage.kill()

    def test_stage_rejects_canonically_equivalent_case_folded_paths(self):
        entries = b"".join(
            ("100644 blob " + self.base + " 1\t" + name + "\0").encode()
            for name in ("\u1f82", "\u1f80\u0300")
        )
        with self.assertRaisesRegex(ValueError, "colliding paths"):
            clock.check_stage_tree(entries)

    def test_stage_bounds_tracked_attribute_sources_in_aggregate(self):
        revision = self.base.encode()
        entry = b"100644 blob " + revision + b" 4\t"
        first = entry + b".gitattributes\0"
        second = entry + b"source/.gitattributes\0"
        ordinary = entry + b"source/data.txt\0"
        with patch.object(clock, "MAX_ATTRIBUTE_SOURCE_BYTES", 7):
            self.assertEqual(len(clock.check_stage_tree(first + ordinary)), 2)
            with self.assertRaisesRegex(ValueError, "tracked attribute source size limit"):
                clock.check_stage_tree(first + second)

    def test_stage_accepts_only_canonical_git_attribute_file_entries(self):
        revision = self.base.encode()
        blob = b"100644 blob " + revision + b" 1\t"
        tree = b"040000 tree " + revision + b" -\t"
        canonical = b"source/.gitattributes"
        self.assertIn(canonical, clock.check_stage_tree(blob + canonical + b"\0"))
        for entry in (blob + b"source/.GitAttributes", tree + canonical):
            with self.subTest(entry=entry):
                with self.assertRaisesRegex(ValueError, "named exactly .gitattributes"):
                    clock.check_stage_tree(entry + b"\0")

    def test_stage_rejects_attribute_alias_reported_by_filesystem_lookup(self):
        original = os.stat

        def volume_stat(path, **kwargs):
            if path == ".gitattributes" and kwargs.get("dir_fd") is not None:
                return original("different-name", **kwargs)
            return original(path, **kwargs)

        entries = {b"different-name": (b"100644", 1)}
        with patch.object(clock.os, "stat", side_effect=volume_stat):
            with self.assertRaisesRegex(ValueError, "aliases .gitattributes on the staging volume"):
                clock.verify_checkout_path_lookup(self.study_dir, entries, lambda: None)

    def test_stage_lookup_uses_no_more_path_space_than_checkout(self):
        touch = Path.touch
        tracked = self.study_dir / "checkout" / "nested" / "file"

        def bounded_touch(path, **kwargs):
            self.assertLessEqual(len(os.fsencode(path)), len(os.fsencode(tracked)))
            return touch(path, **kwargs)

        entries = {b"nested": (b"040000", 0), b"nested/file": (b"100644", 1)}
        with patch.object(Path, "touch", autospec=True, side_effect=bounded_touch) as probe:
            clock.verify_checkout_path_lookup(self.study_dir, entries, lambda: None)
        probe.assert_called_once()

    def test_stage_rejects_directory_alias_reported_by_filesystem_lookup(self):
        mkdir = Path.mkdir

        def volume_mkdir(path, *args, **kwargs):
            if path.name == "second-dir":
                return mkdir(path.parent / "first-dir", *args, **kwargs)
            return mkdir(path, *args, **kwargs)

        entries = {b"first-dir": (b"040000", 0), b"second-dir": (b"040000", 0)}
        with patch.object(Path, "mkdir", autospec=True, side_effect=volume_mkdir):
            with self.assertRaisesRegex(ValueError, "paths alias on the staging volume"):
                clock.verify_checkout_path_lookup(self.study_dir, entries, lambda: None)

    def test_stage_reserves_git_metadata_paths_during_lookup(self):
        entries = {b"source": (b"040000", 0), b"source/.git": (b"100644", 1)}
        with self.assertRaisesRegex(ValueError, "paths alias on the staging volume"):
            clock.verify_checkout_path_lookup(self.study_dir, entries, lambda: None)

    def test_stage_retains_checkout_settings_for_later_git_commands(self):
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        arm = clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
        for setting in clock.STAGED_GIT_CONFIG:
            key, expected = setting.split("=", 1)
            result = subprocess.check_output(["git", "-C", arm, "config", "--local", "--get", key],
                                             env=self.git_env, text=True)
            self.assertEqual(result.rstrip("\n"), expected)

    def test_checkout_preflight_budgets_line_endings_and_rejects_filters(self):
        files = {b"public.txt": 12}

        def attributes(**values):
            return b"".join(b"public.txt\0" + name.encode() + b"\0" + value.encode() + b"\0"
                            for name, value in values.items())

        with patch.object(clock, "MAX_CHECKOUT_BLOB_BYTES", 20):
            clock.check_checkout_conversions(files, attributes(eol="lf"))
            with self.assertRaisesRegex(ValueError, "converted Git checkout"):
                clock.check_checkout_conversions(files, attributes(eol="crlf"))
            with self.assertRaisesRegex(ValueError, "cannot declare Git filters"):
                clock.check_checkout_conversions(files, attributes(ident="set"))
            with self.assertRaisesRegex(ValueError, "cannot declare Git filters"):
                clock.check_checkout_conversions(files, attributes(filter="unspecified"))

    def test_checkout_attribute_scan_bounds_duplicate_state_per_path(self):
        files = {b"one": 1, b"two": 1}
        first = b"one\0alpha\0set\0"
        second = b"two\0beta\0set\0"
        with patch.object(clock, "MAX_ATTRIBUTES_PER_PATH", 1):
            clock.check_checkout_conversions(files, first + second)
            with self.assertRaisesRegex(ValueError, "attribute count per path"):
                clock.check_checkout_conversions(files, first + b"one\0beta\0set\0")
        with self.assertRaisesRegex(ValueError, "complete checkout attributes"):
            clock.check_checkout_conversions(files, first + second + first)

    def test_checkout_requires_distinct_materialized_entries(self):
        old, other = self.checkout / "old.txt", self.checkout / "other.txt"
        old.write_bytes(b"one")
        os.link(old, other)
        entries = {b"old.txt": (b"100644", 3), b"other.txt": (b"100644", 3)}
        with self.assertRaisesRegex(ValueError, "aliased or incompatible"):
            clock.verify_materialized_checkout(self.checkout, entries, lambda: None)

    def test_checkout_verifies_executable_permission(self):
        path = self.checkout / "public.sh"
        path.write_text("#!/bin/sh\n")
        entries = {b"public.sh": (b"100755", path.stat().st_size)}
        path.chmod(0o600)
        with self.assertRaisesRegex(ValueError, "tracked executable bit"):
            clock.verify_materialized_checkout(self.checkout, entries, lambda: None)
        path.chmod(0o700)
        clock.verify_materialized_checkout(self.checkout, entries, lambda: None)

    def test_stage_refuses_trees_beyond_the_checkout_depth_limit(self):
        path = b"/".join([b"source"] * (clock.MAX_CHECKOUT_PATH_COMPONENTS + 1))
        raw = b"100644 blob " + self.base.encode() + b" 1\t" + path + b"\0"
        with self.assertRaisesRegex(ValueError, "checkout depth limit"):
            clock.check_stage_tree(raw)

    def test_unconfirmed_git_cleanup_is_bounded(self):
        process = Mock(pid=12345)
        process.wait.side_effect = subprocess.TimeoutExpired("test", 2)
        with patch.object(clock.os, "killpg"), patch.object(clock, "git_group_has_live_processes",
                                                            return_value=False):
            with self.assertRaisesRegex(clock.StageCleanupUnconfirmed, "cleanup deadline"):
                clock.terminate_git_group(process)
        process.wait.assert_called_once()
        self.assertLessEqual(process.wait.call_args.kwargs["timeout"], clock.GIT_CLEANUP_SECONDS)

    def test_process_scan_timeout_does_not_wait_again_after_kill(self):
        scan = Mock()
        scan.wait.side_effect = subprocess.TimeoutExpired("fixture process scan", 0.2)
        reader, writer = os.pipe()
        os.close(writer)
        with os.fdopen(reader, "rb") as output, patch.object(clock.subprocess, "Popen", return_value=scan) as launch:
            scan.stdout = output
            with self.assertRaisesRegex(clock.StageCleanupUnconfirmed, "verify Git process-group exit"):
                clock.git_group_has_live_processes(12345, include_leader=True, deadline=time.monotonic() + 0.2)
        self.assertTrue(launch.call_args.kwargs["start_new_session"])
        scan.wait.assert_called_once()
        self.assertGreater(scan.wait.call_args.kwargs["timeout"], 0)
        self.assertLessEqual(scan.wait.call_args.kwargs["timeout"], 0.2)
        scan.kill.assert_called_once_with()
        scan.poll.assert_called_once_with()

    def test_process_scan_stops_at_the_output_limit(self):
        scan = Mock()
        reader, writer = os.pipe()
        try:
            os.write(writer, b"synthetic process listing")
            with os.fdopen(reader, "rb") as output, patch.object(clock.subprocess, "Popen", return_value=scan), \
                    patch.object(clock, "MAX_PROCESS_SCAN_BYTES", 4):
                scan.stdout = output
                with self.assertRaises(clock.StageCleanupUnconfirmed):
                    clock.git_group_has_live_processes(12345, include_leader=True, deadline=time.monotonic() + 1)
        finally:
            os.close(writer)
        scan.kill.assert_called_once_with()
        scan.wait.assert_not_called()

    def test_process_scan_requires_the_unreaped_supervisor_in_its_own_group(self):
        for listing, expected in ((b"12345 12345 Z\n", False),
                                  (b"12345 12345 Z\n12346 12345 S\n", True),
                                  (b"12345 12000 Z\n12346 12345 S\n", None),
                                  (b"12346 12345 S\n", None)):
            with self.subTest(listing=listing):
                reader, writer = os.pipe()
                os.write(writer, listing)
                os.close(writer)
                with os.fdopen(reader, "rb") as output, patch.object(clock.subprocess, "Popen") as launch:
                    launch.return_value.stdout = output
                    launch.return_value.wait.return_value = 0
                    if expected is None:
                        with self.assertRaisesRegex(clock.StageCleanupUnconfirmed, "verify Git process-group exit"):
                            clock.git_group_has_live_processes(12345, include_leader=True,
                                                                deadline=time.monotonic() + 1)
                    else:
                        self.assertEqual(clock.git_group_has_live_processes(12345, include_leader=True,
                                                                          deadline=time.monotonic() + 1), expected)

    def test_denied_group_signal_does_not_treat_exited_leader_as_cleanup(self):
        process = Mock(pid=12345)
        with patch.object(clock.os, "killpg", side_effect=PermissionError):
            with self.assertRaisesRegex(clock.StageCleanupUnconfirmed, "process-group cleanup"):
                clock.terminate_git_group(process)
        process.wait.assert_not_called()

    def test_stage_bounds_checkout_file_and_directory_count(self):
        revision = self.base.encode()
        listing = (b"040000 tree " + revision + b" -\tsource\0" +
                   b"100644 blob " + revision + b" 0\tsource/sample.py\0")
        with patch.object(clock, "MAX_CHECKOUT_ENTRIES", 1):
            with self.assertRaisesRegex(ValueError, "checkout entry count limit"):
                clock.check_stage_tree(listing)
        with patch.object(clock, "MAX_CHECKOUT_ENTRIES", 2):
            self.assertEqual(len(clock.check_stage_tree(listing)), 2)

    def test_successful_git_phase_requires_an_exited_process_group(self):
        process = Mock(pid=12345, returncode=0)
        deadline = time.monotonic() + 1
        with patch.object(clock, "git_group_has_live_processes", return_value=True) as check:
            with self.assertRaisesRegex(ValueError, "helpers were still running"):
                clock.confirm_git_group_exit(process, deadline)
            check.assert_called_once_with(process.pid, include_leader=False, deadline=deadline)
        with patch.object(clock, "git_group_has_live_processes", return_value=False):
            clock.confirm_git_group_exit(process, deadline)

    def test_quiet_git_stage_rejects_success_with_diagnostics_without_revealing_them(self):
        command = [sys.executable, "-I", "-c", "import sys; sys.stderr.write('fixture diagnostic')"]
        with self.assertRaisesRegex(ValueError, "check-attr reported diagnostics") as error:
            clock.run_stage_git(command, self.git_env, "check-attr", lambda: None, require_quiet=True)
        self.assertNotIn("fixture diagnostic", str(error.exception))

    def test_phase_scan_error_is_distinct_from_unconfirmed_final_git_cleanup(self):
        anchor = Mock(pid=12345)
        with patch.object(clock, "git_group_has_live_processes",
                          side_effect=clock.StageCleanupUnconfirmed("scan interrupted")):
            with self.assertRaisesRegex(ValueError, "verify Git helpers") as error:
                clock.confirm_git_group_exit(anchor, time.monotonic() + 1)
        self.assertNotIsInstance(error.exception, clock.StageCleanupUnconfirmed)

    def test_staging_closes_status_pipe_if_lifetime_allocation_fails(self):
        descriptors = os.pipe()
        try:
            with patch.object(clock.os, "pipe", side_effect=[descriptors, OSError(errno.EMFILE, "fixture")]):
                with self.assertRaises(OSError) as error:
                    clock.run_stage_git([], {}, "test", lambda: None)
            self.assertEqual(error.exception.errno, errno.EMFILE)
            for descriptor in descriptors:
                with self.assertRaises(OSError) as closed:
                    os.fstat(descriptor)
                self.assertEqual(closed.exception.errno, errno.EBADF)
        finally:
            for descriptor in descriptors:
                try:
                    os.close(descriptor)
                except OSError as err:
                    if err.errno != errno.EBADF:
                        raise

    def test_staging_does_not_start_a_git_phase_after_cancellation(self):
        interrupted = Mock(side_effect=clock.StageInterrupted(signal.SIGTERM))
        with patch.object(clock.subprocess, "Popen") as launch:
            with self.assertRaises(clock.StageInterrupted) as raised:
                clock.run_stage_git([], {}, "test", interrupted)
        launch.assert_not_called()
        self.assertEqual(raised.exception.args, (signal.SIGTERM,))

    def test_staging_requires_waitable_child_processes(self):
        with patch.object(clock.signal, "getsignal", return_value=signal.SIG_IGN), \
                patch.object(clock.subprocess, "Popen") as launch:
            with self.assertRaisesRegex(ValueError, "default SIGCHLD disposition"):
                clock.run_stage_git([], {}, "test", lambda: None)
        launch.assert_not_called()

    def test_staging_supervisor_enforces_deadline_without_parent_polling(self):
        status_read, status_write = os.pipe()
        lifetime_read, lifetime_write = os.pipe()
        try:
            command = [sys.executable, "-I", "-c", clock.GIT_STAGE_SUPERVISOR,
                       str(status_write), str(lifetime_read), "0.3",
                       "/bin/sleep", "10"]
            started = time.monotonic()
            with subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                  stderr=subprocess.DEVNULL, start_new_session=True,
                                  pass_fds=(status_write, lifetime_read)) as supervisor:
                try:
                    self.assertEqual(supervisor.wait(timeout=4), -signal.SIGKILL)
                    self.assertGreaterEqual(time.monotonic() - started, 0.25)
                finally:
                    if supervisor.returncode is None:
                        clock.terminate_git_group(supervisor)
        finally:
            for fd in (status_read, status_write, lifetime_read, lifetime_write):
                os.close(fd)

    def test_staging_supervisor_keeps_watchdog_when_status_reader_closes(self):
        status_read, status_write = os.pipe()
        lifetime_read, lifetime_write = os.pipe()
        os.close(status_read)
        try:
            command = [sys.executable, "-I", "-c", clock.GIT_STAGE_SUPERVISOR,
                       str(status_write), str(lifetime_read), "0.3", "/usr/bin/true"]
            started = time.monotonic()
            with subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                  stderr=subprocess.DEVNULL, start_new_session=True,
                                  pass_fds=(status_write, lifetime_read)) as supervisor:
                try:
                    self.assertEqual(supervisor.wait(timeout=4), -signal.SIGKILL)
                    self.assertGreaterEqual(time.monotonic() - started, 0.25)
                finally:
                    if supervisor.returncode is None:
                        clock.terminate_git_group(supervisor)
        finally:
            for fd in (status_write, lifetime_read, lifetime_write):
                os.close(fd)

    def test_git_cleanup_reaps_the_anchor_only_after_signaling_and_checking_the_group(self):
        events = []
        anchor = Mock(pid=12345)
        anchor.wait.side_effect = lambda **_: events.append("reap")
        with patch.object(clock.os, "killpg", side_effect=lambda *_: events.append("signal")), \
                patch.object(clock, "git_group_has_live_processes",
                             side_effect=lambda *_, **__: events.append("check") or False):
            clock.terminate_git_group(anchor)
        self.assertEqual(events, ["signal", "check", "reap"])

    def test_stage_rejects_large_tree_listing_and_expanded_blobs(self):
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        for bound, reason in (("MAX_TREE_BYTES", "listing exceeds the output limit"),
                              ("MAX_RAW_TREE_LIST_BYTES", "factory file listing size limit"),
                              ("MAX_RAW_CHECKOUT_BYTES", "raw checkout blob size limit")):
            with self.subTest(bound=bound), patch.object(clock, bound, 5):
                with self.assertRaisesRegex(ValueError, reason):
                    clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
                self.assertEqual(list(self.study_dir.glob("comparison-*")), [])

    def test_stage_refuses_a_tracked_symlink(self):
        (self.checkout / "outside").symlink_to("../inputs.json")
        self.git("add", "outside")
        self.git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                 "-c", "core.hooksPath=" + os.devnull, "commit", "-qm", "link")
        self.base = self.git("rev-parse", "HEAD").decode().strip()
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])
        with self.assertRaisesRegex(ValueError, "regular files and directories"):
            clock.stage_checkout(trial, "sample", digest, self.bundle, self.study_dir)
        self.assertEqual(list(self.study_dir.glob("comparison-*")), [])

    def test_freeze_refuses_bases_that_are_not_full_git_commit_ids(self):
        manifest = self.study_dir / "inputs.json"
        trial = self.study_dir / "fresh"
        for base in ("HEAD", self.base[:8], self.base.upper()):
            with self.subTest(base=base):
                self.reviewed_inputs(manifest, base_revision=base)
                with self.assertRaisesRegex(ValueError, "full lowercase Git commit ID"):
                    clock.freeze(trial, [self.assignment(manifest, base=base)])
                self.assertFalse(trial.exists())

    def test_imported_frozen_study_cannot_bypass_full_base_validation(self):
        manifest = self.study_dir / "sample.manifest.json"
        raw = self.reviewed_inputs(manifest, base_revision="HEAD")
        row = dict(TASK, base_revision="HEAD", manifest_sha256=hashlib.sha256(raw).hexdigest())
        study = (json.dumps({"version": 2, "tasks": [row]}) + "\n").encode()
        (self.study_dir / "study.json").write_bytes(study)
        with self.assertRaisesRegex(ValueError, "full lowercase Git commit ID"):
            clock.load_study(self.study_dir, hashlib.sha256(study).hexdigest())

    def test_git_failure_reports_only_a_known_diagnostic_category(self):
        failure = clock.git_failure("clone", 128, b"fatal: cannot write /local/private/checkout: No space left on device")
        self.assertIn("scratch storage is full", str(failure))
        self.assertNotIn("/local/private/checkout", str(failure))
        bad_pack = clock.git_failure("clone", 128, b"fatal: pack has bad object at offset 17: private detail")
        self.assertIn("Git rejected the bundle pack", str(bad_pack))
        self.assertNotIn("private detail", str(bad_pack))
        ambiguous = clock.git_failure("checkout", 128, b"error: invalid pack.txt: File name too long")
        self.assertNotIn("Git rejected the bundle pack", str(ambiguous))

    def test_failed_git_phase_cleans_up_and_classifies_late_stderr(self):
        script = ("import sys; sys.stderr.write('warning\\n' * 4000); "
                  "sys.stderr.write('fatal: cannot write: No space left on device\\n'); "
                  "sys.exit(1)")
        with patch.object(clock, "terminate_git_group", wraps=clock.terminate_git_group) as cleanup:
            with self.assertRaisesRegex(ValueError, "scratch storage is full"):
                clock.run_stage_git([sys.executable, "-I", "-c", script], self.git_env,
                                    "clone", lambda: None)
        cleanup.assert_called_once()

    def test_freeze_rejects_changes_since_manifest_review(self):
        manifest = self.study_dir / "reviewed.json"
        manifest.write_text(json.dumps({"base_revision": self.base, "checks": ["original"]}))
        reviewed_sha256 = hashlib.sha256(manifest.read_bytes()).hexdigest()
        manifest.write_text(json.dumps({"base_revision": self.base, "checks": ["changed"]}))
        trial = self.study_dir / "fresh"
        with self.assertRaisesRegex(ValueError, "frozen task manifest differs"):
            clock.freeze(trial, [self.assignment(manifest, reviewed_sha256=reviewed_sha256)])
        self.assertFalse(trial.exists())

    def test_frozen_study_requires_original_pin_at_record_and_report(self):
        manifest = self.study_dir / "inputs.json"
        self.reviewed_inputs(manifest, task="synthetic")
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, [self.assignment(manifest)])

        with self.assertRaisesRegex(ValueError, "independently retained"):
            clock.record(trial, "sample", "manual", io.BytesIO(b"blocked\n"), self.feedback)
        with self.assertRaisesRegex(ValueError, "independently retained"):
            clock.REPORT["build_report"](trial, allow_unpinned_legacy=True)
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
        self.reviewed_inputs(manifest, planned_first_arm="manual")
        trial = self.study_dir / "fresh"
        clock.freeze(trial, [self.assignment(manifest)])
        plan_file = trial / "study.json"
        plan = json.loads(plan_file.read_bytes())
        plan["tasks"][0]["first_arm"] = "factory"
        changed = json.dumps(plan).encode()
        plan_file.write_bytes(changed)
        with self.assertRaisesRegex(ValueError, "assigned first arm"):
            clock.load_study(trial, hashlib.sha256(changed).hexdigest())

    def test_freeze_requires_a_named_destination(self):
        for destination in (".", "..", "/"):
            with self.subTest(destination=destination):
                with self.assertRaisesRegex(ValueError, "final directory name"):
                    clock.freeze(destination, [])

    def test_freeze_retry_after_file_sync_error(self):
        manifest = self.study_dir / "planned.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        assignment = [self.assignment(manifest)]
        with patch.object(clock.os, "fsync", side_effect=OSError("failed writeback")):
            with self.assertRaisesRegex(OSError, "failed writeback"):
                clock.freeze(trial, assignment)
        self.assertFalse(trial.exists())
        self.assertFalse(list(self.study_dir.glob(".comparison-freeze-*")))
        self.assertEqual(clock.freeze(trial, assignment),
                         hashlib.sha256((trial / "study.json").read_bytes()).hexdigest())

    def test_freeze_recovers_after_ambiguous_publication_and_preserves_conflicts(self):
        manifest = self.study_dir / "planned.json"
        self.reviewed_inputs(manifest)
        trial = self.study_dir / "fresh"
        assignment = [self.assignment(manifest)]
        original_fsync = os.fsync

        def sync(fd):
            if trial.is_dir():
                raise OSError("parent writeback uncertain")
            return original_fsync(fd)

        with patch.object(clock.os, "fsync", side_effect=sync):
            with self.assertRaisesRegex(OSError, "parent writeback uncertain"):
                clock.freeze(trial, assignment)
        original = (trial / "study.json").read_bytes()
        with patch.object(clock.tempfile, "TemporaryDirectory", side_effect=OSError("no scratch space")):
            self.assertEqual(clock.freeze(trial, assignment), hashlib.sha256(original).hexdigest())
        with self.assertRaises(FileExistsError):
            clock.freeze(trial, [self.assignment(manifest, first_arm="factory")])
        self.assertEqual((trial / "study.json").read_bytes(), original)
        empty = self.study_dir / "empty"
        empty.mkdir()
        with self.assertRaises(FileExistsError):
            clock.freeze(empty, assignment)
        self.assertEqual(list(empty.iterdir()), [])

    def test_record_and_report_bind_study_and_evidence_to_one_open_directory(self):
        for operation in (lambda: self.replay(b"blocked\n"),
                          lambda: clock.REPORT["build_report"](self.study_dir, self.study_sha)):
            with patch.object(os, "open", wraps=os.open) as opened:
                operation()
            directory_opens = [call for call in opened.call_args_list if call.args[1] & os.O_DIRECTORY]
            self.assertEqual(len(directory_opens), 1)
            study_files = {"study.json", "sample.manifest.json", "sample.factory.jsonl"}
            file_calls = [call for call in opened.call_args_list if call.args[0] in study_files]
            self.assertEqual({call.args[0] for call in file_calls}, study_files)
            directory_fds = {call.kwargs.get("dir_fd") for call in file_calls}
            self.assertEqual(len(directory_fds), 1)
            self.assertIsInstance(directory_fds.pop(), int)

    def test_freeze_retry_validates_through_the_open_study_directory(self):
        manifest = self.study_dir / "planned.json"
        self.reviewed_inputs(manifest)
        assignment = [self.assignment(manifest)]
        trial = self.study_dir / "fresh"
        digest = clock.freeze(trial, assignment)
        original = clock.REPORT["load_study_at"]
        verified_digests = []

        def load(directory_fd, expected_digest):
            self.assertTrue(os.path.samestat(os.fstat(directory_fd), trial.stat()))
            verified_digests.append(expected_digest)
            return original(directory_fd, expected_digest)

        with patch.dict(clock.REPORT, {"load_study_at": load}), patch.object(
                clock.tempfile, "TemporaryDirectory", side_effect=AssertionError("retry created scratch")):
            self.assertEqual(clock.freeze(trial, assignment), digest)
        self.assertEqual(verified_digests, [digest])

    def test_freeze_syncs_parent_before_returning_digest(self):
        manifest = self.study_dir / "planned.json"
        self.reviewed_inputs(manifest)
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
        self.reviewed_inputs(manifest)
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
                        "manual")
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
