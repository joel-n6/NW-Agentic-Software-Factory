"""Regression checks for drift that would make the public plan misleading."""

import importlib.util
import json
import re
import shutil
import tempfile
import unittest
from pathlib import Path


SOURCE = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location("check_docs", SOURCE / "scripts/check_docs.py")
checker = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(checker)


class DocumentationChecks(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        shutil.copytree(SOURCE / "docs", self.root / "docs")
        self.original_root, self.original_docs = checker.ROOT, checker.DOCS
        checker.ROOT, checker.DOCS = self.root, self.root / "docs"
        self.addCleanup(self.restore_paths)

    def restore_paths(self):
        checker.ROOT, checker.DOCS = self.original_root, self.original_docs

    def change_backlog(self, change):
        path = checker.DOCS / "backlog.json"
        data = json.loads(path.read_text())
        change(data)
        path.write_text(json.dumps(data))

    def test_checked_in_backlog_and_adrs_pass(self):
        checker.check_backlog()
        checker.check_adrs()

    def test_published_issue_keys_remain_in_the_backlog(self):
        # The plan and backlog once agreed because both omitted F32–F38.
        # Preserve the published keys without constraining future numbering.
        data = json.loads((checker.DOCS / "backlog.json").read_text())
        published = {f"F{n:02d}" for n in range(1, 55)}
        self.assertEqual(published.difference(issue["key"] for issue in data["issues"]), set())

    def test_migrated_issue_references(self):
        # Issue numbers were reused after migration. Closed history stayed
        # in the archive, while transferred work received new numbers.
        data = json.loads((checker.DOCS / "backlog.json").read_text())
        links = {i["key"]: i.get("githubIssue") for i in data["issues"]}
        repo = data["project"]["repository"]
        active = {"F09": 4, "F12": 7, "F23": 5, "F27": 6, "F30": 3}
        archived = {"F01": 6, "F02": 7, "F03": 12, "F04": 11, "F05": 20,
                    "F06": 13, "F08": 23, "F11": 43, "F18": 40, "F21": 17,
                    "F22": 28, "F26": 47}
        for source, records in [(repo, active), (repo + "-sha256", archived)]:
            for key, number in records.items():
                self.assertEqual(links[key], f"{source}/issues/{number}", key)

    def test_feature_links_match_backlog(self):
        data = json.loads((checker.DOCS / "backlog.json").read_text())
        links = {issue["key"]: issue.get("githubIssue") for issue in data["issues"]}
        repo = re.escape(data["project"]["repository"])
        feature = re.compile(r"\[(F\d\d)\b[^\]]*\]\((" + repo + r"(?:-sha256)?/issues/\d+)(?:#[^)]*)?\)")
        for path in checker.DOCS.rglob("*.md"):
            for key, url in feature.findall(path.read_text()):
                self.assertEqual(links.get(key), url, f"{path.name} references {key}")

    def test_operator_and_verification_issue_links_match_plan(self):
        data = json.loads((checker.DOCS / "backlog.json").read_text())
        plan = (checker.DOCS / "implementation-plan.md").read_text().splitlines()
        for issue in data["issues"]:
            key = issue["key"]
            if 32 <= int(key[1:]) <= 54:
                row, = (line for line in plan if line.startswith(f"- **{key} —"))
                self.assertIn(f"({issue['githubIssue']})", row, key)

    def test_cycle_is_rejected(self):
        self.change_backlog(lambda data: data["issues"][0]["dependsOn"].append("F02"))
        with self.assertRaisesRegex(ValueError, "cycle"):
            checker.check_backlog()

    def test_unknown_dependency_is_rejected(self):
        self.change_backlog(lambda data: data["issues"][0]["dependsOn"].append("F999"))
        with self.assertRaisesRegex(ValueError, "unknown issue"):
            checker.check_backlog()

    def test_unusable_prerequisite_alternatives_are_rejected(self):
        for choices, error in [
            (["F22"], "invalid prerequisite alternatives"),
            (["F22", "F22"], "invalid prerequisite alternatives"),
            (["F22", "F02"], "invalid prerequisite alternatives"),
            (["F22", "F999"], "unknown issue"),
            (["F22", "F11"], "cycle"),
            (["F22", "F07"], "outside its milestone prerequisites"),
        ]:
            with self.subTest(choices=choices):
                self.change_backlog(lambda data: next(
                    issue for issue in data["issues"] if issue["key"] == "F11"
                ).update(requiresOneOf=choices))
                with self.assertRaisesRegex(ValueError, error):
                    checker.check_backlog()

    def test_phase_drift_is_rejected(self):
        self.change_backlog(lambda data: data["milestones"][0]["issueKeys"].reverse())
        with self.assertRaisesRegex(ValueError, "different issues"):
            checker.check_backlog()

    def test_erased_acceptance_is_rejected(self):
        self.change_backlog(lambda data: data["issues"][1].update(acceptance=[]))
        with self.assertRaisesRegex(ValueError, "nonempty acceptance"):
            checker.check_backlog()

    def test_invalid_priority_is_rejected(self):
        self.change_backlog(lambda data: data["issues"][0].update(priority="urgent-ish"))
        with self.assertRaisesRegex(ValueError, "invalid priority"):
            checker.check_backlog()

    def test_import_description_drift_is_rejected(self):
        self.change_backlog(lambda data: data["issues"][1].update(description="Unrelated work"))
        with self.assertRaisesRegex(ValueError, "import description differs"):
            checker.check_backlog()

    def test_missing_milestone_acceptance_is_rejected(self):
        self.change_backlog(lambda data: data["milestones"][0].pop("acceptance"))
        with self.assertRaisesRegex(ValueError, "nonempty acceptance"):
            checker.check_backlog()

    def test_plan_acceptance_drift_is_rejected(self):
        path = checker.DOCS / "implementation-plan.md"
        path.write_text(path.read_text().replace("**Accept:** A clean clone", "**Accept:** A changed clone"))
        with self.assertRaisesRegex(ValueError, "acceptance differ"):
            checker.check_backlog()

    def test_unindexed_adr_is_rejected(self):
        path = checker.DOCS / "adr/0006-apache-2-license.md"
        path.unlink()
        with self.assertRaisesRegex(ValueError, "ADR index"):
            checker.check_adrs()

    def test_adr_status_drift_is_rejected(self):
        path = checker.DOCS / "adr/0002-durable-orchestration.md"
        content = path.read_text()
        current = next(line for line in content.splitlines() if line.startswith("Status: "))
        changed = "Status: Proposed" if current == "Status: Accepted" else "Status: Accepted"
        self.assertNotEqual(current, changed)
        path.write_text(content.replace(current, changed, 1))
        with self.assertRaisesRegex(ValueError, "ADR index"):
            checker.check_adrs()

    def test_missing_decision_context_is_rejected(self):
        path = checker.DOCS / "adr/0002-durable-orchestration.md"
        path.write_text(path.read_text().replace("## Alternatives", "## Other"))
        with self.assertRaisesRegex(ValueError, "missing section"):
            checker.check_adrs()

    def test_local_links_ignore_fenced_examples(self):
        shutil.rmtree(checker.DOCS)
        checker.DOCS.mkdir()
        (self.root / "README.md").write_text("```md\n[example](missing.md)\n```\n[real](broken.md)\n")
        errors = []
        checker.check_links(errors)
        self.assertEqual(len(errors), 1)
        self.assertIn("broken.md", errors[0])


if __name__ == "__main__":
    unittest.main()
