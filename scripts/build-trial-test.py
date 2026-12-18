"""Local test builder. No GitHub credentials, publication or merge authority."""
import argparse
import ast
import hashlib
import http.client
import io
import json
from pathlib import Path
import subprocess
import tarfile
import textwrap
import time

MODEL = "qwen3:4b-instruct-2507-q4_K_M"
DIGEST = "0edcdef34593eac1aa2be9c7d06c432dcf81945adca5eca2f27662c18f168ba0"
IMAGE = "python@sha256:d1f53c761efb83cc3c238a8ee02e85384c7482f2b282fcbc817e5a38e3d55cd7"
TARGET = "tests/test_delivery_fixture_object_format.py"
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


def local(path, payload=None):
    conn = http.client.HTTPConnection("127.0.0.1", 11434, timeout=90)
    try:
        conn.request("GET" if payload is None else "POST", path,
                     None if payload is None else json.dumps(payload).encode(),
                     {"Content-Type": "application/json"})
        response = conn.getresponse()
        data = response.read(65537)
        if response.status != 200 or len(data) > 65536:
            raise ValueError("local inference unavailable")
        return json.loads(data)
    finally:
        conn.close()


def check_model():
    if [m["digest"] for m in local("/api/tags")["models"] if m["name"] == MODEL] != [DIGEST]:
        raise ValueError("local model pin mismatch")


def generate(issue, before, feedback=""):
    check_model()
    prompt = f"""Python unittest coding exercise. Complete the method body, using only statements.
Environment:
- save(flag, label) persists True (enabled) or False (disabled) and a string label.
- attempt(case) asserts success. It is an error to use it if the flag differs from the first success.
- expect_refusal(case) asserts the delivery is rejected due to a different flag. Do not also call attempt on that input.
- Both functions read the most recently saved configuration. A refused case remains next in line.
- evidence() reads a dictionary of filenames to bytes, including 'plan.json'.
- launch.call_count counts successful calls. self.assertEqual is the assertion API.
- Ordered cases: cold-a, warm-a, cold-b, warm-b.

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
    answer = local("/api/generate", {
        "model": MODEL, "stream": False, "prompt": prompt,
        "options": {"temperature": 0.25 if feedback else 0, "num_predict": 1024, "num_ctx": 4096},
    })
    check_model()
    if answer["model"] != MODEL or answer["done"] is not True or answer["done_reason"] != "stop":
        raise ValueError("incomplete local inference")
    response = answer["response"]
    if response.count("```") == 2 and "```python" in response:
        response = response.split("```python")[1].split("```")[0].strip()
    return render(before, response)


def sandbox(root, proposal, mutation):
    """Copy a fixed set of public inputs into a fresh, networkless guest."""
    runner = "scripts/check-alpha-repeatability.py"
    paths = [runner, "scripts/check-supervised-gateway.py", "scripts/check-delivery-fixture.py",
             "scripts/check-model-gateway.py", "scripts/check-native-profile-fixture.py",
             "scripts/build-distribution.py", "scripts/build-distribution-sbom.py", "scripts/check_installed_pair.py"]
    paths += ["internal/adapters/lima/native.py", "tests/test_alpha_repeatability.py", TARGET]
    archive = io.BytesIO()
    with tarfile.open(fileobj=archive, mode="w") as tar:
        for name in paths:
            path = root / name
            if path.resolve() != path or not path.is_file():
                raise ValueError("expected regular source file")
            data = proposal if name == TARGET else path.read_bytes()
            if name == runner and mutation:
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
    result = subprocess.run(command, input=archive.getvalue(), capture_output=True, timeout=45)
    if result.returncode == 0 and result.stderr.endswith(b"\nOK\n") and b"Ran 1 test in " in result.stderr:
        return True
    if (result.returncode == 1 and b"Ran 1 test in " in result.stderr
            and (result.stderr.endswith(b"FAILED (failures=1)\n")
                 or (not mutation and result.stderr.endswith(b"FAILED (errors=1)\n")))):
        return False
    raise ValueError("sandbox or test error")


def verify(root, proposal):
    if not sandbox(root, proposal, None):
        return "The test failed on the unchanged runner. Check when you save the changed flag and retry refused cases."
    # Observe the actual sequence separately from the assertions in the test.
    # The extra instrumentation lives only in the disposable verifier copy.
    anchor = b"            self.assertEqual(run(args), 0)"
    if proposal.count(anchor) != 1:
        raise ValueError("unexpected fixture")
    traced = proposal.replace(anchor, b"""            saved = json.loads(config.read_text())
            event = (case, saved["include_git_sha256_trials"], saved["label"])
            events.append(event)
            self.assertEqual(run(args), 0)""").replace(
        b"        def attempt(case):", b"        events = []\n        def attempt(case):")
    traced += b"""
        self.assertEqual(len(events), 4)
        first, refused, resumed, unrelated = events[:4]
        self.assertEqual([event[0] for event in events], ["cold-a", "warm-a", "warm-a", "cold-b"])
        self.assertEqual(first[2], refused[2])
        self.assertIs(first[1], False)
        self.assertIs(refused[1], True)
        self.assertEqual(refused[0], resumed[0])
        self.assertIs(resumed[1], False)
        self.assertEqual(first[2], resumed[2])
        self.assertIs(unrelated[1], False)
        self.assertNotEqual(resumed[2], unrelated[2])
        self.assertEqual(launch.call_count, len(events) - 1)
"""
    if not sandbox(root, traced, None):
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
        if sandbox(root, proposal, mutation):
            return "The test missed a regression. Compare launch counts and every evidence byte before and after refusal."
    return ""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def build(issue, before, scope, criteria, output):
    if (not 0 < len(issue) <= 4096 or sha(issue) != criteria
            or scope["file"] != TARGET or scope["preimage_sha256"] != sha(before)):
        raise ValueError("issue or preimage changed")
    start = time.monotonic()
    root = Path(__file__).resolve().parents[1]
    if (root / TARGET).read_bytes() != before:
        raise ValueError("verification checkout differs")
    output.mkdir(mode=0o700)
    (output / "request.json").write_text(json.dumps({
        "criteria": criteria, "scope_sha256": sha(json.dumps(scope, sort_keys=True).encode()),
        "builder_sha256": sha(Path(__file__).read_bytes()), "image": IMAGE, "model_digest": DIGEST,
    }))
    feedback = ""
    for attempt in (1, 2):
        try:
            proposal = generate(issue.decode(), before, feedback)
        except (ValueError, SyntaxError) as exc:
            if not isinstance(exc, SyntaxError) and not str(exc).startswith(("unsupported", "invalid test body", "unexpected exception")):
                raise
            feedback = "Use only calls to the documented helpers, simple variable assignments and exception assertions."
            (output / f"attempt-{attempt}.json").write_text(json.dumps({"outcome": "invalid syntax"}))
            continue
        (output / f"attempt-{attempt}.txt").write_bytes(proposal)
        reason = verify(root, proposal)
        (output / f"attempt-{attempt}.json").write_text(json.dumps({
            "proposal_sha256": sha(proposal), "outcome": reason or "passed",
        }))
        if not reason:
            break
        feedback = "Correct this previous attempt:\n" + proposal[len(before) + len(FIXTURE):].decode() + "\n" + reason
    else:
        raise ValueError("verification failed twice")
    (output / "builder.json").write_text(json.dumps({
        "model": MODEL, "digest": DIGEST, "criteria": criteria, "base": scope["base_revision"],
        "proposal_sha256": sha(proposal), "elapsed_seconds": time.monotonic() - start,
        "api_cost_usd": 0, "attempts": attempt,
    }))
    (output / "proposal.txt").write_bytes(proposal)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("issue", "before", "scope", "output"):
        parser.add_argument("--" + name, required=True, type=Path)
    parser.add_argument("--criteria", required=True)
    args = parser.parse_args()
    build(args.issue.read_bytes(), args.before.read_bytes(), json.loads(args.scope.read_bytes()),
          args.criteria, args.output)
