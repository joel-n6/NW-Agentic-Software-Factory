"""Exercise a macOS arm64 installation with two disposable repositories."""
import argparse
import errno
from contextlib import ExitStack, contextmanager
import hashlib
import json
import os
from pathlib import Path
import platform
import pwd
import socket
import stat
import subprocess
import sys
import tarfile
import tempfile
import time


def require(condition, message):
    if not condition:
        raise ValueError(message)


def file_hash(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


@contextmanager
def service(command, work, env, name):
    with (work / (name + ".log")).open("xb") as log:
        process = subprocess.Popen(command, env=env, cwd=work, stdout=log, stderr=log)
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


def check(archive, expected, temporal, work, *, check_owner_socket=False, check_other_user=False):
    require((platform.system(), platform.machine()) == ("Darwin", "arm64"), "requires macOS arm64")
    package = work / "package"
    package.mkdir()
    with archive.open("rb") as stream:
        require(hashlib.file_digest(stream, "sha256").hexdigest() == expected, "archive checksum differs")
        stream.seek(0)
        with tarfile.open(fileobj=stream, mode="r:gz") as entries:
            require(all(entry.isdir() or entry.isfile() for entry in entries.getmembers()), "unexpected archive member")
            entries.extractall(package, filter="data")
    report = check_install(package / "bin", temporal, work, check_owner_socket=check_owner_socket,
                           check_other_user=check_other_user)
    report.pop("source_binaries")
    return {"archive_sha256": expected, **report}


def check_install(raw, temporal, work, *, check_owner_socket=False, check_other_user=False):
    require((platform.system(), platform.machine()) == ("Darwin", "arm64"), "requires macOS arm64")
    owner_check = check_owner_socket or check_other_user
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

    require(run(temporal, "--version").stdout.startswith("temporal version 1.10.1 (Server 1.32.2,"),
            "requires Temporal CLI 1.10.1 with Server 1.32.2")
    installed = work / "installed"
    installed.mkdir(mode=0o700)
    identities = {}
    for name in ("factory", "factoryd"):
        source = raw / name
        require(stat.S_ISREG(source.lstat().st_mode) and os.access(source, os.X_OK),
                f"expected a regular executable: {name}")
        identities[name] = file_hash(source)
    install = result(raw / "factory", "install", "--root", installed, "--factoryd", raw / "factoryd")
    installed_id = install["installation_id"]
    cli, daemon = (installed / "bin" / name for name in ("factory", "factoryd"))
    generation = install.get("generation_sha256")
    if generation is not None:
        status = result(cli, "release", "status", "--root", installed)
        require(status["generation_sha256"] == generation and status["installation_id"] == installed_id,
                "selected release differs from the installed generation")
    for binary in (cli, daemon):
        executable = installed / "bin/current" / (binary.name + "-v2") if generation is not None else binary
        archived = identities[binary.name]
        require(file_hash(executable) == archived, "installed executable differs from archive")
        if generation is not None:
            require(status[binary.name + "_sha256"] == archived, "release status differs from archive")

    with socket.socket() as grpc, socket.socket() as http:
        grpc.bind(("127.0.0.1", 0))
        http.bind(("127.0.0.1", 0))
        port = str(grpc.getsockname()[1])
        http_port = str(http.getsockname()[1])
    fixture = work / "fixture"
    result(cli, "fixture", "--dir", fixture, "--port", port, "--object-format", "sha256", "--project-mode", "separate")
    client = [temporal, "--disable-config-env", "--disable-config-file"]
    admin = [*client, "--address", "127.0.0.1:" + port, "operator", "namespace"]
    server = [*client, "server", "start-dev", "--ip", "127.0.0.1", "--port", port, "--http-port", http_port, "--headless",
              "--db-filename", work / "temporal.sqlite"]
    completed, owned = [], []
    report = {"source_binaries": identities, "installed_binaries_verified": True}
    with ExitStack() as processes:
        socket_root = None
        if owner_check:
            socket_root = Path(processes.enter_context(tempfile.TemporaryDirectory(prefix="fa-owner-", dir="/private/tmp")))
            socket_root.chmod(0o711)
        engine = processes.enter_context(service(server, work, env, "temporal"))
        deadline = time.monotonic() + 30
        while run(*admin, "describe", "--namespace", "default", "--command-timeout", "1s", check=False).returncode:
            require(engine.poll() is None and time.monotonic() < deadline, "disposable Temporal failed to start")
            time.sleep(.3)
        run(*admin, "update", "--namespace", "default", "--retention", "72h")
        pending = []
        for target in ("a", "b"):
            enrollment = fixture / f"enrollment-{target}.json"
            receipt = fixture / f"receipt-{target}.json"
            scope = ["--enrollment", enrollment, "--receipt", receipt]
            info = result(cli, "enroll", *scope)
            require(info["installation_id"] == installed_id, "enrollment belongs to a different installation")
            command = [daemon, "--enrollment", enrollment]
            owner_socket = None
            if socket_root is not None:
                owner_dir = socket_root / target
                owner_dir.mkdir(mode=0o700)
                owner_socket = owner_dir / "owner.sock"
                command.extend(["--operator-socket", owner_socket, "--operator-receipt", receipt])
            poller = processes.enter_context(service(command, work, env, "poller-" + target))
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
    first, second = completed
    require(first["task_id"] == second["task_id"] and first["run"] != second["run"], "repository work was not isolated")
    report["separate_project_runs"] = len(completed)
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
    args = parser.parse_args()
    if bool(args.archive) != bool(args.sha256):
        parser.error("--sha256 is required with --archive and unused with --factory-bin")
    temporal = args.temporal.resolve(strict=True)
    options = {"check_owner_socket": args.check_owner_socket, "check_other_user": args.check_other_user}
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
