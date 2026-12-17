"""Exercise a factory installation with two disposable repositories."""
import argparse
import errno
from contextlib import ExitStack, closing, contextmanager
import hashlib
import http.client
import json
import os
from pathlib import Path
import platform
import pwd
import re
import runpy
import select
import socket
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
from urllib.parse import urlencode


verify_installed_pair = runpy.run_path(str(Path(__file__).with_name("check_installed_pair.py")))["verify_installed_pair"]


TEMPORAL_VERSION_PREFIX = "temporal version 1.10.2 (Server 1.32.3,"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def file_hash(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


@contextmanager
def service(command, work, env, name, *, pipe_output=False):
    with (work / (name + ".log")).open("xb") as log:
        stdout = subprocess.PIPE if pipe_output else log
        process = subprocess.Popen(command, env=env, cwd=work, stdout=stdout, stderr=log)
        try:
            yield process
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
            if process.stdout is not None:
                process.stdout.close()


# This code runs as nobody in the system Ruby with gems disabled. Only
# fixture socket paths and the install owner's UID cross that boundary.
OTHER_USER_PROBE = """
require "etc"
require "json"
require "socket"

owner_uid = Integer(ARGV.shift)
actual_uid = Process.euid
unless actual_uid == Etc.getpwnam("nobody").uid && actual_uid != 0 && actual_uid != owner_uid
  abort "probe did not run as a distinct unprivileged account"
end

UNIXSocket.open(ARGV.shift) {}
denials = ARGV.map do |path|
  begin
    UNIXSocket.open(path) {}
    abort "unprivileged account reached the owner socket"
  rescue Errno::EACCES => error
    error.errno
  end
end
puts JSON.generate(uid: actual_uid, public_socket_connected: true, denials: denials)
"""


def owner_socket_identity(path):
    owner = os.geteuid()
    parent = path.parent.lstat()
    info = path.lstat()
    require(stat.S_ISDIR(parent.st_mode) and stat.S_IMODE(parent.st_mode) == 0o700 and parent.st_uid == owner,
            "owner socket directory is not private")
    require(stat.S_ISSOCK(info.st_mode) and stat.S_IMODE(info.st_mode) == 0o600 and info.st_uid == owner,
            "installed poller socket is not private")
    return info.st_dev, info.st_ino


def probe_other_user(socket_root, owners):
    control = socket_root / "control.sock"
    with socket.socket(socket.AF_UNIX) as listener:
        # Bind the positive control with public access from the start.
        old_mask = os.umask(0o111)
        try:
            listener.bind(str(control))
        finally:
            os.umask(old_mask)
        listener.listen(1)
        listener.settimeout(3)
        probe = subprocess.run(
            ["/usr/bin/sudo", "-n", "-u", "nobody", "--", "/usr/bin/ruby", "--disable-gems",
             "-e", OTHER_USER_PROBE, "--", str(os.geteuid()), control, *owners],
            cwd=socket_root, env={"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL": "C"},
            stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=15,
        )
        require(probe.returncode == 0, "unprivileged socket probe failed: " + (probe.stderr.strip() or "no diagnostic"))
        expected_uid = pwd.getpwnam("nobody").pw_uid
        result = json.loads(probe.stdout)
        require(expected_uid not in (0, os.geteuid()) and result == {
            "uid": expected_uid, "public_socket_connected": True, "denials": [errno.EACCES] * len(owners),
        }, "invalid unprivileged Unix socket probe readback")
        connection, _ = listener.accept()
        connection.close()
    return {"account": "nobody", "uid": expected_uid, "public_socket_connected": True,
            "owner_socket_connect_denials": ["EACCES"] * len(owners)}


def owner_readback(result, cli, owned):
    observations = []
    for path, manifest, expected in owned:
        page = result(cli, "operator", "list", "--socket", path)
        items = page["items"]
        status = result(cli, "operator", "status", "--socket", path, "--manifest", manifest,
                        "--run-id", expected["run"]["run_id"])
        require(page["scope"] == expected["scope"] and page["epoch_id"] == expected["epoch_id"]
                and len(items) == 1 and not page.get("next_after") and status == expected
                and items[0]["run"] == expected["run"] and items[0]["state"] == "succeeded"
                and items[0]["request_sha256"] == expected["request_digest"]
                and items[0]["task_id"] == expected["task_id"] and items[0]["submission_id"] == expected["submission_id"]
                and items[0]["artifact_sha256"] == expected["artifact"]["sha256"],
                "installed owner socket did not read only the expected completed repository run")
        observations.append((owner_socket_identity(path), page, status))
    return observations


def wait_for_temporal(engine, run, admin):
    deadline = time.monotonic() + 30
    while run(*admin, "describe", "--namespace", "default", "--command-timeout", "1s", check=False).returncode:
        require(engine.poll() is None and time.monotonic() < deadline, "disposable Temporal failed to start")
        time.sleep(.3)


def check_restore(result, cli, checkpoints):
    for target, args, saved in checkpoints:
        restored = result(cli, "restore-check", *args)
        require(restored == saved, f"restore check did not verify the exact completed run for repository {target}")


def move_evaluation(source, target):
    require(source.parent == target.parent and not os.path.lexists(target),
            "evaluation move requires a vacant path on the same filesystem")
    source.rename(target)
    directory = os.open(source.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)


def save_review_archive(directory, exports):
    require(len(exports) == 2, "expected one review export per project")
    directory.mkdir(mode=0o700)
    for index, payload in enumerate(exports, start=1):
        (directory / f"review-{index}.json").write_bytes(payload)


def verify_review_archive(directory, exports):
    for index, expected in enumerate(exports, start=1):
        path = directory / f"review-{index}.json"
        recovered = path.read_bytes()
        require(recovered == expected and json.loads(recovered).get("run"),
                f"review export {index} changed during recovery")


def console_readback(process, result, cli, owned, work, exports):
    startup = bytearray()
    deadline = time.monotonic() + 5
    while startup.count(b"\n") < 2:
        remaining = deadline - time.monotonic()
        require(remaining > 0 and select.select([process.stdout], [], [], remaining)[0],
                "installed console did not print its connection details")
        data = os.read(process.stdout.fileno(), 512)
        require(data and len(startup) + len(data) <= 512, "invalid installed console startup")
        startup.extend(data)
    url, access, *_ = startup.split(b"\n")
    loopback = re.fullmatch(rb"Factory console: http://127\.0\.0\.1:([1-9][0-9]{0,4})/", url)
    code = re.fullmatch(rb"Access code: ([A-Za-z0-9_-]{43})", access)
    require(loopback and code and int(loopback[1]) <= 65535, "invalid installed console session")
    port = int(loopback[1])
    authorization = {"Authorization": "Bearer " + code[1].decode("ascii")}

    def fetch(path, status, media, *, authenticated=True):
        with closing(http.client.HTTPConnection("127.0.0.1", port, timeout=8)) as client:
            client.request("GET", path, headers=authorization if authenticated else {})
            response = client.getresponse()
            require(response.status == status and response.headers.get_content_type() == media
                    and response.headers.get("Cache-Control") == "no-store",
                    "installed console response did not match the smoke check")
            limit = 256 * 1024
            body = response.read(limit + 1)
            require(0 < len(body) <= limit, "installed console response exceeded the smoke check bounds")
            return body

    shell = fetch("/", 200, "text/html", authenticated=False)
    for asset, media in (("/console.css", "text/css"), ("/console.js", "text/javascript")):
        require(f'"{asset}"'.encode() in shell, "installed console is missing an embedded asset reference")
        fetch(asset, 200, media, authenticated=False)
    fetch("/api/work", 401, "text/plain", authenticated=False)
    view = json.loads(fetch("/api/work", 200, "application/json"))
    require(view["mode"] == "live" and len(view["sources"]) == len(owned),
            "installed console did not load all enrolled sources")
    for index, (path, manifest, expected) in enumerate(owned, start=1):
        observed = view["sources"][index-1]
        run = expected["run"]
        request = expected["request_digest"]
        artifact = expected["artifact"]["sha256"]
        require(observed["id"] == index and observed["scope"] == expected["scope"] and not observed.get("error")
                and len(observed["runs"]) == 1 and observed["runs"][0]["run"] == run
                and observed["runs"][0]["state"] == "succeeded" and observed["runs"][0]["request_sha256"] == request
                and observed["runs"][0]["artifact_sha256"] == artifact and request in view["evidence_requests"],
                "installed console did not retain the exact enrolled run")
        query = {"source": index, "request": request, "run": run["run_id"], "artifact": artifact}
        endpoint = "/api/work/export?"
        fetch(endpoint + urlencode(query), 401, "text/plain", authenticated=False)
        fetch(endpoint + urlencode({**query, "source": 3-index}), 409, "text/plain")
        raw = fetch(endpoint + urlencode(query), 200, "application/json")
        exported = result(cli, "operator", "export", "--socket", path, "--manifest", manifest, "--run-id", run["run_id"])
        require(json.loads(raw) == exported and exported["scope"] == observed["scope"] and exported["run"] == run
                and exported["evidence_sha256"] == artifact and str(work).encode() not in raw
                and b"Synthetic fixture result" not in raw, "installed console export differed from redacted owner evidence")
        exports.append(raw)
    return {"assets_served": True, "unauthenticated_denied": True, "cross_repository_denied": True,
            "verified_exports": len(owned)}


def check(archive, expected, temporal, work, **options):
    require((platform.system(), platform.machine()) == ("Darwin", "arm64"), "requires macOS arm64")
    package = work / "package"
    package.mkdir()
    with archive.open("rb") as stream:
        require(hashlib.file_digest(stream, "sha256").hexdigest() == expected, "archive checksum differs")
        stream.seek(0)
        with tarfile.open(fileobj=stream, mode="r:gz") as entries:
            require(all(entry.isdir() or entry.isfile() for entry in entries.getmembers()), "unexpected archive member")
            entries.extractall(package, filter="data")
    report = check_install(package / "bin", temporal, work, **options)
    report.pop("source_binaries")
    return {"archive_sha256": expected, **report}


def check_readiness(readiness, enrollment, installation_id, identities, ownership):
    require(readiness["installation_id"] == installation_id
            and readiness["factory_sha256"] == identities["factory"]
            and readiness["factoryd_sha256"] == identities["factoryd"]
            and readiness["registry_integrity"] == "verified"
            and readiness["ownership"] == ownership
            and readiness["scope"] == enrollment["scope"]
            and readiness["base_revision"] == enrollment["base_revision"]
            and readiness["temporal_namespace"] == enrollment["namespace"]
            and readiness["namespace_id"] and readiness["retention_seconds"] == 72 * 3600,
            "installed doctor disagrees with the installation or enrollment")


def check_install(raw, temporal, work, *, check_owner_socket=False, check_other_user=False, check_console=False,
                  check_reinstall=False, check_doctor=False):
    host = (platform.system(), platform.machine())
    require(host in {("Darwin", "arm64"), ("Linux", "x86_64"), ("Linux", "aarch64")},
            "source-installed fixture requires macOS arm64 or Linux amd64/arm64")
    require(not check_other_user or host[0] == "Darwin", "the installation's nobody probe requires macOS")
    if check_reinstall:
        work = work / "evaluation"
        work.mkdir(mode=0o700)
    owner_check = check_owner_socket or check_other_user or check_console
    if owner_check:
        info = work.lstat()
        require(os.geteuid() != 0 and info.st_uid == os.geteuid() and stat.S_ISDIR(info.st_mode)
                and stat.S_IMODE(info.st_mode) == 0o700, "owner socket checks require an unprivileged private installation")
    home = work / "home"
    home.mkdir()
    env = {"HOME": str(home), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
           "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null"}
    def run(*args, check=True, timeout=25):
        return subprocess.run(args, env=env, cwd=work, check=check, capture_output=True, text=True, timeout=timeout)
    def result(*args):
        return json.loads(run(*args).stdout)

    require(run(temporal, "--version").stdout.startswith(TEMPORAL_VERSION_PREFIX),
            "requires Temporal CLI 1.10.2 with Server 1.32.3")
    installed = work / "installed"
    identities = {}
    for name in ("factory", "factoryd"):
        source = raw / name
        require(stat.S_ISREG(source.lstat().st_mode) and os.access(source, os.X_OK),
                f"expected a regular executable: {name}")
        identities[name] = file_hash(source)
    def install_pair():
        installed.mkdir(mode=0o700)
        return result(raw / "factory", "install", "--root", installed, "--factoryd", raw / "factoryd")

    install = install_pair()
    installed_id = install["installation_id"]
    cli, daemon = (installed / "bin" / name for name in ("factory", "factoryd"))
    _, release = verify_installed_pair(installed, install, identities, result)

    with socket.socket() as grpc, socket.socket() as http:
        grpc.bind(("127.0.0.1", 0))
        http.bind(("127.0.0.1", 0))
        port = str(grpc.getsockname()[1])
        http_port = str(http.getsockname()[1])
    fixture = work / "fixture"
    fixture_pair = result(cli, "fixture", "--dir", fixture, "--port", port, "--object-format", "sha256",
                          "--project-mode", "separate")
    client = [temporal, "--disable-config-env", "--disable-config-file"]
    admin = [*client, "--address", "127.0.0.1:" + port, "operator", "namespace"]
    server = [*client, "server", "start-dev", "--ip", "127.0.0.1", "--port", port, "--http-port", http_port, "--headless",
              "--db-filename", work / "temporal.sqlite"]
    completed, owned, checkpoints = [], [], []
    report = {"source_binaries": identities, "installed_binaries_verified": True}
    if release is not None:
        report["release_generation"] = release
    with ExitStack() as processes:
        socket_root = None
        if owner_check:
            socket_root = Path(processes.enter_context(tempfile.TemporaryDirectory(prefix="fa-owner-", dir="/tmp"))).resolve()
            socket_root.chmod(0o711)
        engine = processes.enter_context(service(server, work, env, "temporal"))
        wait_for_temporal(engine, run, admin)
        run(*admin, "update", "--namespace", "default", "--retention", "72h")
        pollers = processes.enter_context(ExitStack())
        pending = []
        for target in ("a", "b"):
            enrollment = fixture / f"enrollment-{target}.json"
            receipt = fixture / f"receipt-{target}.json"
            scope = ["--enrollment", enrollment, "--receipt", receipt]
            if check_doctor:
                expected = json.loads(enrollment.read_bytes())
                before = result(cli, "doctor", "--enrollment", enrollment)
                check_readiness(before, expected, installed_id, identities, "unclaimed")
            info = result(cli, "enroll", *scope)
            require(info["installation_id"] == installed_id, "enrollment belongs to a different installation")
            if check_doctor:
                after = result(cli, "doctor", "--enrollment", enrollment)
                check_readiness(after, expected, installed_id, identities, "matching-claim")
                require(before["namespace_id"] == after["namespace_id"], "Temporal namespace changed during enrollment")
                report.setdefault("doctor", {})[target] = [before["ownership"], after["ownership"]]
            command = [daemon, "--enrollment", enrollment]
            owner_socket = None
            if socket_root is not None:
                owner_dir = socket_root / target
                owner_dir.mkdir(mode=0o700)
                owner_socket = owner_dir / "owner.sock"
                command.extend(["--operator-socket", owner_socket, "--operator-receipt", receipt])
            poller = pollers.enter_context(service(command, work, env, "poller-" + target))
            if owner_socket is not None:
                deadline = time.monotonic() + 15
                while True:
                    try:
                        owner_socket_identity(owner_socket)
                        break
                    except (FileNotFoundError, ValueError):
                        require(poller.poll() is None and time.monotonic() < deadline,
                                f"installed owner socket did not start privately for repository {target}")
                        time.sleep(.1)
            manifest = fixture / f"manifest-{target}.json"
            task = [*scope, "--manifest", manifest]
            admitted = result(cli, "submit", *task)
            pending.append((target, poller, task, admitted, owner_socket, manifest))

        deadline = time.monotonic() + 55
        for target, poller, task, admitted, owner_socket, manifest in pending:
            while True:
                status = result(cli, "status", *task)
                if status["state"] == "SUCCEEDED":
                    break
                require(poller.poll() is None and time.monotonic() < deadline,
                        f"installed fixture {target} did not complete ({status['state']})")
                time.sleep(.4)
            evidence = result(cli, "evidence", *task)
            require(status["run"] == admitted["run"] == evidence["run"] and status["scope"] == evidence["scope"]
                    and evidence["scope"]["repository_id"] == "repo-" + target
                    and evidence["scope"]["project_id"] == "fixture-project-" + target
                    and evidence["message"] == "Synthetic fixture result", "evidence differs from the submitted task")
            completed.append(evidence)
            if owner_socket is not None:
                owned.append((owner_socket, manifest, status))
            if check_reinstall:
                checkpoint = work / f"checkpoint-{target}.json"
                checkpoint.write_text(json.dumps(status), encoding="utf-8")
                checkpoint.chmod(0o600)
                checkpoints.append((target, [*task, "--checkpoint", checkpoint], status))
        if owned:
            before = owner_readback(result, cli, owned)
            sockets = {"uid": os.geteuid(), "private_socket_parent_mode": "0700", "socket_mode": "0600",
                       "listed_and_inspected": [{"scope": status["scope"], "run": status["run"]}
                                               for _, _, status in owned]}
            if check_other_user:
                sockets["other_user"] = probe_other_user(socket_root, [path for path, _, _ in owned])
                require(owner_readback(result, cli, owned) == before,
                        "owner status, work list or socket changed after the unprivileged probe")
                sockets["owner_readback_unchanged"] = True
            report["owner_socket"] = sockets
        exports = []
        if check_console:
            command = [cli, "gui"]
            for path, manifest, _ in owned:
                command.extend(["--socket", path, "--evidence-manifest", manifest])
            with service(command, work, env, "console", pipe_output=True) as console:
                report["console"] = console_readback(console, result, cli, owned, work, exports)
        if check_reinstall:
            pollers.close()
            check_restore(result, cli, checkpoints)
    first, second = completed
    require(first["task_id"] == second["task_id"] and first["run"] != second["run"], "repository work was not isolated")
    report["separate_project_runs"] = len(completed)
    if check_reinstall:
        require(engine.returncode == 0, "original Temporal process did not shut down cleanly")
        database = work / "temporal.sqlite"
        database_digest = file_hash(database)
        git_directories = [Path(item["repository"]) / ".git" for item in fixture_pair["repositories"]]
        git_identities = [path.stat() for path in git_directories]
        saved = work.with_name("saved-evaluation")
        if check_console:
            external = work.with_name("reviews")
            save_review_archive(work / "reviews", exports)
            save_review_archive(external, exports)
        move_evaluation(work, saved)
        require(not os.path.lexists(work) and not cli.exists(), "the parked evaluation still exposes its original launchers")
        work.mkdir(mode=0o700)
        home.mkdir(mode=0o700)
        fresh = install_pair()
        if check_console:
            require(not os.path.lexists(work / "reviews"), "fresh installation inherited review records")
            verify_review_archive(external, exports)
        verify_installed_pair(installed, fresh, identities, result)
        require(fresh["installation_id"] != installed_id and not fixture.exists() and not database.exists(),
                "the clean reinstall inherited state from the parked evaluation")
        move_evaluation(work, work.with_name("fresh-evaluation"))
        move_evaluation(saved, work)
        require(file_hash(database) == database_digest and
                all(os.path.samestat(expected, path.stat()) for path, expected in zip(git_directories, git_identities, strict=True)),
                "the recovered SQLite database or original Git directories changed")
        _, recovered_release = verify_installed_pair(installed, install, identities, result)
        require(recovered_release == release, "the original release selection changed during recovery")
        with service(server, work, env, "temporal-recovered") as engine:
            wait_for_temporal(engine, run, admin)
            check_restore(result, cli, checkpoints)
        require(engine.returncode == 0, "restored Temporal process did not shut down cleanly")
        report["reinstall"] = {"original_launchers_absent": True, "fresh_install_identity_distinct": True,
                               "original_release_and_git_identity_preserved": True, "cold_restored_runs": len(checkpoints)}
        if check_console:
            verify_review_archive(work / "reviews", exports)
            verify_review_archive(external, exports)
            report["reinstall"].update(restored_review_exports=len(exports), external_review_exports=len(exports))
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sources = parser.add_mutually_exclusive_group(required=True)
    sources.add_argument("--archive", type=Path)
    sources.add_argument("--factory-bin", type=Path, help="directory with source-built factory and factoryd")
    parser.add_argument("--sha256", help="expected archive SHA-256 from the build or verified attestation")
    parser.add_argument("--temporal", type=Path, required=True)
    parser.add_argument("--check-owner-socket", action="store_true", help="exercise the installed owner socket for both scopes")
    parser.add_argument("--check-other-user", action="store_true",
                        help="also probe both owner sockets as nobody using noninteractive sudo")
    parser.add_argument("--check-console", action="store_true",
                        help="also exercise the installed browser console and its two scoped exports")
    parser.add_argument("--check-reinstall", action="store_true",
                        help="park the disposable evaluation, reinstall, and cold-restore the two original runs")
    parser.add_argument("--check-doctor", action="store_true",
                        help="verify installed readiness before and after each enrollment")
    args = parser.parse_args()
    if bool(args.archive) != bool(args.sha256):
        parser.error("--sha256 is required with --archive and unused with --factory-bin")
    temporal = args.temporal.resolve(strict=True)
    options = {"check_owner_socket": args.check_owner_socket, "check_other_user": args.check_other_user,
               "check_console": args.check_console, "check_reinstall": args.check_reinstall,
               "check_doctor": args.check_doctor}
    with tempfile.TemporaryDirectory(prefix="factory-install-") as tmp:
        work = Path(tmp).resolve()
        if args.archive:
            report = check(args.archive.resolve(strict=True), args.sha256, temporal, work, **options)
        else:
            report = check_install(args.factory_bin.resolve(strict=True), temporal, work, **options)
        print(json.dumps(report))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, tarfile.TarError, subprocess.SubprocessError) as err:
        print(str(err), file=sys.stderr)
        if isinstance(err, subprocess.CalledProcessError):
            print(err.stderr, file=sys.stderr)
        raise SystemExit(1)
