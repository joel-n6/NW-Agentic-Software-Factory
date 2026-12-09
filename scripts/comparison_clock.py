"""Record one prospective comparison arm without running or observing an agent."""

import argparse
import ctypes
from contextlib import contextmanager
from datetime import datetime, timezone
import hashlib
import io
import json
import os
from pathlib import Path
import re
import runpy
import selectors
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import time
import unicodedata


# Load only the adjacent research script, including under Python -I.
REPORT = runpy.run_path(str(Path(__file__).resolve().with_name("comparison_report.py")))
PACK = runpy.run_path(str(Path(__file__).resolve().with_name("comparison_pack.py")))
inspect_bundle_pack = PACK["inspect_bundle_pack"]
MAX_PACK_OBJECTS = PACK["MAX_PACK_OBJECTS"]
ARMS = REPORT["ARMS"]
MAX_EVENTS = REPORT["MAX_EVENTS"]
SLUG = REPORT["SLUG"]
Session = REPORT["Session"]
load_study = REPORT["load_study"]
MAX_COMMAND_BYTES = 256
MAX_BUNDLE_BYTES = 64 * 1024 * 1024
MAX_TREE_BYTES = 8 * 1024 * 1024
MAX_ATTRIBUTE_SOURCE_BYTES = 64 * 1024
MAX_ATTRIBUTE_BYTES = 32 * 1024 * 1024
MAX_ATTRIBUTES_PER_PATH = 1024
MAX_CHECKOUT_PATH_COMPONENTS = 24
MAX_CHECKOUT_ENTRIES = 4096
MAX_RAW_CHECKOUT_BYTES = 64 * 1024 * 1024
MAX_RAW_TREE_LIST_BYTES = 2 * 1024 * 1024
MAX_CHECKOUT_BLOB_BYTES = 128 * 1024 * 1024
GIT_TIMEOUT_SECONDS = 60
GIT_POLL_SECONDS = 0.2
GIT_CLEANUP_SECONDS = 2
MAX_PROCESS_SCAN_BYTES = 4 * 1024 * 1024
GIT_ADDRESS_SPACE_BYTES = 1536 * 1024 * 1024
GIT_FILE_BYTES = 256 * 1024 * 1024
STAGED_GIT_CONFIG = ("core.hooksPath=" + os.devnull, "core.autocrlf=false",
                     "core.eol=lf", "core.attributesFile=" + os.devnull)
UNSUPPORTED_CHECKOUT_ATTRIBUTES = (b"ident", b"filter", b"working-tree-encoding")
TERMINAL = ("blocked", "finish")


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


def record(study_dir, task, arm, commands, feedback, expected_study_sha256=None):
    with REPORT["open_study_directory"](study_dir) as directory_fd:
        study_sha256, tasks = REPORT["load_study_at"](directory_fd, expected_study_sha256)
        if not SLUG.fullmatch(task) or task not in tasks or arm not in ARMS:
            raise ValueError("Select a registered task and the manual or factory arm.")
        if tasks[task].get("frozen_manifest") != "verified":
            raise ValueError("New recordings require a pinned version 2 study.")
        name = f"{task}.{arm}.jsonl"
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


def publish_study_directory(parent_fd, staged_name, study_name):
    """Atomically publish a directory without replacing any existing entry."""
    libc = ctypes.CDLL(None, use_errno=True)
    rename_api = {"darwin": ("renameatx_np", 0x4), "linux": ("renameat2", 1)}
    if sys.platform not in rename_api:
        raise ValueError("Atomic study publication requires macOS or Linux.")
    symbol, no_replace = rename_api[sys.platform]
    try:
        rename = getattr(libc, symbol)
    except AttributeError as err:
        raise ValueError("This platform does not provide exclusive directory rename.") from err
    rename.argtypes = (ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint)
    rename.restype = ctypes.c_int
    if rename(parent_fd, os.fsencode(staged_name), parent_fd, os.fsencode(study_name), no_replace):
        code = ctypes.get_errno()
        raise OSError(code, os.strerror(code), study_name)


def verify_existing_study(parent_fd, study_name, pin):
    try:
        try:
            study_fd = os.open(study_name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent_fd)
        except FileNotFoundError:
            return False
        try:
            REPORT["load_study_at"](study_fd, pin)
            existing = os.stat(study_name, dir_fd=parent_fd, follow_symlinks=False)
            if not os.path.samestat(os.fstat(study_fd), existing):
                raise ValueError("Study entry changed during retry verification.")
        finally:
            os.close(study_fd)
    except (OSError, ValueError) as err:
        raise FileExistsError("Study path already holds different or unreadable data.") from err
    return True


def freeze(study_dir, assignments):
    """Retain the exact task manifests before either arm is assigned its log."""
    study_dir = Path(study_dir)
    if study_dir.name in ("", ".."):
        raise ValueError("Choose a study destination with a final directory name.")
    parent = study_dir.parent.resolve(strict=True)
    study_dir = parent / study_dir.name
    manifests = {}
    tasks = []
    sources = []
    seen = set()
    for task, base, source, reviewed_sha256, first_arm in assignments:
        row = {"id": task, "base_revision": base, "manifest_sha256": reviewed_sha256,
               "first_arm": first_arm}
        REPORT["validate_assignment"](row)
        if task in seen:
            raise ValueError("Duplicate task assignment.")
        seen.add(task)
        tasks.append(row)
        sources.append(source)
        projected = json.dumps({"version": 2, "tasks": tasks}, indent=2).encode() + b"\n"
        if len(projected) > REPORT["MAX_RECORD_BYTES"]:
            raise ValueError("The study needs a nonempty task list within the record limit.")
    if not tasks:
        raise ValueError("The study needs a nonempty task list within the record limit.")
    for row, source in zip(tasks, sources):
        manifest = REPORT["read_file"](Path(source), REPORT["MAX_RECORD_BYTES"])
        REPORT["validate_manifest_assignment"](row, manifest)
        manifests[row["id"]] = manifest
    plan = json.dumps({"version": 2, "tasks": tasks}, indent=2).encode() + b"\n"
    pin = hashlib.sha256(plan).hexdigest()
    parent_fd = os.open(parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        # A prior publication may have succeeded without returning its pin.
        if verify_existing_study(parent_fd, study_dir.name, pin):
            os.fsync(parent_fd)
            return pin
        with tempfile.TemporaryDirectory(prefix=".comparison-freeze-", dir=parent) as temporary:
            staged = Path(temporary)
            directory_fd = os.open(staged, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
            try:
                files = [(f"{task}.manifest.json", raw) for task, raw in manifests.items()]
                files.append(("study.json", plan))
                for name, data in files:
                    fd = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600,
                                 dir_fd=directory_fd)
                    with os.fdopen(fd, "wb") as output:
                        output.write(data)
                        output.flush()
                        os.fsync(output.fileno())
                os.fsync(directory_fd)
                try:
                    publish_study_directory(parent_fd, staged.name, study_dir.name)
                except FileExistsError:
                    if not verify_existing_study(parent_fd, study_dir.name, pin):
                        raise
                os.fsync(parent_fd)
            finally:
                os.close(directory_fd)
    finally:
        os.close(parent_fd)
    return pin


def copy_pinned_bundle(source, snapshot, expected, check_interrupted):
    digest = hashlib.sha256()
    size = 0
    fd = os.open(source, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as original, snapshot.open("xb") as output:
        if not stat.S_ISREG(os.fstat(original.fileno()).st_mode):
            raise ValueError("The base bundle must be a regular file.")
        while True:
            check_interrupted()
            chunk = original.read(1024 * 1024)
            if not chunk:
                break
            size += len(chunk)
            if size > MAX_BUNDLE_BYTES:
                raise ValueError("The base bundle exceeds 64 MiB.")
            digest.update(chunk)
            output.write(chunk)
    if digest.hexdigest() != expected:
        raise ValueError("The base bundle differs from the reviewed manifest.")


def set_git_limits():
    import resource

    limits = [(resource.RLIMIT_CPU, GIT_TIMEOUT_SECONDS),
              (resource.RLIMIT_FSIZE, GIT_FILE_BYTES)]
    if sys.platform == "linux":
        limits.append((resource.RLIMIT_AS, GIT_ADDRESS_SPACE_BYTES))
    for kind, ceiling in limits:
        soft, _ = resource.getrlimit(kind)
        if soft != resource.RLIM_INFINITY:
            ceiling = min(ceiling, soft)
        resource.setrlimit(kind, (ceiling, ceiling))


class StageCleanupUnconfirmed(ValueError):
    pass


def git_group_has_live_processes(leader, *, include_leader, deadline):
    scan_deadline = min(deadline, time.monotonic() + 1)
    try:
        if time.monotonic() >= scan_deadline:
            raise ValueError("The process scan deadline has elapsed.")
        scan = subprocess.Popen(
            ["/bin/ps", "-e", "-o", "pid=,pgid=,stat="],
            env={"LC_ALL": "C"}, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL, start_new_session=True,
        )
        listing = bytearray()
        try:
            with selectors.DefaultSelector() as selector:
                selector.register(scan.stdout, selectors.EVENT_READ)
                while True:
                    remaining = scan_deadline - time.monotonic()
                    if remaining <= 0 or not selector.select(remaining):
                        raise ValueError("The process scan deadline has elapsed.")
                    read_size = min(65536, MAX_PROCESS_SCAN_BYTES + 1 - len(listing))
                    chunk = os.read(scan.stdout.fileno(), read_size)
                    if not chunk:
                        break
                    listing.extend(chunk)
                    if len(listing) > MAX_PROCESS_SCAN_BYTES:
                        raise ValueError("The process scan exceeds the verification limit.")
            if scan.wait(timeout=max(0, scan_deadline - time.monotonic())):
                raise ValueError("The process scan failed.")
        except BaseException:
            scan.kill()
            scan.poll()
            raise
        finally:
            scan.stdout.close()
        anchor_seen = False
        group_alive = False
        for line in io.BytesIO(listing):
            if time.monotonic() >= deadline:
                raise ValueError("The process scan deadline has elapsed.")
            pid, group, state = line.split()
            if int(group) == leader:
                is_anchor = int(pid) == leader
                anchor_seen |= is_anchor
                if (include_leader or not is_anchor) and not state.startswith(b"Z"):
                    group_alive = True
        if not anchor_seen:
            raise ValueError("The process scan cannot see the unreaped staging supervisor.")
        return group_alive
    except (OSError, subprocess.SubprocessError, ValueError) as err:
        raise StageCleanupUnconfirmed("Could not verify Git process-group exit.") from err


def terminate_git_group(anchor):
    # The direct child stays unreaped until here, reserving this group ID.
    # Never observe or signal a numeric group after reaping the anchor.
    deadline = time.monotonic() + GIT_CLEANUP_SECONDS
    try:
        os.killpg(anchor.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    except PermissionError as err:
        raise StageCleanupUnconfirmed("Git process-group cleanup is unavailable.") from err
    while git_group_has_live_processes(anchor.pid, include_leader=True, deadline=deadline):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise StageCleanupUnconfirmed("Git's process group did not exit within the staging cleanup deadline.")
        time.sleep(min(0.05, remaining))
    try:
        anchor.wait(timeout=max(0, deadline - time.monotonic()))
    except subprocess.TimeoutExpired as err:
        raise StageCleanupUnconfirmed("Git did not stop within the staging cleanup deadline.") from err


class StageInterrupted(Exception):
    pass


@contextmanager
def staging_signals():
    interrupted = None

    def notify(signum, _frame):
        nonlocal interrupted
        interrupted = signum

    def check():
        if interrupted is not None:
            raise StageInterrupted(interrupted)

    previous = {signum: signal.signal(signum, notify) for signum in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM)}
    try:
        yield check
    finally:
        for signum, handler in previous.items():
            signal.signal(signum, handler)


# The supervisor reaps Git and reports its status but remains the session
# leader until the parent's final cleanup. Git's own descriptors are closed
# before reporting completion so EOF still identifies a finished stream.
GIT_STAGE_SUPERVISOR = """
import os
import selectors
import signal
import subprocess
import sys
import threading

status_fd, lifetime_fd = (int(fd) for fd in sys.argv[1:3])
timeout = float(sys.argv[3])

def watch_lifetime():
    try:
        with selectors.DefaultSelector() as selector:
            selector.register(lifetime_fd, selectors.EVENT_READ)
            selector.select(timeout)
    finally:
        # This supervisor is the live session leader. The group ID is ours.
        os.killpg(os.getpgrp(), signal.SIGKILL)

watcher = threading.Thread(target=watch_lifetime, daemon=False)
watcher.start()
try:
    outcome = subprocess.run(sys.argv[4:]).returncode
except OSError:
    outcome = 127
os.close(1)
os.close(2)
try:
    os.write(status_fd, str(outcome).encode("ascii"))
except BrokenPipeError:
    pass
finally:
    os.close(status_fd)
    watcher.join()
"""


def confirm_git_group_exit(anchor, deadline):
    try:
        helpers_remain = git_group_has_live_processes(anchor.pid, include_leader=False, deadline=deadline)
    except StageCleanupUnconfirmed as err:
        raise ValueError("Could not verify Git helpers after the staging phase.") from err
    if helpers_remain:
        raise ValueError("Git exited while staging helpers were still running.")


def git_failure(phase, status, diagnostic):
    operating_system_errors = {
        b"No space left on device": "scratch storage is full",
        b"Disk quota exceeded": "scratch storage quota was reached",
        b"Permission denied": "filesystem access was denied",
    }
    git_errors = {b"fatal: early EOF": "the input was incomplete",
                  b"fatal: pack has bad object": "Git rejected the bundle pack"}
    note = ""
    for line in reversed(bytes(diagnostic).splitlines()):
        note = git_errors.get(line, "")
        if re.fullmatch(rb"fatal: pack has bad object at offset [0-9]+: .+", line):
            note = "Git rejected the bundle pack"
        if not note and line.startswith((b"fatal: ", b"error: ")):
            note = operating_system_errors.get(line.rsplit(b": ", 1)[-1], "")
        if note:
            break
    suffix = f" ({note})" if note else ""
    return ValueError(f"Git {phase} exited with status {status} during comparison staging{suffix}.")


def run_stage_git(command, env, phase, check_interrupted, limit=None, message=None,
                  input_stream=subprocess.DEVNULL, *, require_quiet=False):
    if signal.getsignal(signal.SIGCHLD) != signal.SIG_DFL:
        raise ValueError("Git staging requires the default SIGCHLD disposition to verify child exit.")
    deadline = time.monotonic() + GIT_TIMEOUT_SECONDS
    destination = subprocess.PIPE if limit is not None else subprocess.DEVNULL
    status_read, status_write = os.pipe()
    try:
        lifetime_read, lifetime_write = os.pipe()
    except BaseException:
        os.close(status_read)
        os.close(status_write)
        raise
    anchor = None
    try:
        try:
            launch = [sys.executable, "-I", "-c", GIT_STAGE_SUPERVISOR,
                      str(status_write), str(lifetime_read), str(GIT_TIMEOUT_SECONDS), *command]
            check_interrupted()
            anchor = subprocess.Popen(launch, stdout=destination, stderr=subprocess.PIPE,
                                      stdin=input_stream, env=env, start_new_session=True,
                                      pass_fds=(status_write, lifetime_read), preexec_fn=set_git_limits)
        except (OSError, subprocess.SubprocessError) as err:
            raise ValueError(f"Git {phase} could not start with staging limits.") from err
        finally:
            os.close(status_write)
            os.close(lifetime_read)

        output, diagnostic, status = bytearray(), bytearray(), bytearray()
        with selectors.DefaultSelector() as selector:
            selector.register(anchor.stderr, selectors.EVENT_READ, "diagnostic")
            selector.register(status_read, selectors.EVENT_READ, "status")
            if anchor.stdout is not None:
                selector.register(anchor.stdout, selectors.EVENT_READ, "output")
            while selector.get_map():
                check_interrupted()
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise ValueError(f"Git {phase} timed out during comparison staging.")
                for key, _ in selector.select(min(remaining, GIT_POLL_SECONDS)):
                    chunk = os.read(key.fd, 65536)
                    if not chunk:
                        selector.unregister(key.fd)
                    elif key.data == "status":
                        status.extend(chunk)
                        if len(status) > 16:
                            raise ValueError(f"Git {phase} returned an invalid staging status.")
                    elif key.data == "diagnostic":
                        diagnostic.extend(chunk)
                        del diagnostic[:-8192]
                    elif len(output) + len(chunk) > limit:
                        raise ValueError(message)
                    else:
                        output.extend(chunk)
        check_interrupted()
        if not status:
            raise ValueError(f"Git {phase} did not report a staging result.")
        try:
            code = int(status)
        except ValueError as err:
            raise ValueError(f"Git {phase} returned an invalid staging status.") from err
        if code:
            raise git_failure(phase, code, diagnostic)
        if require_quiet and diagnostic:
            raise ValueError(f"Git {phase} reported diagnostics during comparison staging.")
        confirm_git_group_exit(anchor, deadline)
        return bytes(output)
    finally:
        try:
            if anchor is not None:
                terminate_git_group(anchor)
        finally:
            os.close(status_read)
            os.close(lifetime_write)
            if anchor is not None:
                anchor.stderr.close()
                if anchor.stdout is not None:
                    anchor.stdout.close()


def check_stage_tree(raw):
    # Reject paths that could alias on the supported macOS volumes.
    names = set()
    entries = {}
    blob_bytes = 0
    blob_listing_bytes = 0
    attribute_source_bytes = 0
    if not raw.endswith(b"\0") and raw:
        raise ValueError("The pinned Git tree listing is incomplete.")
    for entry in raw.split(b"\0")[:-1]:
        if len(entries) >= MAX_CHECKOUT_ENTRIES:
            raise ValueError("The pinned Git tree exceeds the checkout entry count limit.")
        metadata, path = entry.split(b"\t", 1)
        mode, _, _, size = metadata.split()
        if mode not in (b"040000", b"100644", b"100755"):
            raise ValueError("Comparison fixtures require regular files and directories.")
        directory = mode == b"040000"
        length = 0 if directory else int(size)
        blob_bytes += length
        if blob_bytes > MAX_RAW_CHECKOUT_BYTES:
            raise ValueError("The pinned Git tree exceeds the raw checkout blob size limit.")
        if not directory:
            blob_listing_bytes += len(entry) + 1
            if blob_listing_bytes > MAX_RAW_TREE_LIST_BYTES:
                raise ValueError("The pinned Git tree exceeds the factory file listing size limit.")
        components = path.split(b"/")
        if any(part in (b"", b".", b"..") for part in components):
            raise ValueError("The pinned Git tree contains an invalid path.")
        if len(components) > MAX_CHECKOUT_PATH_COMPONENTS:
            raise ValueError("The pinned Git tree exceeds the checkout depth limit.")
        spelling = unicodedata.normalize("NFD", path.decode("utf-8"))
        name = unicodedata.normalize("NFD", spelling.casefold())
        if name.rsplit("/", 1)[-1] == ".gitattributes" and (directory or components[-1] != b".gitattributes"):
            raise ValueError("Git attribute paths require a regular file named exactly .gitattributes.")
        if components[-1] == b".gitattributes":
            attribute_source_bytes += length
            if attribute_source_bytes > MAX_ATTRIBUTE_SOURCE_BYTES:
                raise ValueError("The pinned Git tree exceeds the tracked attribute source size limit.")
        if name in names:
            raise ValueError("The pinned Git tree contains colliding paths.")
        names.add(name)
        entries[path] = (mode, length)
    return entries


def verify_checkout_path_lookup(stage, entries, check_interrupted):
    # Keep probe paths shorter than checkout paths, including Git sentinels.
    directory = stage / "p"
    directory.mkdir(mode=0o700)
    try:
        (directory / ".git").mkdir()
        directories = [b""]
        for tracked in sorted(entries):
            check_interrupted()
            destination = directory / tracked.decode("utf-8")
            try:
                if entries[tracked][0] == b"040000":
                    destination.mkdir()
                    (destination / ".git").mkdir()
                    directories.append(tracked + b"/")
                else:
                    destination.touch(exist_ok=False)
            except FileExistsError as err:
                raise ValueError("Tracked checkout paths alias on the staging volume.") from err
        for prefix in directories:
            check_interrupted()
            attributes = prefix + b".gitattributes"
            if attributes in entries:
                continue
            fd = os.open(directory / prefix.decode("utf-8"), os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
            try:
                os.stat(".gitattributes", dir_fd=fd, follow_symlinks=False)
            except FileNotFoundError:
                continue
            finally:
                os.close(fd)
            raise ValueError("A tracked filename aliases .gitattributes on the staging volume.")
    finally:
        shutil.rmtree(directory)


def check_checkout_conversions(files, raw, check_interrupted=lambda: None):
    bytes_to_write = sum(files.values())
    listed_paths = set()
    current_path = None
    keys = set()
    position = 0
    while position < len(raw):
        check_interrupted()
        fields = []
        for _ in range(3):
            end = raw.find(b"\0", position)
            if end < 0:
                raise ValueError("Git did not report complete checkout attributes.")
            fields.append(raw[position:end])
            position = end + 1
        path, key, value = fields
        if path != current_path:
            if path not in files or path in listed_paths:
                raise ValueError("Git did not report complete checkout attributes.")
            listed_paths.add(path)
            current_path = path
            keys.clear()
        if not key or key in keys:
            raise ValueError("Git did not report complete checkout attributes.")
        if len(keys) == MAX_ATTRIBUTES_PER_PATH:
            raise ValueError("The pinned Git tree exceeds the checkout attribute count per path.")
        keys.add(key)
        if key == b"eol" and value == b"crlf":
            bytes_to_write += files[path]
        elif key in UNSUPPORTED_CHECKOUT_ATTRIBUTES:
            raise ValueError("Comparison fixtures cannot declare Git filters, ident or working-tree encoding.")
    if bytes_to_write > MAX_CHECKOUT_BLOB_BYTES:
        raise ValueError("The converted Git checkout exceeds the checkout size limit.")


def verify_materialized_checkout(worktree, entries, check_interrupted):
    required_directories = set()
    for path, (mode, _) in entries.items():
        if mode == b"040000":
            continue
        parent = path.rpartition(b"/")[0]
        while parent and parent not in required_directories:
            required_directories.add(parent)
            parent = parent.rpartition(b"/")[0]

    identities = set()
    size = 0
    for path, (mode, _) in entries.items():
        check_interrupted()
        directory = mode == b"040000"
        try:
            info = (worktree / path.decode("utf-8")).lstat()
        except FileNotFoundError as err:
            # Git only creates directories containing tracked files.
            if directory and path not in required_directories:
                continue
            raise ValueError("A reviewed Git path did not materialize in the checkout.") from err
        expected_type = stat.S_IFDIR if directory else stat.S_IFREG
        identity = info.st_dev, info.st_ino
        if stat.S_IFMT(info.st_mode) != expected_type or identity in identities:
            raise ValueError("The checkout has aliased or incompatible filesystem entries.")
        identities.add(identity)
        if not directory:
            if bool(info.st_mode & stat.S_IXUSR) != (mode == b"100755"):
                raise ValueError("The checkout does not preserve a tracked executable bit.")
            size += info.st_size
    if size > MAX_CHECKOUT_BLOB_BYTES:
        raise ValueError("The materialized Git checkout exceeds the checkout size limit.")


def stage_checkout(study_dir, task, expected_study_sha256, bundle, staging_parent,
                   *, check_interrupted=lambda: None):
    """Create a private checkout from the base bundle named by the reviewed manifest."""
    manifest = verified_manifest(study_dir, task, expected_study_sha256)
    inputs = REPORT["decode"](manifest)
    base, digest = inputs["base_revision"], inputs["base_bundle_sha256"]
    env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
               GIT_CONFIG_SYSTEM=os.devnull, GIT_ATTR_NOSYSTEM="1", GIT_NO_REPLACE_OBJECTS="1",
               GIT_NO_LAZY_FETCH="1", GIT_ALLOW_PROTOCOL="file", LC_ALL="C")
    stage = Path(tempfile.mkdtemp(prefix="comparison-", dir=Path(staging_parent).resolve(strict=True)))
    snapshot = stage / "base.bundle"
    worktree = stage / "checkout"
    env["TMPDIR"] = str(stage)

    def git_command(directory, *args):
        isolated = [part for setting in STAGED_GIT_CONFIG for part in ("-c", setting)]
        return ["git", *isolated, "-c", "pack.threads=1", "-c", "core.deltaBaseCacheLimit=32m",
                "-C", str(directory), *args]

    def git(directory, *args, input_stream=subprocess.DEVNULL):
        run_stage_git(git_command(directory, *args), env, args[0], check_interrupted,
                      input_stream=input_stream)

    def git_output(directory, args, limit, message, input_stream=subprocess.DEVNULL, *, git_env=env,
                   require_quiet=False):
        phase = " ".join(args[:2]) if args[0] == "bundle" else args[0]
        return run_stage_git(git_command(directory, *args), git_env, phase, check_interrupted, limit,
                             message, input_stream, require_quiet=require_quiet)

    try:
        copy_pinned_bundle(bundle, snapshot, digest, check_interrupted)
        object_format, pack_offset = inspect_bundle_pack(snapshot, base, check_interrupted)
        check_interrupted()
        heads = git_output(stage, ("bundle", "list-heads", str(snapshot)), 512,
                           "The base bundle advertises too many refs.")
        if heads != (base + " HEAD\n").encode("ascii"):
            raise ValueError("The base bundle must advertise only the assigned commit as HEAD.")
        worktree.mkdir(mode=0o700)
        git(worktree, "init", "--quiet", "--template=", "--object-format=" + object_format)
        for setting in STAGED_GIT_CONFIG:
            key, value = setting.split("=", 1)
            git(worktree, "config", "--local", key, value)
        with snapshot.open("rb") as pack:
            pack.seek(pack_offset)
            git(worktree, "index-pack", "--stdin", "--strict", input_stream=pack)
        revision = git_output(worktree, ("rev-parse", "--verify", "--end-of-options",
                                         base + "^{commit}"), 256,
                              "The Git revision exceeds the output limit.")
        if revision.decode("ascii").strip() != base:
            raise ValueError("The assigned base must be the full Git commit ID.")
        object_list_limit = MAX_PACK_OBJECTS * (len(base) + 1)
        object_list_error = "The comparison Git object listing exceeds the output limit."
        reachable = git_output(worktree, ("rev-list", "--objects", "--no-object-names", base),
                               object_list_limit, object_list_error)
        imported = git_output(worktree, ("cat-file", "--batch-all-objects", "--batch-check=%(objectname)"),
                              object_list_limit, object_list_error)
        if set(imported.splitlines()) != set(reachable.splitlines()):
            raise ValueError("The comparison bundle must contain only objects reachable from its pinned base.")
        raw = git_output(worktree, ("ls-tree", "-lrtz", base), MAX_TREE_BYTES,
                         "The pinned Git tree listing exceeds the output limit.")
        entries = check_stage_tree(raw)
        verify_checkout_path_lookup(stage, entries, check_interrupted)
        files = {path: length for path, (mode, length) in entries.items() if mode != b"040000"}
        if files:
            index = stage / "attribute-index"
            attribute_env = {**env, "GIT_INDEX_FILE": str(index)}
            run_stage_git(git_command(worktree, "read-tree", base), attribute_env, "read-tree",
                          check_interrupted)
            with tempfile.TemporaryFile(dir=stage) as paths:
                paths.write(b"\0".join(files) + b"\0")
                paths.seek(0)
                attributes = git_output(worktree, ("check-attr", "--cached", "-z", "--stdin", "--all"), MAX_ATTRIBUTE_BYTES,
                                        "The Git checkout attribute listing exceeds the output limit.",
                                        paths, git_env=attribute_env, require_quiet=True)
            index.unlink()
            check_checkout_conversions(files, attributes, check_interrupted)
        git(worktree, "checkout", "--detach", base)
        verify_materialized_checkout(worktree, entries, check_interrupted)
        snapshot.unlink()
        fd = os.open(stage / "manifest.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "wb") as retained:
            retained.write(manifest)
        check_interrupted()
        return worktree
    except StageCleanupUnconfirmed as err:
        raise ValueError(f"{err} Staging scratch was retained at {stage}.") from err
    except BaseException as err:
        shutil.rmtree(stage)
        if isinstance(err, UnicodeError):
            raise ValueError("The pinned comparison bundle contains a name that is not valid UTF-8.") from err
        raise


def verified_manifest(study_dir, task, expected_study_sha256):
    """Return one retained manifest after checking the independent study pin."""
    with REPORT["open_study_directory"](study_dir) as directory_fd:
        _, tasks = REPORT["load_study_at"](directory_fd, expected_study_sha256)
        if not SLUG.fullmatch(task) or task not in tasks or tasks[task].get("frozen_manifest") != "verified":
            raise ValueError("Select a frozen task manifest.")
        raw = REPORT["read_file"](task + ".manifest.json", REPORT["MAX_RECORD_BYTES"], directory_fd=directory_fd)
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
    record_parser.add_argument("--study-sha256", required=True,
                               help="Preregistration digest retained outside the study directory")
    freeze_parser = commands.add_parser("freeze", help="create a study and retain its exact task inputs")
    freeze_parser.add_argument("study_dir", type=Path)
    freeze_parser.add_argument("--task", action="append", nargs=5, required=True,
                               metavar=("ID", "BASE", "MANIFEST", "REVIEWED_SHA256", "FIRST_ARM"))
    manifest_parser = commands.add_parser("manifest", help="emit a task manifest from the pinned study")
    manifest_parser.add_argument("study_dir", type=Path)
    manifest_parser.add_argument("task")
    manifest_parser.add_argument("--study-sha256", required=True)
    stage_parser = commands.add_parser("stage", help="create a fresh checkout from the reviewed base bundle")
    stage_parser.add_argument("study_dir", type=Path)
    stage_parser.add_argument("task")
    stage_parser.add_argument("bundle", type=Path)
    stage_parser.add_argument("staging_parent", type=Path)
    stage_parser.add_argument("--study-sha256", required=True)
    args = parser.parse_args()
    try:
        if args.command == "freeze":
            print(freeze(args.study_dir, args.task))
            return 0
        if args.command == "manifest":
            sys.stdout.buffer.write(verified_manifest(args.study_dir, args.task, args.study_sha256))
            return 0
        if args.command == "stage":
            with staging_signals() as check_interrupted:
                print(stage_checkout(args.study_dir, args.task, args.study_sha256,
                                     args.bundle, args.staging_parent,
                                     check_interrupted=check_interrupted))
            return 0
        return record(args.study_dir, args.task, args.arm, sys.stdin.buffer, sys.stderr,
                      args.study_sha256)
    except StageInterrupted as err:
        print("Comparison staging interrupted.", file=sys.stderr)
        return 128 + err.args[0]
    except KeyboardInterrupt:
        print("Recording interrupted. Any saved events remain available.", file=sys.stderr)
        return 130
    except (OSError, ValueError) as err:
        print(f"Comparison recorder failed. {err}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
