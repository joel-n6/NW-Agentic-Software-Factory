"""Local test builder. No GitHub credentials, publication or merge authority."""
import argparse
import ast
import hashlib
import inspect
import io
import json
import os
from pathlib import Path
import runpy
import subprocess
import tarfile
import tempfile
import textwrap
import time

LIMITS = runpy.run_path(str(Path(__file__).with_name("trial_limits.py")))
bounded = LIMITS["bounded"]
read_regular = LIMITS["read_regular"]
MODEL = "gpt-6.3-astra"
CODEX = Path("/opt/homebrew/bin/codex")
DIGEST = "6d04966587a2a8e4673cb93d1e2ea42c750b272b30abfa03c69e70a32012dd53"
PROFILE = Path.home() / "Library/Application Support/NW Agentic Software Factory/codex-test-builder"
AUTH = ("-c", 'cli_auth_credentials_store="keyring"', "-c", 'forced_login_method="chatgpt"')
DISABLED = ("shell_tool", "unified_exec", "apps", "plugins", "hooks", "computer_use",
            "image_generation", "multi_agent")
IMAGE = "python@sha256:d1f53c761efb83cc3c238a8ee02e85384c7482f2b282fcbc817e5a38e3d55cd7"
TARGET = "tests/test_delivery_fixture_object_format.py"
# The approved public brief must never use either unmetered fixture entry point.
ISSUE_40 = "67d5466437b5f7f5eb0d99b018b6c1617575dbaba350df036413e9d5706fb8a1"
FIXTURE = '''

class SavedSettingsSeriesTest(unittest.TestCase):
    def test_saved_preference_between_attempts(self):
        from contextlib import redirect_stdout
        import json
        from unittest.mock import Mock, patch

        module = runpy.run_path(str(ROOT / "tests/test_alpha_repeatability.py"))
        fixture = module["RepeatabilityTest"]()
        self.addCleanup(fixture.doCleanups)
        fixture.setUp()
        run = module["CHECK"]["run"]
        args = fixture.args
        directory = fixture.root / "settings"
        directory.mkdir(mode=0o700)
        cli = fixture.root / "factory"
        args.settings = (cli, directory)
        config = directory / "config.json"

        def show(command, **kwargs):
            self.assertEqual(command, [str(cli), "settings", "show", "--settings", str(directory)])
            return subprocess.CompletedProcess(command, 0, json.dumps({"config": json.loads(config.read_text())}))

        def evidence():
            return {p.name: p.read_bytes() for p in args.results.iterdir()}

        def save(enabled, label="default"):
            config.write_text(json.dumps({"include_git_sha256_trials": enabled, "label": label}))

        def attempt(case):
            args.case = case
            self.assertEqual(run(args), 0)

        def expect_refusal(case):
            with self.assertRaisesRegex(ValueError, "trial inputs changed"):
                attempt(case)

        launch = Mock(return_value=subprocess.CompletedProcess([], 0, json.dumps(fixture.receipt), b""))
        with patch.dict(run.__globals__, run_fixture=launch), patch("subprocess.run", show), redirect_stdout(StringIO()):
'''


def render(before, body):
    if not isinstance(body, str) or not body.isascii() or not 1 <= len(body) <= 1800:
        raise ValueError("invalid test body")
    body = textwrap.dedent(body).strip()
    if body.startswith("```python\n") and body.endswith("```"):
        body = body[10:-3].strip()
    if not before.endswith(b"\n") or b"SavedSettingsSeriesTest" in before:
        raise ValueError("unexpected target")
    # Syntax checking does not make a proposal safe. Never import or run it here.
    tree = ast.parse(body)
    allowed = {"expect_refusal", "attempt", "save", "evidence", "launch.call_count", "self.assertEqual", "self.assertRaisesRegex"}
    for node in ast.walk(tree):
        if not isinstance(node, (ast.Module, ast.Expr, ast.Assign, ast.With, ast.withitem, ast.Call,
                                 ast.Attribute, ast.Name, ast.Load, ast.Store, ast.Constant, ast.Subscript)):
            raise ValueError("unsupported syntax")
        if isinstance(node, ast.Attribute) and (not isinstance(node.ctx, ast.Load) or ast.unparse(node) not in allowed):
            raise ValueError("unsupported attribute")
        if isinstance(node, ast.Call) and ast.unparse(node.func) not in allowed:
            raise ValueError("unsupported call")
        if isinstance(node, ast.Name) and (node.id.startswith("_") or
                isinstance(node.ctx, ast.Store) and node.id in allowed | {"launch", "self", "ValueError"}):
            raise ValueError("unsupported binding")
        if isinstance(node, ast.Subscript) and not isinstance(node.ctx, ast.Load):
            raise ValueError("unsupported write")
        if isinstance(node, ast.With):
            for item in node.items:
                call = item.context_expr
                if (item.optional_vars or not isinstance(call, ast.Call)
                        or ast.unparse(call.func) != "self.assertRaisesRegex"
                        or [ast.unparse(arg) for arg in call.args] != ["ValueError", "'trial inputs changed'"]):
                    raise ValueError("unexpected exception assertion")
    body = ast.unparse(tree)
    proposal = before + (FIXTURE + textwrap.indent(body, " " * 12) + "\n").encode()
    if len(proposal) > 8192:
        raise ValueError("proposal too large")
    return proposal


def subscription_environment():
    if (PROFILE.resolve() != PROFILE or not PROFILE.is_dir() or PROFILE.stat().st_uid != os.getuid()
            or PROFILE.stat().st_mode & 0o077 or os.path.lexists(PROFILE / "auth.json")
            or os.path.lexists(PROFILE / "config.toml")):
        raise ValueError("private factory Codex profile required")
    with CODEX.open("rb") as binary:
        if hashlib.file_digest(binary, "sha256").hexdigest() != DIGEST:
            raise ValueError("Codex binary pin mismatch")
    return {"HOME": str(Path.home()), "CODEX_HOME": str(PROFILE), "PATH": "/usr/bin:/bin"}


def check_subscription(*, guard=None):
    env = subscription_environment()
    status = bounded([str(CODEX), *AUTH, "login", "status"], cwd=PROFILE, env=env, timeout=15, guard=guard)
    if status.returncode or (status.stdout + status.stderr).strip() != b"Logged in using ChatGPT":
        raise ValueError("ChatGPT Keychain sign-in required")
    return env


def completion(prompt, *, guard=None):
    env = check_subscription(guard=guard)
    opts = [item for feature in DISABLED for item in ("--disable", feature)]
    with tempfile.TemporaryDirectory() as scratch:
        command = [str(CODEX), *AUTH, *opts, "-c", 'web_search="disabled"', "-a", "never",
                   "exec", "--ignore-user-config", "--ignore-rules", "--ephemeral", "--skip-git-repo-check",
                   "--sandbox", "read-only", "--model", MODEL, "--color", "never", "-"]
        result = bounded(command, env=env, cwd=scratch, payload=prompt.encode(), timeout=180, guard=guard)
    if result.returncode or not 0 < len(result.stdout) <= 8192:
        raise ValueError("subscription completion unavailable")
    check_subscription(guard=guard)
    return result.stdout.decode().strip()


def generate(issue, before, feedback="", *, guard=None):
    prompt = f"""Python unittest coding exercise. Complete the method body, using only statements.
Environment:
- save(flag, label) persists True (enabled) or False (disabled) and a string label.
- attempt(case) asserts success. It is an error to use it if the flag differs from the first success.
- expect_refusal(case) asserts the delivery is rejected due to a different flag. Do not also call attempt on that input.
- Both functions read the most recently saved configuration. A refused case remains next in line.
- evidence() reads a dictionary of filenames to bytes, including 'plan.json'.
- launch.call_count counts successful calls. self.assertEqual is the assertion API.
- Start with cold-a disabled. Change only the flag for refusal of warm-a, then restore the original
  flag and label and retry warm-a. Change only the label for cold-b. Optionally finish with warm-b
  while still disabled. No further attempts.

Example for a DIFFERENT task: verify the first two deliveries with an unchanged flag and compare the plan:
save(False, "example")
attempt("cold-a")
plan = evidence()["plan.json"]
attempt("warm-a")
self.assertEqual(launch.call_count, 2)
self.assertEqual(evidence()["plan.json"], plan)

Write only the code for the following task. No imports, definitions or markdown. Take a copy of evidence using assignment before comparing it. Every change requires a call to save. Use positional arguments.
{issue}
{feedback}"""
    response = completion(prompt, guard=guard)
    if response.count("```") == 2 and "```python" in response:
        response = response.split("```python")[1].split("```")[0].strip()
    return render(before, response)


RUNNER = "scripts/check-alpha-repeatability.py"
SOURCES = (RUNNER, "scripts/check-supervised-gateway.py", "scripts/check-delivery-fixture.py",
           "scripts/check-model-gateway.py", "scripts/check-native-profile-fixture.py",
           "scripts/build-distribution.py", "scripts/build-distribution-sbom.py", "scripts/check_installed_pair.py",
           "internal/adapters/lima/native.py", "tests/test_alpha_repeatability.py", TARGET)


ROOT = Path(__file__).resolve().parents[1]


def verify_base(scope):
    # Only the reviewed, detached public checkout may supply the verifier.
    def git(*args):
        result = bounded(["/usr/bin/git", "-C", str(ROOT), *args], timeout=10, limit=1048576)
        result.check_returncode()
        return result.stdout

    head = git("rev-parse", "--verify", "HEAD").decode().strip()
    if head != scope["base_revision"]:
        raise ValueError("stale builder checkout")
    for name in (*SOURCES, "scripts/trial_limits.py", "scripts/build-trial-test.py",
                 "scripts/subscription-queue.py", "scripts/subscription-once.py"):
        path = ROOT / name
        if path.resolve() != path or git("show", head + ":" + name) != read_regular(path, 1048576):
            raise ValueError("checkout inputs changed")


def sandbox(root, proposal, mutation, *, guard=None):
    """Copy a fixed set of public inputs into a fresh, networkless guest."""
    archive = io.BytesIO()
    with tarfile.open(fileobj=archive, mode="w") as tar:
        for name in SOURCES:
            path = root / name
            if path.resolve() != path or not path.is_file():
                raise ValueError("expected regular source file")
            data = proposal if name == TARGET else read_regular(path, 1048576)
            if name == RUNNER and mutation:
                old, new = mutation
                if data.count(old) != 1:
                    raise ValueError("mutation no longer applies")
                data = data.replace(old, new)
            info = tarfile.TarInfo(name)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    command = ["docker", "run", "--platform=linux/amd64", "--rm", "--pull=never", "--network=none", "--read-only",
               "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=65534:65534",
               "--pids-limit=32", "--memory=256m", "--cpus=1", "--tmpfs=/tmp:rw,noexec,nosuid,size=32m",
               "-i", IMAGE, "sh", "-ec",
               "cd /tmp && tar xf - && cd tests && timeout 15 python -B -m unittest "
               "test_delivery_fixture_object_format.SavedSettingsSeriesTest"]
    result = bounded(command, payload=archive.getvalue(), timeout=45, guard=guard)
    if result.returncode == 0 and result.stderr.endswith(b"\nOK\n") and b"Ran 1 test in " in result.stderr:
        return True
    if (result.returncode == 1 and b"Ran 1 test in " in result.stderr
            and (result.stderr.endswith(b"FAILED (failures=1)\n")
                 or (not mutation and result.stderr.endswith(b"FAILED (errors=1)\n")))):
        return False
    raise ValueError("sandbox or test error")


def _assert_series(self, events, launches):
    """Shared by offline tests and the disposable trace, never by the proposal."""
    self.assertIn(len(events), (4, 5))
    first, refused, resumed, unrelated = events[:4]
    self.assertEqual([event[0] for event in events[:4]], ["cold-a", "warm-a", "warm-a", "cold-b"])
    self.assertEqual(first[2], refused[2])
    self.assertIs(first[1], False)
    self.assertIs(refused[1], True)
    self.assertEqual(refused[0], resumed[0])
    self.assertIs(resumed[1], False)
    self.assertEqual(first[2], resumed[2])
    self.assertIs(unrelated[1], False)
    self.assertNotEqual(resumed[2], unrelated[2])
    if len(events) == 5:
        self.assertEqual(events[4][0], "warm-b")
        self.assertIs(events[4][1], False)
    self.assertEqual(launches, len(events) - 1)


def verify(root, proposal, *, guard=None):
    if not sandbox(root, proposal, None, guard=guard):
        return "The test failed on the unchanged runner. Check when you save the changed flag and retry refused cases."
    # Observe the actual sequence separately from the assertions in the test.
    # The extra instrumentation lives only in the disposable verifier copy.
    anchor = b"            self.assertEqual(run(args), 0)"
    if proposal.count(anchor) != 1:
        raise ValueError("unexpected fixture")
    traced = proposal.replace(anchor, b"""            saved = json.loads(config.read_text())
            event = (case, saved["include_git_sha256_trials"], saved["label"])
            _events.append(event)
            self.assertEqual(run(args), 0)""").replace(
        b"        def attempt(case):", b"        _events = []\n        def attempt(case):")
    traced += b"\n        _assert_series(self, _events, launch.call_count)\n"
    traced += b"\n" + inspect.getsource(_assert_series).encode()
    if not sandbox(root, traced, None, guard=guard):
        return "Exercise refusal, retry of the same case with the initial settings, then another case with a new label."
    mutations = [
        (b"trial_preference(args.settings) if args.settings else args.include_sha256", b"False"),
        (b'raise ValueError("trial inputs changed")', b'run_fixture([]); raise ValueError("trial inputs changed")'),
        (b'raise ValueError("trial inputs changed")',
         b'(root / "consumed").touch(); raise ValueError("trial inputs changed")'),
        (b'raise ValueError("trial inputs changed")',
         b'(root / "plan.json").write_bytes(b"{}"); raise ValueError("trial inputs changed")'),
    ]
    for mutation in mutations:
        if sandbox(root, proposal, mutation, guard=guard):
            return "The test missed a regression. Compare launch counts and every evidence byte before and after refusal."
    return ""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def build(issue, before, scope, criteria, output, *, guard=None):
    if (not 0 < len(issue) <= 4096 or sha(issue) != criteria
            or scope["file"] != TARGET or scope["preimage_sha256"] != sha(before)):
        raise ValueError("issue or preimage changed")
    if criteria == ISSUE_40 and (guard is None or guard() is None):
        raise ValueError("issue 40 requires a time-bounded single-run enrollment")
    start = time.monotonic()
    verify_base(scope)
    if read_regular(ROOT / TARGET, 8192) != before:
        raise ValueError("verification checkout differs")
    output.mkdir(mode=0o700)
    (output / "request.json").write_text(json.dumps({
        "criteria": criteria, "scope_sha256": sha(json.dumps(scope, sort_keys=True).encode()),
        "builder_sha256": sha(Path(__file__).read_bytes()), "image": IMAGE, "codex_sha256": DIGEST, "auth": "chatgpt-keyring",
    }))
    feedback = ""
    for attempt in (1, 2):
        verify_base(scope)
        if guard:
            guard()
        try:
            proposal = generate(issue.decode(), before, feedback, guard=guard)
        except (ValueError, SyntaxError) as exc:
            if not isinstance(exc, SyntaxError) and not str(exc).startswith(("unsupported", "invalid test body", "unexpected exception")):
                raise
            feedback = "Use only calls to the documented helpers, simple variable assignments and exception assertions."
            (output / f"attempt-{attempt}.json").write_text(json.dumps({"outcome": "invalid syntax"}))
            continue
        (output / f"attempt-{attempt}.txt").write_bytes(proposal)
        verify_base(scope)
        reason = verify(ROOT, proposal, guard=guard)
        (output / f"attempt-{attempt}.json").write_text(json.dumps({
            "proposal_sha256": sha(proposal), "outcome": reason or "passed",
        }))
        if not reason:
            break
        feedback = "Correct this previous attempt:\n" + proposal[len(before) + len(FIXTURE):].decode() + "\n" + reason
    else:
        raise ValueError("verification failed twice")
    verify_base(scope)
    if guard:
        guard()
    (output / "builder.json").write_text(json.dumps({
        "model": MODEL, "codex_sha256": DIGEST, "criteria": criteria, "base": scope["base_revision"],
        "proposal_sha256": sha(proposal), "elapsed_seconds": time.monotonic() - start,
        "billing": "chatgpt-subscription", "credit_usage": "unknown", "attempts": attempt,
    }))
    (output / "proposal.txt").write_bytes(proposal)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("issue", "before", "scope", "output"):
        parser.add_argument("--" + name, required=True, type=Path)
    parser.add_argument("--criteria", required=True)
    args = parser.parse_args()
    build(read_regular(args.issue, 4096), read_regular(args.before, 8192), json.loads(read_regular(args.scope, 16384)),
          args.criteria, args.output)
