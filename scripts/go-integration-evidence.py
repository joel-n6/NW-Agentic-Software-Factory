#!/usr/bin/env python3
"""Record Go integration events and render a short GitHub job summary."""

from collections import Counter
from html import escape
import json
import os
from pathlib import Path
import re
import subprocess
import sys


SUITES = {"temporal": "Temporal integration", "release-generation": "Installed release generation"}
OUTCOMES = ("fail", "skip", "pass")
MAX_DETAILS = 15
MAX_LOG_LINE = 16384
ANSI = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")
CONTROL = re.compile(r"[\x00-\x08\x0b-\x1f\x7f-\x9f]")
SOURCE = re.compile(r"\s*([A-Za-z0-9_.-]+\.go:[0-9]+):")
REVISION = re.compile(r"[0-9a-f]{1,256}")


def event_from_line(line):
    try:
        event = json.loads(line)
    except ValueError:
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


def record(directory, suite, args):
    with (directory / f"{suite}.jsonl").open("xb", buffering=0) as events:
        with subprocess.Popen(["go", "test", "-json", *args], stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT) as proc:
            for line in proc.stdout:
                events.write(line)
                event = event_from_line(line)
                output = event.get("Output") if event is not None else line.decode(errors="replace")
                if isinstance(output, str):
                    print_log(output)
            status = proc.wait()
    status = status if status >= 0 else 128 - status
    (directory / f"{suite}.exit").write_text(f"{status}\n", encoding="ascii")
    return status


def short_code(value):
    cleaned = re.sub(r"[^A-Za-z0-9_./(),:+ -]", "?", value[:128])
    return f"<code>{escape(cleaned)}</code>"


def read_suite(path):
    counts = Counter(dict.fromkeys(OUTCOMES, 0))
    locations = {}
    details = {"fail": [], "skip": []}
    unrecognized = 0
    release_test_reported = False
    with path.open("rb") as events:
        for line in events:
            event = event_from_line(line)
            if event is None:
                unrecognized += 1
                continue
            action = event.get("Action")
            package = event.get("Package")
            test = event.get("Test")
            if not isinstance(action, str) or not isinstance(package, str):
                unrecognized += 1
                continue
            if isinstance(test, str):
                key = (package, test)
                output = event.get("Output")
                if action == "output" and isinstance(output, str):
                    location = SOURCE.match(output)
                    if location is not None:
                        locations[key] = location[1]
                if action in OUTCOMES:
                    counts[action] += 1
                    if test == "TestInstalledReleaseGeneration":
                        release_test_reported = True
                    if action in details:
                        display = f"{short_code(test)} ({short_code(package.rsplit('/', 1)[-1])})"
                        if key in locations:
                            display += f" at {short_code(locations[key])}"
                        details[action].append(display)
                    locations.pop(key, None)
            elif action == "fail":
                details["fail"].append(f"Package failed ({short_code(package.rsplit('/', 1)[-1])})")
    return counts, details, unrecognized, release_test_reported


def summary(directory):
    blockers, skips, totals = [], [], []
    for suite, title in SUITES.items():
        events = directory / f"{suite}.jsonl"
        exit_file = directory / f"{suite}.exit"
        if not events.exists():
            blockers.append(f"{title} did not run.")
            continue
        counts, details, unrecognized, release_test_reported = read_suite(events)
        if not exit_file.exists():
            blockers.append(f"{title} has no recorded exit status. Counts may be incomplete.")
        else:
            status = exit_file.read_text(encoding="ascii").strip()
            if status != "0":
                blockers.append(f"{title} exited unsuccessfully ({short_code(status)}).")
        if unrecognized:
            blockers.append(f"{title} had {unrecognized} unrecognized event or log lines. Inspect the job for runner errors.")
        if not sum(counts.values()):
            blockers.append(f"{title} reported zero named test outcomes.")
        elif suite == "release-generation" and not release_test_reported:
            blockers.append(f"{title} did not report its selected test.")
        blockers.extend(details["fail"])
        skips.extend(details["skip"])
        totals.append(f"{title} — {counts['pass']} passed, {counts['fail']} failed, {counts['skip']} skipped.")

    print("### Go integration evidence")
    for label, value in (("Candidate", os.environ.get("PR_CANDIDATE", "")),
                         ("Integration checkout", read_checkout(directory))):
        print(f"\n{label} — {short_code(value) if REVISION.fullmatch(value) else 'unavailable'}")
    for title, entries in (("Failures and missing results", blockers), ("Skipped tests", skips),
                           ("Observed tests and subtests", totals)):
        if entries:
            print(f"\n**{title}**\n")
            for entry in entries[:MAX_DETAILS]:
                print(f"- {entry}")
            if len(entries) > MAX_DETAILS:
                print(f"- {len(entries) - MAX_DETAILS} more entries in the job log.")
    print("\nThe counts cover the two selected integration commands. Tests excluded by the selectors are outside these counts.")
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
    path = directory / "checkout"
    return path.read_text(encoding="ascii").strip() if path.is_file() else ""


if __name__ == "__main__":
    mode, directory, *args = sys.argv[1:]
    if mode == "record" and args and args[0] in SUITES:
        sys.exit(record(Path(directory), args[0], args[1:]))
    if mode == "summary" and not args:
        summary(Path(directory))
    else:
        sys.exit("use record DIRECTORY SUITE GO_TEST_ARGS or summary DIRECTORY")
