"""Reduce frozen manual/factory comparison records into a descriptive report."""

import argparse
from collections import Counter, defaultdict
from contextlib import contextmanager
from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import unicodedata


ARMS = ("manual", "factory")
OUTCOMES = ("accepted", "failed", "abandoned", "budget_exhausted", "unresolved")
MEASUREMENTS = ("billed_microusd", "estimated_microusd", "reserved_microusd",
                "dispatches", "repairs", "input_tokens", "output_tokens")
EVIDENCE = ("verification", "handoff")
SLUG = re.compile(r"[a-z0-9][a-z0-9-]{0,63}")
DIGEST = re.compile(r"[a-f0-9]{64}")
UTC = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,6})?Z")
MAX_LOG_BYTES = 1024 * 1024
MAX_RECORD_BYTES = 64 * 1024
MAX_EVENTS = 1024
GIT_OBJECT_FORMATS = ("sha1", "sha256")
GIT_ID_WIDTHS = {hashlib.new(name, usedforsecurity=False).digest_size * 2 for name in GIT_OBJECT_FORMATS}


class Invalid(ValueError):
    pass


def require(condition, message):
    if not condition:
        raise Invalid(message)


def matches(pattern, value):
    return isinstance(value, str) and pattern.fullmatch(value) is not None


def nonnegative(value):
    return type(value) is int and 0 <= value <= (1 << 63) - 1


def opaque_revision(value):
    return (isinstance(value, str) and bool(value) and value.strip() == value
            and not any(unicodedata.category(character) in ("Cc", "Cs") for character in value)
            and len(value.encode("utf-8")) <= 256)


def read_file(path, limit, *, directory_fd=None):
    """Read one bounded, regular file, rejecting a changing snapshot."""
    flags = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK
    with os.fdopen(os.open(path, flags, dir_fd=directory_fd), "rb") as source:
        before = os.fstat(source.fileno())
        require(stat.S_ISREG(before.st_mode) and before.st_size <= limit,
                "input is not a bounded regular file")
        data = source.read(limit + 1)
        after = os.fstat(source.fileno())
        require(len(data) == before.st_size == after.st_size
                and before.st_mtime_ns == after.st_mtime_ns
                and before.st_ctime_ns == after.st_ctime_ns,
                "input changed while reading")
        return data


def decode(data):
    def unique(pairs):
        value = dict(pairs)
        require(len(value) == len(pairs), "duplicate JSON key")
        return value

    def invalid_constant(_):
        raise Invalid("nonfinite JSON number")

    try:
        value = json.loads(data.decode("utf-8"), object_pairs_hook=unique,
                           parse_constant=invalid_constant)
    except (UnicodeError, json.JSONDecodeError, RecursionError, ValueError) as error:
        if isinstance(error, Invalid):
            raise
        raise Invalid("invalid UTF-8 JSON") from error
    require(isinstance(value, dict), "expected a JSON object")
    return value


@contextmanager
def open_study_directory(directory):
    path = Path(directory).resolve(strict=True)
    directory_fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        yield directory_fd
    finally:
        os.close(directory_fd)


def load_study(directory, expected_study_sha256=None, *, allow_unpinned_legacy=False):
    """Verify the retained study pin and return the digest and task table."""
    with open_study_directory(directory) as directory_fd:
        return load_study_at(directory_fd, expected_study_sha256, allow_unpinned_legacy=allow_unpinned_legacy)


def load_study_at(directory_fd, expected_study_sha256=None, *, allow_unpinned_legacy=False,
                  historical_v2=False):
    data = read_file("study.json", MAX_RECORD_BYTES, directory_fd=directory_fd)
    digest = hashlib.sha256(data).hexdigest()
    if expected_study_sha256 is not None:
        require(matches(DIGEST, expected_study_sha256), "study pin must be a SHA-256 digest")
        require(digest == expected_study_sha256, "study differs from the retained preregistration digest")
    plan = decode(data)
    require(plan.keys() == {"version", "tasks"} and type(plan["version"]) is int
            and plan["version"] in (1, 2) and isinstance(plan["tasks"], list) and plan["tasks"],
            "study must declare a nonempty supported task list")
    if historical_v2:
        require(plan["version"] == 2, "historical v2 reporting requires a version 2 study")
    require(expected_study_sha256 is not None or historical_v2 or (plan["version"] == 1 and allow_unpinned_legacy),
            "a study requires its independently retained --study-sha256; use --allow-unpinned-legacy only for historical records")
    by_id = {}
    for task in plan["tasks"]:
        validate_assignment(task)
        require(task["id"] not in by_id, "duplicate task assignment")
        if plan["version"] == 2:
            try:
                raw = read_file(task["id"] + ".manifest.json", MAX_RECORD_BYTES, directory_fd=directory_fd)
            except (OSError, Invalid) as err:
                raise Invalid(f"frozen task manifest unavailable for {task['id']}") from err
            pinned = validate_manifest_assignment(task, raw, historical_v2=historical_v2)
            if historical_v2:
                task = {**task, "bundle_pin": "present" if pinned else "unavailable"}
        by_id[task["id"]] = {**task, "frozen_manifest": "verified"} if plan["version"] == 2 else task
    if historical_v2:
        require(any(task["bundle_pin"] == "unavailable" for task in by_id.values()),
                "fully pinned manifests require normal reporting with --study-sha256")
    return digest, by_id


def validate_assignment(task):
    require(isinstance(task, dict)
            and task.keys() == {"id", "base_revision", "manifest_sha256", "first_arm"}
            and matches(SLUG, task["id"]) and opaque_revision(task["base_revision"])
            and matches(DIGEST, task["manifest_sha256"]) and task["first_arm"] in ARMS,
            "invalid task assignment")


def validate_manifest_assignment(task, raw, *, historical_v2=False):
    require(hashlib.sha256(raw).hexdigest() == task["manifest_sha256"],
            f"frozen task manifest differs for {task['id']}")
    manifest = decode(raw)
    require(manifest.get("base_revision") == task["base_revision"],
            f"Frozen manifest for {task['id']} must name the assigned base revision.")
    revision = task["base_revision"]
    require(len(revision) in GIT_ID_WIDTHS and re.fullmatch(r"[0-9a-f]+", revision),
            "A frozen study requires a full lowercase Git commit ID for the base.")
    require("planned_first_arm" not in manifest or manifest["planned_first_arm"] == task["first_arm"],
            f"Frozen manifest for {task['id']} must name the assigned first arm.")
    if historical_v2 and "base_bundle_sha256" not in manifest:
        return False
    require(matches(DIGEST, manifest.get("base_bundle_sha256")),
            f"Frozen manifest for {task['id']} must pin base_bundle_sha256.")
    return True


def timestamp(value):
    require(matches(UTC, value), "expected an explicit UTC timestamp")
    try:
        return datetime.fromisoformat(value[:-1] + "+00:00")
    except ValueError as error:
        raise Invalid("invalid UTC timestamp") from error


def person_time(intervals):
    total = 0
    for spans in intervals.values():
        previous_end = 0
        for start, end in sorted(spans):
            total += max(0, end - max(start, previous_end))
            previous_end = max(previous_end, end)
    return total


class Session:
    def __init__(self):
        self.header = None
        self.start = None
        self.terminal = None
        self.previous_utc = None
        self.utc_reliable = True
        self.previous_ns = 0
        self.active = {}
        self.closed = defaultdict(list)

    def read_header(self, record, binding):
        require(record.keys() == {"event", "version", *binding, "utc"}
                and record["event"] == "session" and type(record["version"]) is int
                and record["version"] == 1 and all(record[key] == value for key, value in binding.items()),
                "session header does not match the study assignment")
        self.previous_utc = timestamp(record["utc"])
        self.header = record

    def read_event(self, record):
        require(self.terminal is None, "session has data after a terminal event")
        kind = record.get("event")
        expected = {"event", "ns", "utc"}
        if kind in ("begin", "end"):
            expected.update(("actor", "activity"))
        elif kind == "finish":
            expected.update(("outcome", "effort"))
        require(record.keys() == expected, "unexpected event fields")
        elapsed = record["ns"]
        require(nonnegative(elapsed) and elapsed >= self.previous_ns, "invalid monotonic event time")
        when = timestamp(record["utc"])
        if kind == "start":
            require(self.start is None, "repeat start")
            self.start = record
        elif kind == "blocked":
            require(self.start is None, "cannot block a started run")
            self.terminal = record
        elif kind in ("begin", "end"):
            require(self.start is not None, "start the arm before recording effort")
            require(matches(SLUG, record["actor"]) and matches(SLUG, record["activity"]),
                    "use a lowercase actor and activity identifier")
            key = (record["actor"], record["activity"])
            if kind == "begin":
                require(key not in self.active, "human interval already active")
                self.active[key] = elapsed
            else:
                require(key in self.active, "human interval ended without a matching begin")
                self.closed[key[0]].append((self.active.pop(key), elapsed))
        elif kind == "finish":
            require(self.start is not None, "start the arm before recording an outcome")
            require(record["outcome"] in OUTCOMES and record["effort"] in ("complete", "unknown"),
                    "choose a valid outcome and complete or unknown effort")
            require(record["effort"] != "complete" or not self.active,
                    "end open intervals or finish with unknown effort")
            self.terminal = record
        else:
            raise Invalid("unknown session event")
        self.utc_reliable = self.utc_reliable and when >= self.previous_utc
        self.previous_utc, self.previous_ns = when, elapsed

    def report(self, integrity, error=None):
        terminal = self.terminal if integrity == "complete" else None
        finished = terminal is not None and terminal["event"] == "finish"
        started = True if self.start is not None else None if integrity in ("invalid", "truncated") else False
        if integrity == "invalid":
            state = "invalid"
        elif finished:
            state = "finished"
        elif terminal is not None:
            state = "blocked"
        else:
            state = "unfinished" if started or integrity == "truncated" else "unstarted"
        known_elapsed = self.previous_ns - self.start["ns"] if self.start else None
        known_person = person_time(self.closed) if self.start else None
        return {
            "state": state,
            "started": started,
            "log_integrity": integrity,
            "session_error": error,
            "utc_order_reliable": self.utc_reliable if self.header else None,
            "started_utc": self.start["utc"] if self.start else None,
            "terminal_utc": terminal["utc"] if terminal else None,
            "outcome": terminal["outcome"] if finished else "unfinished" if started and state == "unfinished" else None,
            "elapsed_ns": known_elapsed if finished else None,
            "elapsed_known_ns": known_elapsed,
            "person_ns": known_person if finished and terminal["effort"] == "complete" else None,
            "person_known_ns": known_person,
        }


def read_session(directory_fd, name, binding):
    session = Session()
    try:
        data = read_file(name, MAX_LOG_BYTES, directory_fd=directory_fd)
    except FileNotFoundError:
        return session.report("missing")
    except (OSError, Invalid):
        return session.report("invalid", "unable to read a stable, bounded session log")

    complete = data.endswith(b"\n")
    lines = data.split(b"\n")[:-1]
    try:
        require(len(lines) + (not complete) <= MAX_EVENTS, "session exceeds the event limit")
        for index, line in enumerate(lines):
            record = decode(line)
            if index == 0:
                session.read_header(record, binding)
            else:
                session.read_event(record)
        if not complete:
            require(session.terminal is None, "session has extra bytes after a terminal event")
            return session.report("truncated", "session lacks a complete final record")
    except Invalid as error:
        return session.report("invalid", str(error))
    return session.report("complete")


def read_observations(directory_fd, name, binding):
    try:
        data = read_file(name, MAX_RECORD_BYTES, directory_fd=directory_fd)
    except FileNotFoundError:
        return {}
    except OSError as error:
        raise Invalid("unable to read observations") from error
    observed = decode(data)
    require(observed.keys() <= {*binding, *MEASUREMENTS, *(name + "_sha256" for name in EVIDENCE)}
            and all(key in observed and observed[key] == value for key, value in binding.items()),
            "observations do not match the study assignment")
    require(all(observed.get(key) is None or nonnegative(observed[key]) for key in MEASUREMENTS),
            "invalid observation measurement")
    require(all(observed.get(name + "_sha256") is None or matches(DIGEST, observed[name + "_sha256"])
                for name in EVIDENCE), "invalid observation evidence digest")
    return observed


def check_evidence(directory_fd, name, digest):
    if digest is None:
        return "missing_digest"
    try:
        data = read_file(name, MAX_RECORD_BYTES, directory_fd=directory_fd)
    except FileNotFoundError:
        return "missing_file"
    except (OSError, Invalid):
        return "unreadable"
    if not data:
        return "empty_file"
    return "matched" if hashlib.sha256(data).hexdigest() == digest else "digest_mismatch"


def read_run(directory_fd, digest, task, arm):
    binding = {"study_sha256": digest, "task": task, "arm": arm}
    stem = f"{task}.{arm}"
    run = read_session(directory_fd, stem + ".jsonl", binding)
    run.update(arm=arm, observation_error=None)
    observed = {}
    try:
        observed = read_observations(directory_fd, stem + ".observations.json", binding)
        require(not observed or run["started"] is True, "observations have no validated start")
    except Invalid as error:
        observed = {}
        run["observation_error"] = str(error)
    run["measurements"] = {name: observed.get(name) for name in MEASUREMENTS}
    run["evidence"] = {}
    for name in EVIDENCE:
        sha256 = observed.get(name + "_sha256")
        run["evidence"][name] = {
            "sha256": sha256,
            "check": check_evidence(directory_fd, stem + "." + name, sha256) if run["outcome"] == "accepted" else None,
        }
    if run["outcome"] == "accepted":
        matched = all(item["check"] == "matched" for item in run["evidence"].values())
        run["acceptance"] = "evidence_matched" if matched else "accepted_unverified"
    else:
        run["acceptance"] = None
    return run


def summary(runs):
    started = [run for run in runs if run["started"] is True]
    uncertain = sum(run["started"] is None for run in runs)
    accepted = sum(run["acceptance"] == "evidence_matched" for run in started)
    outcomes = Counter(run["outcome"] or "invalid" for run in started)
    metrics = {}
    for name in ("elapsed_ns", "person_ns", *MEASUREMENTS):
        values = [
            (run[name], run[name.removesuffix("_ns") + "_known_ns"])
            if name in ("elapsed_ns", "person_ns") else (run["measurements"][name], run["measurements"][name])
            for run in started
        ]
        known = sum(portion for _, portion in values if portion is not None)
        unknown = sum(value is None for value, _ in values)
        total = known if values and not unknown and not uncertain else None
        per_accepted = total / accepted if total is not None and accepted else None
        metric = metrics[name] = {
            "total": total,
            "known_portion": known,
            "unknown_started_runs": unknown,
            "per_accepted": per_accepted,
        }
        if name == "elapsed_ns":
            metric["per_accepted_seconds"] = per_accepted / 1_000_000_000 if per_accepted is not None else None
        elif name == "person_ns":
            metric["per_accepted_minutes"] = per_accepted / 60_000_000_000 if per_accepted is not None else None
    return {
        "assigned": len(runs),
        "started": len(started),
        "unknown_start": uncertain,
        "unstarted": sum(run["state"] == "unstarted" for run in runs),
        "blocked": sum(run["state"] == "blocked" for run in runs),
        "outcomes": {outcome: outcomes[outcome] for outcome in (*OUTCOMES, "unfinished", "invalid")},
        "verified_accepted": accepted,
        "accepted_unverified": outcomes["accepted"] - accepted,
        "accepted_per_started": accepted / len(started) if started and not uncertain else None,
        "metrics": metrics,
    }


def pairing_status(arms):
    runs = arms.values()
    if any(run["state"] == "invalid" or run["observation_error"] is not None for run in runs):
        return "invalid"
    if any(run["state"] != "finished" for run in runs):
        return "incomplete"
    if any(run["acceptance"] == "accepted_unverified" for run in runs):
        return "unconfirmed_acceptance"
    return "both_terminal"


def build_report(directory, expected_study_sha256=None, *, allow_unpinned_legacy=False, historical_v2=False):
    with open_study_directory(directory) as directory_fd:
        return build_report_at(directory_fd, expected_study_sha256, allow_unpinned_legacy=allow_unpinned_legacy,
                                   historical_v2=historical_v2)


def build_report_at(directory_fd, expected_study_sha256, *, allow_unpinned_legacy, historical_v2=False):
    digest, tasks = load_study_at(directory_fd, expected_study_sha256, allow_unpinned_legacy=allow_unpinned_legacy,
                                   historical_v2=historical_v2)
    assigned = {arm: [] for arm in ARMS}
    rows = []
    for task, definition in tasks.items():
        arms = {arm: read_run(directory_fd, digest, task, arm) for arm in ARMS}
        for arm, run in arms.items():
            assigned[arm].append(run)
        starts = {arm: timestamp(run["started_utc"]) for arm, run in arms.items()
                  if run["started_utc"] and run["utc_order_reliable"]}
        first = min(starts, key=starts.get) if len(starts) == 2 and len(set(starts.values())) == 2 else None
        rows.append({**definition, "observed_first_arm": first,
                     "observed_order_matches_plan": first == definition["first_arm"] if first else None,
                     "pairing_status": pairing_status(arms), "arms": arms})
    suffixes = tuple(f".{arm}.{ext}" for arm in ARMS for ext in ("jsonl", "observations.json", *EVIDENCE))
    expected = {task + suffix for task in tasks for suffix in suffixes}
    unassigned = sum(name not in expected and name.endswith(suffixes) for name in os.listdir(directory_fd))
    invalid = sum(
        run["log_integrity"] == "invalid" or run["observation_error"] is not None
        for runs in assigned.values() for run in runs
    )
    pairs = Counter(row["pairing_status"] for row in rows)
    order = Counter(row["observed_order_matches_plan"] for row in rows)
    study_version = 2 if all(task.get("frozen_manifest") == "verified" for task in tasks.values()) else 1
    study_pin = "not_supplied"
    if expected_study_sha256 is not None:
        study_pin = "verified" if study_version == 2 else "legacy_file_digest_verified"
    return {"version": 1, "study_version": study_version, "study_sha256": digest, "tasks": rows,
            "study_pin": study_pin,
            "historical_v2": historical_v2,
            "evidence_check": "local_digest_matching_only",
            "order_basis": "recorded UTC start times when both are distinguishable and neither clock moved backward",
            "pairing": {
                "basis": "Terminal outcomes and acceptance receipts. Researchers assess equivalent work conditions independently.",
                "task_counts": {name: pairs[name] for name in ("both_terminal", "incomplete", "invalid", "unconfirmed_acceptance")},
                "unmatched_tasks": [row["id"] for row in rows if row["pairing_status"] != "both_terminal"],
                "order_counts": {"matches_plan": order[True], "mismatches_plan": order[False], "unknown": order[None]},
            },
            "unassigned_records": unassigned, "invalid_runs": invalid,
            "arms": {arm: summary(runs) for arm, runs in assigned.items()}}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("study_dir", type=Path)
    parser.add_argument("--study-sha256", help="Preregistration digest retained outside the study directory")
    parser.add_argument("--allow-unpinned-legacy", action="store_true",
                        help="Read a historical version 1 study without a retained digest")
    parser.add_argument("--historical-v2", action="store_true",
                        help="Report earlier v2 manifests missing bundle pins, with reduced assurance")
    args = parser.parse_args()
    try:
        report = build_report(args.study_dir, args.study_sha256,
                              allow_unpinned_legacy=args.allow_unpinned_legacy, historical_v2=args.historical_v2)
    except (OSError, Invalid) as error:
        parser.exit(1, f"cannot report study: {error}\n")
    print(json.dumps(report, indent=2, sort_keys=True))
    return int(bool(report["invalid_runs"] or report["unassigned_records"]))


if __name__ == "__main__":
    raise SystemExit(main())
