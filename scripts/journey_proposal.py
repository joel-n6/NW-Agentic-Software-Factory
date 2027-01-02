"""Bounded #156 proposal and independent replay. No Git or publication access."""
import ast
import hashlib
import io
import os
import re
from pathlib import Path
import runpy
import tarfile
import textwrap

HERE = Path(__file__).resolve().parent
ONCE = runpy.run_path(str(HERE / "subscription-once.py"))
WORKER = ONCE["WORKER"]
QUEUE = ONCE["QUEUE"]
TARGET = "tests/test_review_journey.py"
CHECKER = "scripts/check-review-journey.py"
MAP = "docs/review-journey.json"
PINS = {
    TARGET: "00edeb18439a5adc23ad7ed51be4d25127956cd7e2c23256cffab9c9a74d8763",
    CHECKER: "5d71920f4423d719377b060db56c180fe75622d4e92adc13128e85d4bf06594b",
    MAP: "41f1a80a127092f87bf2f93c7bd1908be380d3b19170d26591ba0f4f8eb5395d",
}
CRITERIA = "975a3027bce28a493c4b147dbd1699045ed772afc51e5827ec7e8fa775b75feb"
GUARD = b" or len(set(cases)) != len(cases)"
METHOD = "test_duplicate_journey_case"
PREFIX = f'''
    def {METHOD}(self):
        cases = MAP["positive"] + MAP["negative"]
        events = [dict(Package=CHECK["PACKAGE"], Test=name, Action="pass") for name in cases]
        verify = CHECK["verify"]
'''.encode()


def digest(data):
    return hashlib.sha256(data).hexdigest()


def sources(root):
    files = {name: WORKER["read_regular"](root / name, 16384) for name in PINS}
    if {name: digest(data) for name, data in files.items()} != PINS:
        raise ValueError("journey fixture changed")
    return files


def render(before, body):
    """Only allow assertions over the provided lists. Never evaluate model output here."""
    if digest(before) != PINS[TARGET] or not 0 < len(body) <= 1024 or not body.isascii():
        raise ValueError("invalid journey proposal")
    try:
        tree = ast.parse(body)
    except (SyntaxError, RecursionError) as exc:
        raise ValueError("invalid Python body") from exc
    nodes = list(ast.walk(tree))
    if len(nodes) > 100:
        raise ValueError("oversized assertion")
    for node in nodes:
        if isinstance(node, ast.Name):
            valid = node.id in {"cases", "events", "verify", "self", "ValueError"}
        elif isinstance(node, ast.Constant):
            valid = type(node.value) is int and 0 <= node.value <= 32
        elif isinstance(node, ast.Attribute):
            valid = isinstance(node.value, ast.Name) and node.value.id == "self" and node.attr == "assertRaises"
        elif isinstance(node, ast.Call):
            valid = isinstance(node.func, ast.Attribute) or (
                isinstance(node.func, ast.Name) and node.func.id == "verify")
        else:
            valid = isinstance(node, (ast.Module, ast.Expr, ast.With, ast.withitem, ast.Load,
                                      ast.List, ast.Subscript, ast.Slice, ast.BinOp, ast.Add,
                                      ast.UnaryOp, ast.USub))
        if not valid:
            raise ValueError("unsupported assertion")
    if not any(ast.unparse(stmt) == "verify(cases, events)" for stmt in tree.body):
        raise ValueError("missing control")
    canonical = ast.unparse(tree)
    if len(canonical) > 1024:
        raise ValueError("oversized canonical proposal")
    return before + PREFIX + textwrap.indent(canonical, " " * 8).encode() + b"\n"


def _generate(issue, before, *, guard):
    if digest(issue) != CRITERIA or digest(before) != PINS[TARGET] or guard() <= 0:
        raise ValueError("unapproved journey inputs")
    prompt = f"""Write a Python unittest method body for this public issue:
{issue.decode()}
Scope: the interrupted-publication map. A stale map that repeats an existing case
must raise ValueError even with one passing event per distinct case. Also exercise
the valid unique map by calling verify(cases, events) as a standalone statement. Use the following existing setup:
{PREFIX.decode()}
Return only the statements after the setup, without indentation or fences.
Use only verify, self.assertRaises, ValueError, cases, events, list literals,
integer indices, slices and list addition. No assignments or imports."""
    body = WORKER["completion"](prompt, guard=guard)
    if guard() <= 0:
        raise ValueError("expired proposal")
    return render(before, body)


def run_case(files, *, mutation, guard):
    data = io.BytesIO()
    with tarfile.open(fileobj=data, mode="w") as archive:
        for name in PINS:
            content = files[name]
            if mutation and name == CHECKER:
                if content.count(GUARD) != 1:
                    raise ValueError("mutation unavailable")
                content = content.replace(GUARD, b"")
            info = tarfile.TarInfo(name)
            info.size = len(content)
            archive.addfile(info, io.BytesIO(content))
    command = [QUEUE["DOCKER"], "run", "--platform=linux/amd64", "--rm", "--pull=never",
               "--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
               "--user=65534:65534", "--pids-limit=32", "--memory=256m", "--cpus=1",
               "--tmpfs=/tmp:rw,noexec,nosuid,size=32m", "-i", WORKER["IMAGE"], "sh", "-ec",
               "cd /tmp && tar xf - && cd tests && timeout 15 python -B -m unittest "
               "test_review_journey.ReviewJourneyTest." + METHOD]
    result = WORKER["bounded"](command, payload=data.getvalue(), timeout=45, guard=guard)
    err = result.stderr
    if not result.stdout and err.count(b"Ran 1 test in ") == 1:
        if result.returncode == 0 and err.endswith(b"\nOK\n"):
            return True
        if (result.returncode == 1 and err.endswith(b"FAILED (failures=1)\n")
                and b"AssertionError: ValueError not raised" in err):
            return False
    raise ValueError("inconclusive journey replay")


def replay(root, candidate, *, guard):
    """Reconstruct the only permitted diff from a restored candidate before replay."""
    files = sources(root)
    prefix = files[TARGET] + PREFIX
    if not candidate.startswith(prefix) or len(candidate) > len(prefix) + 2048:
        raise ValueError("unexpected candidate")
    body = textwrap.dedent(candidate[len(prefix):].decode("ascii"))
    if render(files[TARGET], body) != candidate:
        raise ValueError("noncanonical candidate")
    files[TARGET] = candidate
    if not run_case(files, mutation=False, guard=guard):
        raise ValueError("original checker must pass")
    if run_case(files, mutation=True, guard=guard):
        raise ValueError("test missed the duplicate map regression")
    if guard() <= 0:
        raise ValueError("expired journey replay")
    return {"file": TARGET, "sha256": digest(candidate), "original": "pass",
            "duplicate_guard_removed": "assertion_failed", "image": WORKER["IMAGE"]}


def attempt(job, root, issue, *, enrollment, guard):
    """Run inside the signed-in worker after controller admission.

    The caller owns grant, session and base validation through guard. The local
    claim prevents a second generation in this job, even after a lost response.
    The returned bytes still require independent acceptance of the published tree.
    """
    if (job.resolve() != job or not job.is_dir() or job.stat().st_uid != os.getuid()
            or job.stat().st_mode & 0o077 or job.is_relative_to(root.resolve())
            or not re.fullmatch("[0-9a-f]{64}", enrollment) or digest(issue) != CRITERIA):
        raise ValueError("invalid journey job")
    before = sources(root)[TARGET]
    if any(os.path.lexists(job / name) for name in ("claimed.json", "candidate.json", "result.json")):
        raise ValueError("journey job consumed")
    if guard() <= 0 or not QUEUE["ready"](WORKER, guard=guard) or guard() <= 0:
        raise ValueError("journey worker unavailable")
    claim = ONCE["record"](job / "claimed.json", {
        "enrollment": enrollment, "criteria": CRITERIA, "inputs": PINS, "model": WORKER["MODEL"],
        "billing": "chatgpt-subscription", "started": ONCE["timestamp"](),
    })
    try:
        candidate = _generate(issue, before, guard=guard)
        receipt = ONCE["record"](job / "candidate.json", {
            "claim": claim, "file": TARGET, "content": candidate.decode("ascii"),
        })
        report = replay(root, candidate, guard=guard)
        if guard() <= 0:
            raise ValueError("expired before handoff")
    except BaseException as error:
        ONCE["record"](job / "result.json", {
            "claim": claim, "state": "held", "reason": type(error).__name__, "finished": ONCE["timestamp"](),
        })
        raise
    ONCE["record"](job / "result.json", {
        "claim": claim, "candidate": receipt, "state": "verified_local_proposal",
        "replay": report, "finished": ONCE["timestamp"](),
    })
    return candidate
