"""Record one prospective comparison arm without running or observing an agent."""

import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import runpy
import stat
import subprocess
import sys
import threading
import time


# Load only the adjacent research script, including under Python -I.
REPORT = runpy.run_path(str(Path(__file__).resolve().with_name("comparison_report.py")))
ARMS = REPORT["ARMS"]
MAX_EVENTS = REPORT["MAX_EVENTS"]
SLUG = REPORT["SLUG"]
Session = REPORT["Session"]
load_study = REPORT["load_study"]
MAX_COMMAND_BYTES = 256
MAX_GIT_OUTPUT_BYTES = 8 * 1024 * 1024
TERMINAL = ("blocked", "finish")


def run_git_bounded(command, env):
    """Capture Git output with a per-stream memory limit and a deadline."""
    process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env)
    output = [bytearray(), bytearray()]
    oversized = threading.Event()
    errors = []

    def collect(stream, result):
        try:
            while True:
                chunk = stream.read(64 * 1024)
                if not chunk:
                    break
                if len(result) + len(chunk) > MAX_GIT_OUTPUT_BYTES:
                    oversized.set()
                    try:
                        process.kill()
                    except ProcessLookupError:
                        pass
                    break
                result.extend(chunk)
        except OSError as err:
            errors.append(err)
        finally:
            stream.close()

    threads = [threading.Thread(target=collect, args=(stream, result), daemon=True)
               for stream, result in zip((process.stdout, process.stderr), output)]
    for thread in threads:
        thread.start()
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait()
        raise
    finally:
        for thread in threads:
            thread.join()
    if oversized.is_set():
        raise ValueError("Git scan output exceeds the size limit.")
    if errors:
        raise ValueError("Git scan output could not be read.") from errors[0]
    if process.returncode:
        raise subprocess.CalledProcessError(process.returncode, command)
    return bytes(output[0]), bytes(output[1])


def describe_command(line):
    try:
        fields = line.decode("ascii").split()
    except UnicodeDecodeError as err:
        raise ValueError("Enter a command using ASCII characters.") from err
    if not fields:
        raise ValueError("Enter a command.")
    action, *args = fields
    event = {"event": action}
    if action in ("start", "blocked"):
        if args:
            raise ValueError(f"Enter {action} without arguments.")
        return event
    if action == "finish":
        if len(args) != 2:
            raise ValueError("Enter finish OUTCOME complete or finish OUTCOME unknown.")
        return {**event, "outcome": args[0], "effort": args[1]}
    if action in ("begin", "end"):
        if len(args) != 2:
            raise ValueError(f"Enter {action} ACTOR ACTIVITY using lowercase identifiers.")
        return {**event, "actor": args[0], "activity": args[1]}
    raise ValueError("Use start, blocked, begin, end, or finish.")


def utc_now():
    return datetime.now(timezone.utc).isoformat(timespec="microseconds").replace("+00:00", "Z")


def append_event(recording, event):
    recording.write(json.dumps(event, separators=(",", ":")) + "\n")
    recording.flush()
    os.fsync(recording.fileno())


def read_commands(commands, feedback, recording, started_ns, session):
    count = 1
    while True:
        line = commands.readline(MAX_COMMAND_BYTES + 1)
        if len(line) > MAX_COMMAND_BYTES:
            while line and not line.endswith(b"\n"):
                line = commands.readline(MAX_COMMAND_BYTES + 1)
            print("Command exceeds the input limit.", file=feedback, flush=True)
            continue
        if not line.endswith(b"\n"):
            print("Input ended. The saved session remains unfinished.", file=feedback, flush=True)
            return 1
        try:
            event = describe_command(line)
            action = event["event"]
            if count == MAX_EVENTS - 1 and action not in TERMINAL:
                raise ValueError("The recording limit leaves room for a terminal event only.")
            event.update(ns=time.monotonic_ns() - started_ns, utc=utc_now())
            session.read_event(event)
        except ValueError as err:
            print(err, file=feedback, flush=True)
            continue
        append_event(recording, event)
        count += 1
        print(f"Recorded {action}.", file=feedback, flush=True)
        if session.terminal is not None:
            return 0
        if action == "start":
            print("Use begin ACTOR ACTIVITY, end ACTOR ACTIVITY, or finish OUTCOME complete|unknown.",
                  file=feedback, flush=True)


def record(study_dir, task, arm, commands, feedback, expected_study_sha256=None, *, allow_unpinned_legacy=False):
    study_dir = Path(study_dir).resolve(strict=True)
    study_sha256, tasks = load_study(study_dir, expected_study_sha256,
                                     allow_unpinned_legacy=allow_unpinned_legacy)
    if not SLUG.fullmatch(task) or task not in tasks or arm not in ARMS:
        raise ValueError("Select a registered task and the manual or factory arm.")
    name = f"{task}.{arm}.jsonl"
    directory_fd = os.open(study_dir, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        try:
            fd = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=directory_fd)
        except FileExistsError as err:
            raise ValueError(f"{name} already exists. Preserve the existing session.") from err
        started_ns = time.monotonic_ns()
        with os.fdopen(fd, "w", encoding="utf-8") as recording:
            os.fchmod(recording.fileno(), 0o600)
            binding = {"study_sha256": study_sha256, "task": task, "arm": arm}
            header = {"event": "session", "version": 1, **binding, "utc": utc_now()}
            session = Session()
            session.read_header(header, binding)
            append_event(recording, header)
            os.fsync(directory_fd)
            print(f"Waiting. Enter start or blocked for {task} ({arm}).", file=feedback, flush=True)
            return read_commands(commands, feedback, recording, started_ns, session)
    finally:
        os.close(directory_fd)


def freeze(study_dir, assignments):
    """Retain the exact task manifests before either arm is assigned its log."""
    study_dir = Path(study_dir)
    parent = study_dir.parent.resolve(strict=True)
    study_dir = parent / study_dir.name
    manifests = {}
    tasks = []
    sources = []
    seen = set()
    for task, base, source, reviewed_sha256, first_arm, checkout in assignments:
        row = {"id": task, "base_revision": base, "manifest_sha256": reviewed_sha256,
               "first_arm": first_arm}
        REPORT["validate_assignment"](row)
        if task in seen:
            raise ValueError("Duplicate task assignment.")
        seen.add(task)
        tasks.append(row)
        sources.append((source, checkout))
        projected = json.dumps({"version": 2, "tasks": tasks}, indent=2).encode() + b"\n"
        if len(projected) > REPORT["MAX_RECORD_BYTES"]:
            raise ValueError("The study needs a nonempty task list within the record limit.")
    if not tasks:
        raise ValueError("The study needs a nonempty task list within the record limit.")
    for row, (source, checkout) in zip(tasks, sources):
        verify_checkout(checkout, row["base_revision"])
        manifest = REPORT["read_file"](Path(source), REPORT["MAX_RECORD_BYTES"])
        REPORT["validate_manifest_assignment"](row, manifest)
        manifests[row["id"]] = manifest
    plan = json.dumps({"version": 2, "tasks": tasks}, indent=2).encode() + b"\n"
    parent_fd = os.open(parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.mkdir(study_dir.name, mode=0o700, dir_fd=parent_fd)
        directory_fd = os.open(study_dir.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW,
                               dir_fd=parent_fd)
        try:
            files = [(f"{task}.manifest.json", raw) for task, raw in manifests.items()]
            # A failed freeze leaves no study declaration until its inputs are saved.
            files.append(("study.json", plan))
            for name, data in files:
                fd = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=directory_fd)
                with os.fdopen(fd, "wb") as output:
                    output.write(data)
                    output.flush()
                    os.fsync(output.fileno())
            os.fsync(directory_fd)
            os.fsync(parent_fd)
        finally:
            os.close(directory_fd)
    finally:
        os.close(parent_fd)
    return load_study(study_dir, hashlib.sha256(plan).hexdigest())[0]


def verify_checkout(checkout, base):
    """Check one clean worktree against the original Git commit, without replacements."""
    git_env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    git_env.update(GIT_NO_REPLACE_OBJECTS="1", GIT_OPTIONAL_LOCKS="0",
                   GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
    try:
        checkout = Path(checkout).resolve(strict=True)

        def git(*args):
            command = ["git", "-c", "core.fsmonitor=false", "-c", "core.fileMode=true",
                       "-c", "core.symlinks=true", "-C", str(checkout), *args]
            stdout, stderr = run_git_bounded(command, git_env)
            if stderr:
                raise ValueError("Git could not fully scan the checkout.")
            return stdout

        root = os.fsdecode(git("rev-parse", "--show-toplevel"))
        if root.endswith("\n"):
            root = root[:-1]
        if not Path(root).samefile(checkout):
            raise ValueError("Checkout is not a Git worktree root.")
        if git("for-each-ref", "--format=%(refname)", "refs/replace"):
            raise ValueError("Checkout has Git replacement refs; use an original commit worktree.")
        revision = git("rev-parse", "--verify", "HEAD^{commit}").decode("ascii").strip()
        if revision != base:
            raise ValueError("Assigned base revision is not the checkout's full HEAD commit ID.")
        flags = git("ls-files", "-v", "-z").split(b"\0")
        if any(not entry.startswith(b"H ") for entry in flags if entry):
            raise ValueError("Checkout has hidden or unmerged index entries.")
        if git("diff", "--cached", "--raw", "--no-ext-diff", "--no-textconv",
               "--ignore-submodules=none", "HEAD", "--"):
            raise ValueError("Checkout has changes; start from a clean base before staging inputs.")
        object_format = git("rev-parse", "--show-object-format").decode("ascii").strip()
        if object_format not in ("sha1", "sha256"):
            raise ValueError("Checkout uses an unsupported Git object format.")

        pinned = {}
        for entry in git("ls-tree", "-r", "-z", revision).split(b"\0"):
            if not entry:
                continue
            metadata, relative = entry.split(b"\t", 1)
            mode, kind, expected = metadata.split()
            if mode == b"160000":
                raise ValueError("Checkout has submodules; use a task repository without submodules.")
            if kind != b"blob":
                raise ValueError("Checkout has an unsupported tracked object type.")
            pinned[relative] = (mode, expected)

        def index_entries():
            entries = {}
            for entry in git("ls-files", "--stage", "-z").split(b"\0"):
                if not entry:
                    continue
                metadata, relative = entry.split(b"\t", 1)
                mode, oid, stage = metadata.split()
                if stage != b"0":
                    raise ValueError("Checkout has unmerged index entries.")
                entries[relative] = (mode, oid)
            return entries

        if index_entries() != pinned:
            raise ValueError("Checkout index differs from the pinned commit.")
        directory_entries = {}
        expected_directories = {checkout}
        for relative, (mode, expected) in pinned.items():
            parent = checkout
            for component in os.fsdecode(relative).split("/"):
                expected_directories.add(parent)
                if parent not in directory_entries:
                    directory_entries[parent] = set(os.listdir(parent))
                if component not in directory_entries[parent]:
                    raise ValueError("Checkout path spelling differs from the pinned commit.")
                parent = parent / component
            path = checkout / os.fsdecode(relative)
            if mode == b"120000":
                if not path.is_symlink():
                    raise ValueError("Checkout has changes; a tracked symlink is not materialized.")
                target = path.resolve(strict=True)
                if not target.is_relative_to(checkout) or \
                        os.fsencode(target.relative_to(checkout).as_posix()) not in pinned:
                    raise ValueError("Checkout has a tracked symlink outside the pinned tree.")
                content = os.fsencode(os.readlink(path))
                digest = hashlib.new(object_format, b"blob " + str(len(content)).encode() + b"\0" + content)
            elif mode in (b"100644", b"100755"):
                descriptor = os.open(path, os.O_RDONLY | os.O_NONBLOCK |
                                     getattr(os, "O_NOFOLLOW", 0))
                try:
                    found = os.fstat(descriptor)
                    if not stat.S_ISREG(found.st_mode) or \
                            bool(found.st_mode & stat.S_IXUSR) != (mode == b"100755"):
                        raise ValueError("Checkout has changes; a tracked file type or mode differs.")
                    if found.st_nlink != 1:
                        raise ValueError("Checkout has a tracked file with shared hard links.")
                    digest = hashlib.new(object_format)
                    digest.update(b"blob " + str(found.st_size).encode() + b"\0")
                    read_bytes = 0
                    while True:
                        chunk = os.read(descriptor, 1024 * 1024)
                        if not chunk:
                            break
                        read_bytes += len(chunk)
                        digest.update(chunk)
                    if read_bytes != found.st_size:
                        raise ValueError("Checkout changed during the tracked-file scan.")
                finally:
                    os.close(descriptor)
            else:
                raise ValueError("Checkout has an unsupported tracked file mode.")
            if digest.hexdigest().encode("ascii") != expected:
                raise ValueError("Checkout has changes; tracked bytes differ from the pinned commit.")

        def reject_unreadable_directory(err):
            raise ValueError("Checkout has unreadable directories.") from err

        for directory, children, files in os.walk(checkout, followlinks=False,
                                                  onerror=reject_unreadable_directory):
            if Path(directory) not in expected_directories:
                raise ValueError("Checkout has unexpected directories.")
            names = children + files
            if Path(directory) == checkout:
                children[:] = [name for name in children if name != ".git"]
                names = [name for name in names if name != ".git"]
            if any(name.casefold() == ".git" for name in names):
                raise ValueError("Checkout has nested Git metadata.")
        if git("ls-files", "--others", "--exclude-standard", "-z") or \
                git("ls-files", "--others", "--ignored", "--exclude-standard", "-z"):
            raise ValueError("Checkout has changes; start from a clean base before staging inputs.")
        if index_entries() != pinned:
            raise ValueError("Checkout index changed during verification.")
        if git("rev-parse", "--verify", "HEAD^{commit}").decode("ascii").strip() != revision:
            raise ValueError("Checkout HEAD changed during verification.")
        return revision
    except (OSError, UnicodeError, subprocess.CalledProcessError, subprocess.TimeoutExpired) as err:
        raise ValueError("Cannot verify the pinned checkout.") from err


def verified_manifest(study_dir, task, expected_study_sha256):
    """Return one retained manifest after checking the independent study pin."""
    study_dir = Path(study_dir).resolve(strict=True)
    _, tasks = load_study(study_dir, expected_study_sha256)
    if not SLUG.fullmatch(task) or task not in tasks or tasks[task].get("frozen_manifest") != "verified":
        raise ValueError("Select a frozen task manifest.")
    raw = REPORT["read_file"](study_dir / (task + ".manifest.json"), REPORT["MAX_RECORD_BYTES"])
    REPORT["validate_manifest_assignment"](tasks[task], raw)
    return raw


def main():
    parser = argparse.ArgumentParser(
        description=__doc__,
        epilog="Use begin and end only to attest actual human work. Finish with complete only if all "
               "human effort was recorded. Use unknown for synthetic runs or missing human intervals.",
    )
    commands = parser.add_subparsers(dest="command", required=True)
    record_parser = commands.add_parser("record", help="record one assigned trial arm")
    record_parser.add_argument("study_dir", type=Path)
    record_parser.add_argument("task")
    record_parser.add_argument("arm", choices=ARMS)
    record_parser.add_argument("--study-sha256", help="Preregistration digest retained outside the study directory")
    record_parser.add_argument("--allow-unpinned-legacy", action="store_true",
                               help="Record against a historical version 1 study without a retained digest")
    freeze_parser = commands.add_parser("freeze", help="create a study and retain its exact task inputs")
    freeze_parser.add_argument("study_dir", type=Path)
    freeze_parser.add_argument("--task", action="append", nargs=6, required=True,
                               metavar=("ID", "BASE", "MANIFEST", "REVIEWED_SHA256", "FIRST_ARM", "CHECKOUT"))
    manifest_parser = commands.add_parser("manifest", help="emit a task manifest from the pinned study")
    manifest_parser.add_argument("study_dir", type=Path)
    manifest_parser.add_argument("task")
    manifest_parser.add_argument("--study-sha256", required=True)
    checkout_parser = commands.add_parser("verify-checkout", help="verify an arm's clean pinned Git worktree")
    checkout_parser.add_argument("checkout", type=Path)
    checkout_parser.add_argument("base")
    args = parser.parse_args()
    try:
        if args.command == "freeze":
            print(freeze(args.study_dir, args.task))
            return 0
        if args.command == "manifest":
            sys.stdout.buffer.write(verified_manifest(args.study_dir, args.task, args.study_sha256))
            return 0
        if args.command == "verify-checkout":
            print(verify_checkout(args.checkout, args.base))
            return 0
        return record(args.study_dir, args.task, args.arm, sys.stdin.buffer, sys.stderr,
                      args.study_sha256, allow_unpinned_legacy=args.allow_unpinned_legacy)
    except KeyboardInterrupt:
        print("Recording interrupted. Any saved events remain available.", file=sys.stderr)
        return 130
    except (OSError, ValueError) as err:
        print(f"Comparison recorder failed. {err}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
