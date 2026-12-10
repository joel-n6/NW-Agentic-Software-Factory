import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import textwrap
import unittest


ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "check-github-draft-workflow.py"
TEMPLATE = ROOT / "examples" / "github-draft-fixture" / "factory-fixture.yml"
WORKFLOW = Path(".github/workflows/factory-fixture.yml")


def git(repository, *args):
    return subprocess.check_output(["git", "-C", str(repository), "-c", "core.hooksPath=/dev/null",
                                    "-c", "commit.gpgsign=false", "-c", "user.name=Fixture", "-c",
                                    "user.email=fixture@example.invalid", *args]).strip().decode("ascii")


def commit(repository):
    git(repository, "add", "-A")
    git(repository, "commit", "-qm", "Fixture revision")
    return git(repository, "rev-parse", "HEAD")


def repository(root, object_format):
    source = root / f"source-{object_format}"
    source.mkdir()
    git(source, "init", "-q", "-b", "main", "--template=", "--object-format=" + object_format)
    target = source / WORKFLOW
    target.parent.mkdir(parents=True)
    target.write_bytes(TEMPLATE.read_bytes())
    return source, commit(source)


def inspect(repository, base, head):
    return subprocess.run([sys.executable, "-I", str(SCRIPT), "--repository", str(repository),
                           "--base", base, "--head", head], capture_output=True, text=True)


class GitHubDraftWorkflowTest(unittest.TestCase):
    def test_event_signal_preserves_large_github_ids(self):
        script = textwrap.dedent(TEMPLATE.read_text().split("        run: |\n", 1)[1])
        script = script.replace("${{ github.event.action }}", "opened")
        environment = dict(os.environ, GITHUB_EVENT_NAME="pull_request",
                           GITHUB_RUN_ID="9007199254740993", GITHUB_RUN_ATTEMPT="2",
                           GITHUB_REPOSITORY_ID="9007199254740995",
                           GITHUB_REF="refs/pull/77/merge")
        result = subprocess.run(["bash", "-e", "-c", script], env=environment,
                                capture_output=True, text=True, check=True)
        self.assertIn("event=pull_request action=opened", result.stdout)
        self.assertIn("run=9007199254740993 attempt=2", result.stdout)
        self.assertIn("repository=9007199254740995 ref=refs/pull/77/merge", result.stdout)

    def test_reviewed_profile_in_two_sealed_repositories(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            for object_format in ("sha1", "sha256"):
                with self.subTest(object_format=object_format):
                    source, base = repository(root, object_format)
                    (source / "change.txt").write_text("Reviewed candidate content\n")
                    head = commit(source)
                    # An unstaged workflow is irrelevant to the committed objects.
                    (source / WORKFLOW).write_text("uncommitted replacement\n")
                    bundle = root / f"{object_format}.bundle"
                    objects = root / f"objects-{object_format}"
                    git(source, "bundle", "create", "--version=3", str(bundle), "HEAD")
                    git(root, "clone", "--quiet", "--bare", "--", str(bundle), str(objects))
                    checked = inspect(objects, base, head)
                    self.assertEqual(0, checked.returncode, checked.stderr)
                    result = json.loads(checked.stdout)
                    self.assertEqual("fixture_workflow_bytes_match", result["state"])
                    self.assertEqual({"commit": base, "tree": git(source, "rev-parse", base + "^{tree}")}, result["base"])
                    self.assertEqual({"commit": head, "tree": git(source, "rev-parse", head + "^{tree}")}, result["head"])
                    self.assertEqual(hashlib.sha256(TEMPLATE.read_bytes()).hexdigest(), result["workflow_sha256"])
                    self.assertEqual(str(WORKFLOW), result["workflow_path"])

    def test_refuses_workflow_changes_and_unreviewed_shapes(self):
        mutations = {
            "self-hosted runner": lambda data: data.replace(b"ubuntu-24.04", b"self-hosted"),
            "write token": lambda data: data.replace(b"permissions: {}", b"permissions: write-all"),
            "secret reference": lambda data: data + b"        env:\n          KEY: ${{ secrets.FIXTURE }}\n",
            "candidate checkout": lambda data: data + b"      - uses: actions/checkout@main\n",
            "different event": lambda data: data.replace(b"pull_request:", b"pull_request_target:"),
            "required check renamed": lambda data: data.replace(b"Factory fixture draft", b"Other check"),
            "trigger action removed": lambda data: data.replace(b"${{ github.event.action }}", b"missing-action"),
        }
        for name, mutate in mutations.items():
            with self.subTest(name=name), tempfile.TemporaryDirectory() as temp:
                source, base = repository(Path(temp), "sha1")
                file = source / WORKFLOW
                file.write_bytes(mutate(file.read_bytes()))
                head = commit(source)
                checked = inspect(source, base, head)
                self.assertEqual(1, checked.returncode)
                self.assertIn("head tree: fixture workflow differs", checked.stderr)

    def test_refuses_added_removed_relocated_or_executable_workflows(self):
        for variant in ("added", "removed", "alias", "symlink", "executable"):
            with self.subTest(variant=variant), tempfile.TemporaryDirectory() as temp:
                source, base = repository(Path(temp), "sha1")
                file = source / WORKFLOW
                if variant == "added":
                    (file.parent / "other.yaml").write_text("name: Other workflow\n")
                elif variant == "removed":
                    file.unlink()
                elif variant == "alias":
                    blob = git(source, "rev-parse", "HEAD:" + str(WORKFLOW))
                    git(source, "-c", "core.ignoreCase=false", "update-index", "--add", "--cacheinfo",
                        f"100644,{blob},.GitHub/workflows/extra.yml")
                elif variant == "symlink":
                    file.unlink()
                    file.symlink_to("../../change.txt")
                elif variant == "executable":
                    file.chmod(0o755)
                if variant == "alias":
                    git(source, "commit", "-qm", "Add ambiguous workflow directory")
                    head = git(source, "rev-parse", "HEAD")
                else:
                    head = commit(source)
                self.assertEqual(1, inspect(source, base, head).returncode)

    def test_refuses_unsafe_base_backfilled_by_head_and_unrelated_revisions(self):
        with tempfile.TemporaryDirectory() as temp:
            source, safe = repository(Path(temp), "sha1")
            file = source / WORKFLOW
            file.write_text("invalid workflow bytes\n")
            unsafe = commit(source)
            file.write_bytes(TEMPLATE.read_bytes())
            restored = commit(source)
            self.assertIn("base tree: fixture workflow differs", inspect(source, unsafe, restored).stderr)
            for base, head in ((restored, safe), (safe, safe), (safe[:9], restored), ("main", restored)):
                with self.subTest(base=base, head=head):
                    self.assertEqual(1, inspect(source, base, head).returncode)


if __name__ == "__main__":
    unittest.main()
