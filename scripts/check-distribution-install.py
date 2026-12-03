"""Exercise the downloaded macOS arm64 binaries with two disposable repositories."""
import argparse
from contextlib import ExitStack, contextmanager
import hashlib
import json
import os
from pathlib import Path
import platform
import socket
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


def check(archive, expected, temporal, work):
    require((platform.system(), platform.machine()) == ("Darwin", "arm64"), "requires macOS arm64")
    package = work / "package"
    package.mkdir()
    with archive.open("rb") as stream:
        require(hashlib.file_digest(stream, "sha256").hexdigest() == expected, "archive checksum differs")
        stream.seek(0)
        with tarfile.open(fileobj=stream, mode="r:gz") as entries:
            require(all(entry.isdir() or entry.isfile() for entry in entries.getmembers()), "unexpected archive member")
            entries.extractall(package, filter="data")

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
    raw = package / "bin"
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
        archived = file_hash(raw / binary.name)
        require(file_hash(executable) == archived, "installed executable differs from archive")
        if generation is not None:
            require(status[binary.name + "_sha256"] == archived, "release status differs from archive")

    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = str(sock.getsockname()[1])
    fixture = work / "fixture"
    result(cli, "fixture", "--dir", fixture, "--port", port, "--object-format", "sha256", "--project-mode", "separate")
    client = [temporal, "--disable-config-env", "--disable-config-file"]
    admin = [*client, "--address", "127.0.0.1:" + port, "operator", "namespace"]
    server = [*client, "server", "start-dev", "--ip", "127.0.0.1", "--port", port, "--headless",
              "--db-filename", work / "temporal.sqlite"]
    completed = []
    with ExitStack() as processes:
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
            poller = processes.enter_context(service([daemon, "--enrollment", enrollment], work, env, "poller-" + target))
            task = [*scope, "--manifest", fixture / f"manifest-{target}.json"]
            admitted = result(cli, "submit", *task)
            pending.append((target, poller, task, admitted))

        deadline = time.monotonic() + 55
        for target, poller, task, admitted in pending:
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
    first, second = completed
    require(first["task_id"] == second["task_id"] and first["run"] != second["run"], "repository work was not isolated")
    return {"archive_sha256": expected, "installed_binaries_verified": True, "separate_project_runs": len(completed)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", type=Path, required=True)
    parser.add_argument("--sha256", required=True, help="expected SHA-256 from the build or verified attestation")
    parser.add_argument("--temporal", type=Path, required=True)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="factory-install-") as tmp:
        print(json.dumps(check(args.archive.resolve(strict=True), args.sha256, args.temporal.resolve(strict=True),
                               Path(tmp).resolve())))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, tarfile.TarError, subprocess.SubprocessError) as err:
        print(str(err), file=sys.stderr)
        if isinstance(err, subprocess.CalledProcessError):
            print(err.stderr, file=sys.stderr)
        raise SystemExit(1)
