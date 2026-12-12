import hashlib
import json
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / "scripts/comparison_report.py"
REPORT = runpy.run_path(str(SCRIPT))
UTC = "2026-12-03T08:04:01.000000Z"


def hash_bytes(data):
    return hashlib.sha256(data).hexdigest()


class ComparisonReportTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        self.freeze("one", "two", "three")

    def freeze(self, *ids):
        tasks = [
            {"id": task, "base_revision": "a" * (40 if index == 0 else 64),
             "manifest_sha256": "c" * 64, "first_arm": "factory" if index == 0 else "manual"}
            for index, task in enumerate(ids)
        ]
        data = json.dumps({"version": 1, "tasks": tasks}, indent=4).encode() + b"\n"
        (self.root / "study.json").write_bytes(data)
        self.pin = hash_bytes(data)

    def binding(self, task, arm):
        return {"study_sha256": self.pin, "task": task, "arm": arm}

    def header(self, task, arm):
        return {"event": "session", "version": 1, "utc": UTC, **self.binding(task, arm)}

    def event(self, name, ns, **fields):
        return {"event": name, "ns": ns, "utc": UTC, **fields}

    def log(self, task, arm, *events, header=None, suffix=b""):
        target = self.root / f"{task}.{arm}.jsonl"
        header = self.header(task, arm) if header is None else header
        target.write_bytes(b"".join(json.dumps(row).encode() + b"\n" for row in (header, *events)) + suffix)
        return target

    def observations(self, task, arm, **fields):
        value = {**self.binding(task, arm), **fields}
        (self.root / f"{task}.{arm}.observations.json").write_text(json.dumps(value), encoding="utf-8")

    def evidence(self, task, arm, **fields):
        refs = {}
        for name in ("verification", "handoff"):
            payload = name.encode()
            (self.root / f"{task}.{arm}.{name}").write_bytes(payload)
            refs[name + "_sha256"] = hash_bytes(payload)
        self.observations(task, arm, **refs, **fields)

    def outcome(self, name, arm, outcome="accepted", effort="complete"):
        return self.log(name, arm, self.event("start", 10),
                        self.event("finish", 32, outcome=outcome, effort=effort))

    def report(self):
        return REPORT["build_report"](self.root, allow_unpinned_legacy=True)

    def run_row(self, task, arm):
        return next(row["arms"][arm] for row in self.report()["tasks"] if row["id"] == task)

    def test_count_overlaps_and_include_failed_runs_in_totals(self):
        self.log("one", "manual", self.event("start", 10),
                 self.event("begin", 12, actor="operator", activity="prompt"),
                 self.event("begin", 15, actor="operator", activity="repair"),
                 self.event("begin", 17, actor="reviewer", activity="check"),
                 self.event("end", 22, actor="operator", activity="prompt"),
                 self.event("end", 27, actor="reviewer", activity="check"),
                 self.event("end", 28, actor="operator", activity="repair"),
                 self.event("finish", 30, outcome="accepted", effort="complete"))
        self.evidence("one", "manual", billed_microusd=5, estimated_microusd=9, reserved_microusd=20)
        self.outcome("two", "manual", outcome="failed")
        self.observations("two", "manual", billed_microusd=2, estimated_microusd=0, reserved_microusd=0)
        self.log("three", "manual", self.event("blocked", 0))
        self.log("one", "factory")
        report = self.report()
        manual = report["arms"]["manual"]
        self.assertEqual((manual["assigned"], manual["started"], manual["blocked"]), (3, 2, 1))
        self.assertEqual(manual["verified_accepted"], 1)
        self.assertEqual(manual["accepted_per_started"], 0.5)
        self.assertEqual(manual["outcomes"]["failed"], 1)
        self.assertEqual(manual["metrics"]["person_ns"]["per_accepted"], 26)
        self.assertEqual(manual["metrics"]["person_ns"]["per_accepted_minutes"], 26 / 60_000_000_000)
        self.assertEqual(manual["metrics"]["elapsed_ns"]["per_accepted"], 42)
        self.assertEqual(manual["metrics"]["elapsed_ns"]["per_accepted_seconds"], 42 / 1_000_000_000)
        self.assertEqual(manual["metrics"]["billed_microusd"]["per_accepted"], 7)
        self.assertEqual(manual["metrics"]["estimated_microusd"]["total"], 9)
        self.assertEqual(manual["metrics"]["reserved_microusd"]["total"], 20)
        self.assertEqual(report["arms"]["factory"]["unstarted"], 3)
        self.assertIsNone(report["arms"]["factory"]["metrics"]["billed_microusd"]["per_accepted"])
        self.assertEqual(report["study_sha256"], self.pin)

    def test_unknown_and_open_intervals_preserve_only_observed_portions(self):
        self.log("one", "factory", self.event("start", 10),
                 self.event("begin", 14, actor="operator", activity="prompt"),
                 self.event("end", 16, actor="operator", activity="prompt"),
                 self.event("begin", 18, actor="operator", activity="repair"),
                 self.event("finish", 20, outcome="unresolved", effort="unknown"))
        self.observations("one", "factory", billed_microusd=0, dispatches=1, repairs=None)
        self.log("two", "factory", self.event("start", 30),
                 self.event("begin", 31, actor="reviewer", activity="review"),
                 self.event("end", 34, actor="reviewer", activity="review"))
        factory = self.report()["arms"]["factory"]
        self.assertEqual(factory["outcomes"]["unresolved"], 1)
        self.assertEqual(factory["outcomes"]["unfinished"], 1)
        self.assertEqual(factory["metrics"]["person_ns"],
                         {"total": None, "known_portion": 5, "unknown_started_runs": 2,
                          "per_accepted": None, "per_accepted_minutes": None})
        self.assertEqual(factory["metrics"]["elapsed_ns"]["known_portion"], 14)
        self.assertIsNone(factory["metrics"]["elapsed_ns"]["total"])
        self.assertIsNone(factory["metrics"]["elapsed_ns"]["per_accepted_seconds"])
        self.assertIsNone(factory["metrics"]["billed_microusd"]["total"])
        self.assertEqual(factory["metrics"]["billed_microusd"]["known_portion"], 0)
        self.assertEqual(factory["metrics"]["billed_microusd"]["unknown_started_runs"], 1)

    def test_acceptance_requires_two_matching_local_receipts(self):
        self.outcome("one", "factory")
        self.observations("one", "factory", verification_sha256="c" * 64)
        row = self.run_row("one", "factory")
        self.assertEqual(row["acceptance"], "accepted_unverified")
        self.assertEqual(row["evidence"]["verification"]["check"], "missing_file")
        self.assertEqual(row["evidence"]["handoff"]["check"], "missing_digest")
        self.evidence("one", "factory")
        self.assertEqual(self.run_row("one", "factory")["acceptance"], "evidence_matched")
        (self.root / "one.factory.handoff").write_bytes(b"changed")
        row = self.run_row("one", "factory")
        self.assertEqual(row["evidence"]["handoff"]["check"], "digest_mismatch")
        self.assertEqual(row["acceptance"], "accepted_unverified")
        (self.root / "one.factory.handoff").write_bytes(b"")
        self.observations("one", "factory", verification_sha256=hash_bytes(b"verification"),
                          handoff_sha256=hash_bytes(b""))
        row = self.run_row("one", "factory")
        self.assertEqual(row["evidence"]["handoff"]["check"], "empty_file")
        self.assertEqual(self.report()["arms"]["factory"]["verified_accepted"], 0)

    def test_truncated_finish_and_data_after_terminal_have_no_accepted_credit(self):
        self.evidence("one", "manual")
        complete = self.outcome("one", "manual")
        contents = complete.read_bytes()
        complete.write_bytes(contents[:-1])
        row = self.run_row("one", "manual")
        self.assertEqual((row["state"], row["log_integrity"]), ("unfinished", "truncated"))
        self.assertIsNone(row["acceptance"])
        for ending in (b'{"event":', b'{"event":"garbage"}\n'):
            with self.subTest(ending=ending):
                complete.write_bytes(contents + ending)
                row = self.run_row("one", "manual")
                self.assertEqual(row["state"], "invalid")
                self.assertIs(row["started"], True)
                self.assertIsNone(row["acceptance"])

    def test_refuses_foreign_and_invalid_transitions(self):
        start = self.event("start", 10)
        finish = self.event("finish", 15, outcome="accepted", effort="complete")
        begin = self.event("begin", 10, actor="operator", activity="prompt")
        for events in ((finish,), (start, start), (start, self.event("blocked", 11)),
                       (start, self.event("end", 10, actor="operator", activity="prompt")),
                       (start, begin, begin), (start, begin, finish),
                       (start, self.event("begin", 9, actor="operator", activity="prompt"))):
            with self.subTest(events=events):
                self.log("one", "factory", *events)
                self.assertEqual(self.run_row("one", "factory")["state"], "invalid")
        self.log("one", "factory", start, finish, header=self.header("two", "factory"))
        row = self.run_row("one", "factory")
        self.assertEqual(row["state"], "invalid")
        self.assertIsNone(row["started"])
        self.assertIsNone(self.report()["arms"]["factory"]["accepted_per_started"])

    def test_planned_and_observed_order_use_distinct_clocks(self):
        self.log("one", "manual", self.event("start", 10))
        self.log("one", "factory", self.event("start", 1, utc="2026-12-03T08:05:00Z"))
        task = self.report()["tasks"][0]
        self.assertEqual(task["first_arm"], "factory")
        self.assertEqual(task["observed_first_arm"], "manual")
        self.assertIs(task["observed_order_matches_plan"], False)
        self.log("one", "factory", self.event("start", 1, utc="2026-12-03T08:03:00Z"))
        self.assertIsNone(self.report()["tasks"][0]["observed_first_arm"])

    def test_pairs_distinguish_usable_terminal_results_from_unmatched_runs(self):
        self.freeze("one", "two", "three", "four")
        self.outcome("one", "manual", "failed")
        self.log("one", "factory", self.event("start", 10, utc="2026-12-03T08:05:00Z"),
                 self.event("finish", 20, utc="2026-12-03T08:06:00Z", outcome="accepted", effort="complete"))
        self.evidence("one", "factory")
        self.outcome("two", "manual", "budget_exhausted")
        self.log("two", "factory", self.event("blocked", 1))
        self.outcome("three", "manual", "unresolved")
        self.log("three", "factory", self.event("start", 10), self.event("start", 11))
        self.log("four", "manual", self.event("start", 10),
                 self.event("finish", 15, outcome="accepted", effort="complete"))
        self.log("four", "factory", self.event("start", 1, utc="2026-12-03T08:05:00Z"),
                 self.event("finish", 25, utc="2026-12-03T08:06:00Z", outcome="abandoned", effort="complete"))
        report = self.report()
        self.assertEqual([row["pairing_status"] for row in report["tasks"]],
                         ["both_terminal", "incomplete", "invalid", "unconfirmed_acceptance"])
        self.assertEqual(report["pairing"]["task_counts"],
                         {"both_terminal": 1, "incomplete": 1, "invalid": 1, "unconfirmed_acceptance": 1})
        self.assertEqual(report["pairing"]["unmatched_tasks"], ["two", "three", "four"])
        self.assertEqual(report["pairing"]["order_counts"], {"matches_plan": 1, "mismatches_plan": 1, "unknown": 2})
        self.assertEqual(report["arms"]["manual"]["started"], 4)
        self.assertEqual(report["arms"]["factory"]["started"], 3)

    def test_transports_opaque_revision_identity_without_oid_length_inference(self):
        plan_path = self.root / "study.json"
        plan = json.loads(plan_path.read_bytes())
        identities = ["f" * 52, "future-object:2aa98e", "legacy object identifier"]
        for task, revision in zip(plan["tasks"], identities, strict=True):
            task["base_revision"] = revision
        plan_path.write_text(json.dumps(plan), encoding="utf-8")
        self.assertEqual([row["base_revision"] for row in self.report()["tasks"]], identities)
        for invalid in (None, "", " leading", "embedded\u0000control", "\ud800", "a" * 257):
            with self.subTest(invalid=invalid):
                plan["tasks"][0]["base_revision"] = invalid
                plan_path.write_text(json.dumps(plan), encoding="utf-8")
                with self.assertRaisesRegex(ValueError, "invalid task assignment"):
                    self.report()

    def test_rejects_ambiguous_json_or_sidecar_bindings(self):
        self.outcome("one", "manual")
        (self.root / "one.manual.observations.json").write_text(
            '{"study_sha256":"' + self.pin + '","task":"one","arm":"manual","repairs":1,"repairs":0}',
            encoding="utf-8")
        row = self.run_row("one", "manual")
        self.assertEqual(row["observation_error"], "duplicate JSON key")
        self.assertIsNone(row["measurements"]["repairs"])
        self.assertEqual(row["acceptance"], "accepted_unverified")
        self.observations("one", "manual", repairs=True)
        self.assertEqual(self.run_row("one", "manual")["observation_error"], "invalid observation measurement")
        self.observations("two", "factory", input_tokens=1)
        self.assertIn("no validated start", self.run_row("two", "factory")["observation_error"])
        self.freeze("duplicate", "duplicate")
        with self.assertRaisesRegex(ValueError, "duplicate task"):
            self.report()

    def test_cli_prints_empty_study_results_and_rejects_unassigned_records(self):
        command = [sys.executable, str(SCRIPT), str(self.root), "--allow-unpinned-legacy"]
        result = subprocess.run(command, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout)["arms"]["manual"]["started"], 0)
        self.log("two", "manual")
        self.freeze("one")
        result = subprocess.run(command, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(json.loads(result.stdout)["unassigned_records"], 1)

    def test_historical_v2_read_only(self):
        manifest = self.root / "one.manifest.json"
        study = self.root / "study.json"
        task = json.loads(study.read_bytes())["tasks"][0]

        def freeze(**extra):
            manifest.write_text(json.dumps({"base_revision": task["base_revision"], **extra}))
            task["manifest_sha256"] = hash_bytes(manifest.read_bytes())
            study.write_text(json.dumps({"version": 2, "tasks": [task]}))
            return hash_bytes(study.read_bytes())

        pin = freeze()
        before = {p.name: p.read_bytes() for p in self.root.iterdir()}
        with self.assertRaises(REPORT["Invalid"]):
            REPORT["load_study"](self.root, pin)
        for args, expected in [([], "not_supplied"), (["--study-sha256", pin], "verified")]:
            result = subprocess.run([sys.executable, str(SCRIPT), str(self.root), "--historical-v2", *args],
                                    capture_output=True, check=True)
            report = json.loads(result.stdout)
            self.assertTrue(report["historical_v2"])
            self.assertEqual(report["study_pin"], expected)
            self.assertEqual(report["tasks"][0]["bundle_pin"], "unavailable")
            self.assertEqual(report["tasks"][0]["frozen_manifest"], "verified")
        self.assertEqual(before, {p.name: p.read_bytes() for p in self.root.iterdir()})
        with self.assertRaises(REPORT["Invalid"]):
            REPORT["build_report"](self.root, "0" * 64, historical_v2=True)
        manifest.write_text("{}")
        with self.assertRaises(REPORT["Invalid"]):
            REPORT["build_report"](self.root, pin, historical_v2=True)
        for value in [None, "bad"]:
            with self.assertRaises(REPORT["Invalid"]):
                REPORT["build_report"](self.root, freeze(base_bundle_sha256=value), historical_v2=True)
        pin = freeze(base_bundle_sha256="a" * 64)
        self.assertFalse(REPORT["build_report"](self.root, pin)["historical_v2"])
        with self.assertRaises(REPORT["Invalid"]):
            REPORT["build_report"](self.root, historical_v2=True)

    def test_cli_requires_pin_or_explicit_legacy_opt_in(self):
        command = [sys.executable, str(SCRIPT), str(self.root)]
        result = subprocess.run(command, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 1)
        self.assertIn("independently retained", result.stderr)
        pinned = subprocess.run(command + ["--study-sha256", self.pin],
                                capture_output=True, text=True, timeout=5)
        self.assertEqual(pinned.returncode, 0, pinned.stderr)
        report = json.loads(pinned.stdout)
        self.assertEqual(report["study_version"], 1)
        self.assertEqual(report["study_pin"], "legacy_file_digest_verified")


if __name__ == "__main__":
    unittest.main()
