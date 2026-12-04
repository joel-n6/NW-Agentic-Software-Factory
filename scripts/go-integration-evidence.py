#!/usr/bin/env python3
"""Record Go integration events and render a short GitHub job summary."""

from collections import Counter
from functools import partial
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile


SUITES = {
    "temporal": "Temporal integration",
    "draft-repair-restore": "Cold draft repair restore",
    "release-generation": "Installed release generation",
}
SELECTED_TESTS = {
    "draft-repair-restore": "TestColdDraftRepairRestore",
    "release-generation": "TestInstalledReleaseGeneration",
}
OUTCOMES = ("fail", "skip", "pass")
MAX_DETAILS = 15
MAX_LOG_LINE = 16384
MAX_EVENT_LINE = 1 << 20
MAX_EVIDENCE_BYTES = 16 << 20
ANSI = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")
CONTROL = re.compile(r"[\x00-\x08\x0b-\x1f\x7f-\x9f]")
SOURCE = re.compile(r"\s*([A-Za-z0-9_.-]+\.go:[0-9]+):")
REVISION = re.compile(r"[0-9a-f]{1,256}")
EXIT_STATUS = re.compile(r"([0-9]{1,3}) (complete|incomplete|unavailable)\n")
# isprintable() handles format and unassigned characters. These ranges cover
# the other default-ignorable code points and Unicode variation selectors.
DEFAULT_IGNORABLE_MARKS = re.compile(
    r"[\u034f\u115f\u1160\u17b4\u17b5\u180b-\u180d\u180f\u2065\u3164"
    r"\ufe00-\ufe0f\uffa0\ufff0-\ufff8\U000e0000-\U000e0fff]"
)


def event_from_line(line):
    try:
        event = json.loads(line)
    except (ValueError, RecursionError):
        return None
    return event if isinstance(event, dict) else None


def print_log(output):
    # Raw events are kept in the local scratch file. Preserve readable job
    # logs while keeping test output from becoming runner commands.
    cleaned = CONTROL.sub("", ANSI.sub("", output)).replace("##[", "## [").replace("::", ": :")
    for line in cleaned.splitlines(keepends=True):
        if len(line) > MAX_LOG_LINE:
            line = line[:MAX_LOG_LINE] + " [line shortened]\n"
        print("| " + line, end="" if line.endswith("\n") else "\n", flush=True)


def begin(directory):
    try:
        if any(item.name != "checkout" for item in directory.iterdir()):
            sys.exit("integration evidence requires a fresh directory for each invocation")
        with (directory / "recording").open("xb"):
            pass
    except OSError as err:
        sys.exit(f"cannot reserve the integration evidence directory: {err}")


def record(directory, suite, args):
    events = None
    incomplete = False
    exit_file = directory / f"{suite}.exit"
    try:
        exit_file.unlink(missing_ok=True)
    except OSError as err:
        print(f"Cannot remove an earlier integration evidence status: {err}", file=sys.stderr)
    try:
        events = (directory / f"{suite}.jsonl").open("xb", buffering=0)
    except OSError as err:
        print(f"Cannot open the integration evidence file: {err}", file=sys.stderr)
        incomplete = True

    remaining = MAX_EVIDENCE_BYTES
    discard_remainder = False
    try:
        with subprocess.Popen(["go", "test", "-json", *args], stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT) as proc:
            for line in iter(partial(proc.stdout.readline, MAX_EVENT_LINE + 1), b""):
                terminated = line.endswith(b"\n")
                if discard_remainder:
                    discard_remainder = not terminated
                    continue
                if len(line) > MAX_EVENT_LINE:
                    discard_remainder = not terminated
                    incomplete = True
                    print("| [test event exceeded the log line limit]", flush=True)
                    continue
                if not incomplete:
                    if len(line) > remaining:
                        incomplete = True
                    else:
                        try:
                            incomplete = events.write(line) != len(line)
                        except OSError as err:
                            print(f"Cannot retain more integration evidence: {err}", file=sys.stderr)
                            incomplete = True
                        remaining -= len(line)
                event = event_from_line(line)
                output = event.get("Output") if event is not None else line.decode(errors="replace")
                if isinstance(output, str):
                    print_log(output)
            status = proc.wait()
    finally:
        if events is not None:
            try:
                events.close()
            except OSError as err:
                print(f"Cannot close the integration evidence file: {err}", file=sys.stderr)
                incomplete = True

    status = status if status >= 0 else 128 - status
    if incomplete:
        print("| [integration evidence is incomplete; inspect the job log]", flush=True)
    state = "unavailable" if events is None else ("incomplete" if incomplete else "complete")
    publish_status(exit_file, status, state)
    return status


def publish_status(path, status, state):
    temporary = None
    try:
        with tempfile.NamedTemporaryFile(
                mode="w", encoding="ascii", dir=path.parent, delete=False) as output:
            temporary = Path(output.name)
            output.write(f"{status} {state}\n")
        temporary.replace(path)
    except OSError as err:
        print(f"Cannot save the integration evidence status: {err}", file=sys.stderr)
        if temporary is not None:
            try:
                temporary.unlink(missing_ok=True)
            except OSError:
                pass


def short_code(value):
    chars = []
    for char in value[:128]:
        if char == "\\":
            chars.append("\\\\")
        elif not char.isprintable() or DEFAULT_IGNORABLE_MARKS.fullmatch(char):
            chars.append(f"\\u{{{ord(char):X}}}")
        else:
            chars.append(char)
    if len(value) > 128:
        digest = sha256(value.encode("utf-8", errors="surrogatepass")).hexdigest()[:12]
        chars.append(f"… [{digest}]")
    literal = "".join(chars)
    fence = "`" * (1 + max((len(run) for run in re.findall(r"`+", literal)), default=0))
    if literal.startswith(("`", " ")) or literal.endswith(("`", " ")):
        literal = f" {literal} "
    return f"{fence}{literal}{fence}"


def open_evidence(path, maximum):
    if not stat.S_ISREG(path.lstat().st_mode):
        raise OSError("integration evidence is not a regular file")
    flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
    evidence = os.fdopen(os.open(path, flags), "rb")
    try:
        info = os.fstat(evidence.fileno())
        if not stat.S_ISREG(info.st_mode) or info.st_size > maximum:
            raise OSError("integration evidence exceeds its file bounds")
        return evidence
    except OSError:
        evidence.close()
        raise


def read_metadata(path, maximum):
    with open_evidence(path, maximum) as evidence:
        raw = evidence.read(maximum + 1)
    if len(raw) > maximum:
        raise OSError("integration metadata exceeds its file bounds")
    return raw.decode("ascii", errors="replace")


def read_suite(path, selected_test):
    counts = Counter(dict.fromkeys(OUTCOMES, 0))
    locations = {}
    started = {}
    packages = set()
    missing = Counter()
    details = {"fail": [], "skip": []}
    build_failures = {}
    unrecognized = 0
    selected_test_reported = False
    remaining = MAX_EVIDENCE_BYTES
    with open_evidence(path, MAX_EVIDENCE_BYTES) as events:
        while line := events.readline(min(remaining, MAX_EVENT_LINE) + 1):
            if len(line) > MAX_EVENT_LINE or len(line) > remaining:
                raise OSError("integration event exceeds its stream bounds")
            remaining -= len(line)
            event = event_from_line(line)
            if event is None:
                unrecognized += 1
                continue
            action = event.get("Action")
            if action in ("build-output", "build-fail") and isinstance(event.get("ImportPath"), str):
                if action == "build-fail":
                    build_failures[event["ImportPath"]] = None
                continue
            package = event.get("Package")
            test = event.get("Test")
            if not isinstance(action, str) or not isinstance(package, str):
                unrecognized += 1
                continue
            if isinstance(test, str):
                key = (package, test)
                if action == "run":
                    started[key] = None
                output = event.get("Output")
                if action == "output" and event.get("OutputType") == "error" and isinstance(output, str):
                    location = SOURCE.match(output)
                    if location is not None:
                        locations[key] = location[1]
                if action in OUTCOMES:
                    if key in started:
                        del started[key]
                    else:
                        missing["test_without_start"] += 1
                    counts[action] += 1
                    if test == selected_test:
                        selected_test_reported = True
                    if action in details:
                        display = f"{short_code(test)} ({short_code(package.rsplit('/', 1)[-1])})"
                        if key in locations:
                            display += f" at {short_code(locations[key])}"
                        details[action].append(display)
                    locations.pop(key, None)
            elif action == "start":
                packages.add(package)
            elif action in OUTCOMES:
                if package in packages:
                    packages.remove(package)
                elif package not in build_failures:
                    missing["package_without_start"] += 1
                if action == "fail":
                    details["fail"].append(f"Package failed ({short_code(package.rsplit('/', 1)[-1])})")
    for key in started:
        package, test = key
        display = f"No result for {short_code(test)} ({short_code(package.rsplit('/', 1)[-1])})"
        if key in locations:
            display += f" at {short_code(locations[key])}"
        details["fail"].append(display)
    missing["test_without_result"] = len(started)
    missing["package_without_result"] = len(packages)
    return counts, details, build_failures, unrecognized, selected_test_reported, missing


def summary(directory):
    blockers, builds, failures, skips, totals = [], [], [], [], []
    try:
        current_recording = read_metadata(directory / "recording", 0) == ""
    except OSError:
        current_recording = False
    for suite, title in SUITES.items():
        events = directory / f"{suite}.jsonl"
        exit_file = directory / f"{suite}.exit"
        try:
            recorded = EXIT_STATUS.fullmatch(read_metadata(exit_file, 64))
        except OSError:
            recorded = None
            blockers.append(f"{title} execution could not be confirmed from the retained status. Inspect the job log.")
        else:
            if recorded is None:
                blockers.append(f"{title} execution could not be confirmed from the invalid exit status. Inspect the job log.")
        if recorded is None:
            if not current_recording:
                continue
        else:
            status, state = recorded.groups()
            if status != "0":
                blockers.append(f"{title} exited unsuccessfully ({short_code(status)}).")
            if state == "unavailable":
                blockers.append(f"{title} has no event stream for this recording. Inspect the job log.")
                continue
            if state == "incomplete":
                blockers.append(f"{title} has incomplete retained output. Inspect the job log.")
        selected_test = SELECTED_TESTS.get(suite)
        try:
            counts, details, build_failures, unrecognized, selected_test_reported, missing = read_suite(events, selected_test)
        except FileNotFoundError:
            if recorded is not None:
                blockers.append(f"{title} has no readable event stream for this recording. Inspect the job log.")
            continue
        except OSError:
            blockers.append(f"{title} has no readable event stream for this recording. Inspect the job log.")
            continue
        for key, description in (
                ("test_without_result", "started {count} tests or subtests without a recorded outcome."),
                ("package_without_result", "started {count} packages without a recorded outcome."),
                ("test_without_start", "reported {count} test outcomes without a recorded start."),
                ("package_without_start", "reported {count} package outcomes without a recorded start.")):
            if missing[key]:
                blockers.append(f"{title} {description.format(count=missing[key])}")
        if unrecognized:
            blockers.append(f"{title} had {unrecognized} unrecognized event or log lines. Inspect the job for runner errors.")
        if not sum(counts.values()):
            blockers.append(f"{title} reported zero named test outcomes.")
        elif selected_test and not selected_test_reported:
            blockers.append(f"{title} did not report its selected test.")
        for dependency in build_failures:
            builds.append(f"{title} could not build {short_code(dependency)}.")
        failures.extend(details["fail"])
        skips.extend(details["skip"])
        totals.append(f"{title} — {counts['pass']} passed, {counts['fail']} failed, {counts['skip']} skipped.")

    print("### Go integration evidence")
    for label, value in (("Candidate", os.environ.get("PR_CANDIDATE", "")),
                         ("Integration checkout", read_checkout(directory))):
        print(f"\n{label} — {short_code(value) if REVISION.fullmatch(value) else 'unavailable'}")
    for title, fixed, entries in (("Failures and missing results", blockers, builds + failures),
                                  ("Skipped tests", [], skips), ("Observed tests and subtests", [], totals)):
        if fixed or entries:
            print(f"\n**{title}**\n")
            for entry in fixed + entries[:MAX_DETAILS]:
                print(f"- {entry}")
            if len(entries) > MAX_DETAILS:
                print(f"- {len(entries) - MAX_DETAILS} more entries in the job log.")
    print("\nThe counts cover the selected integration commands. Tests excluded by the selectors are outside these counts.")
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    run = os.environ.get("GITHUB_RUN_ID", "")
    attempt = os.environ.get("GITHUB_RUN_ATTEMPT", "")
    server = os.environ.get("GITHUB_SERVER_URL", "")
    if (re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo) and run.isdecimal()
            and attempt.isdecimal() and re.fullmatch(r"https://[A-Za-z0-9.-]+", server)):
        run_url = f"{server}/{repo}/actions/runs/{run}"
        job = os.environ.get("CI_CHECK_RUN_ID", "")
        if re.fullmatch(r"[1-9][0-9]*", job):
            print(f"\n[Full job log and skip reasons]({run_url}/job/{job})"
                  f" · [All jobs in attempt {attempt}]({run_url}/attempts/{attempt})")
        else:
            print(f"\n[Full CI details and skip reasons]({run_url}/attempts/{attempt})")


def read_checkout(directory):
    try:
        return read_metadata(directory / "checkout", 257).strip()
    except OSError:
        return ""


if __name__ == "__main__":
    mode, directory, *args = sys.argv[1:]
    if mode == "begin" and not args:
        begin(Path(directory))
    elif mode == "record" and args and args[0] in SUITES:
        sys.exit(record(Path(directory), args[0], args[1:]))
    elif mode == "summary" and not args:
        summary(Path(directory))
    else:
        sys.exit("use begin DIRECTORY, record DIRECTORY SUITE GO_TEST_ARGS, or summary DIRECTORY")
