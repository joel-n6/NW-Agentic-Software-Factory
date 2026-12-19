"""Read-only evidence for the macOS broker enrollment and reboot trial."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import plistlib
import re
import stat
import subprocess
import uuid

LABEL = "org.nwagentic.software-factory.credential-broker"
ACCOUNT = "nwfactorybroker"
BASE = Path("/Library/Application Support/NW Agentic Software Factory/Broker")
DAEMON = Path("/Library/LaunchDaemons") / (LABEL + ".plist")
BROKER = BASE / "factory-credential-broker"
HELPER = BASE / "factory-openai-connect"
ENV = {"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL": "C"}


def require(condition, message):
    if not condition:
        raise ValueError(message)


def command(*args):
    return subprocess.run(args, capture_output=True, text=True, env=ENV, timeout=12)


def read_command(*args):
    result = command(*args)
    require(result.returncode == 0, f"{Path(args[0]).name} could not verify the local installation")
    return result.stdout.strip()


def digest_pin(value):
    require(re.fullmatch(r"[a-f0-9]{64}", value), "use independently approved SHA-256 pins")
    return value


def verify_file(path, expected, protected=False):
    require(path.is_absolute(), "use absolute artifact paths")
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as source:
        info = os.fstat(source.fileno())
        require(stat.S_ISREG(info.st_mode), "expected a regular file for the approved artifact")
        if protected:
            require(info.st_uid == 0 and info.st_nlink == 1 and not info.st_mode & 0o022,
                    "installed broker artifacts must be protected by root")
        # Apple Command Line Tools can ship Python 3.9, before file_digest.
        digest = hashlib.sha256()
        while chunk := source.read(128 * 1024):
            digest.update(chunk)
        actual = digest.hexdigest()
    require(actual == expected, "an installed artifact differs from its independently approved digest")
    return actual


def launch_property(state, name):
    matches = re.findall(r"(?m)^\t" + re.escape(name) + r" = ([^\n]+)$", state)
    require(len(matches) == 1, f"launchd {name} is unconfirmed")
    return matches[0]


def current_launch(state, broker_uid):
    require(launch_property(state, "path") == str(DAEMON) and
            launch_property(state, "type") == "LaunchDaemon" and
            launch_property(state, "state") == "running" and
            launch_property(state, "program") == str(BROKER) and
            launch_property(state, "domain") == "system" and
            launch_property(state, "username") == ACCOUNT,
            "expected the running system broker under its dedicated account")
    pid = int(launch_property(state, "pid"))
    runs = int(launch_property(state, "runs"))
    require(pid > 1 and runs > 0, "expected a live broker launch")
    process = read_command("/bin/ps", "-p", str(pid), "-o", "uid=,comm=").split(maxsplit=1)
    require(process == [str(broker_uid), str(BROKER)], "broker process identity differs from launchd")
    return {"pid": pid, "runs": runs}


def settings_readiness(factory, directory, connection):
    settings = json.loads(read_command(str(factory), "settings", "show", "--settings", str(directory)))
    revision = digest_pin(settings["revision"])
    record = next((item for item in settings["config"]["connections"] if item["id"] == connection), {})
    require(record.get("enabled") is True and record.get("route_id") == "openai-codex-funded-broker" and
            record.get("credential_ref") == "macos-broker:openai", "expected an enabled OpenAI broker connection")
    report = json.loads(read_command(str(factory), "settings", "check", "--settings", str(directory),
                                     "--revision", revision, "--connection", connection))
    require(report["local_status"] == "keychain-readable" and report["revision"] == revision and
            report["connection_id"] == connection,
            "the authenticated broker could not read the exact saved connection")
    return revision


def reviewed_handoffs(factory, inputs):
    """Bind only verified deliveries, never arbitrary files or an empty directory."""
    records = {}
    projects = set()
    for paths in inputs:
        require(all(path.is_absolute() for path in paths), "use absolute review recovery paths")
        flags = ("--enrollment", "--receipt", "--manifest", "--checkpoint", "--candidate-root")
        options = [part for flag, path in zip(flags, paths) for part in (flag, str(path))]
        try:
            saved = json.loads(read_command(str(factory), "restore-check", *options))
            project = saved["scope"]["project_id"]
            require(isinstance(project, str) and project.strip(), "missing project")
            projects.add(project)
            progress = saved["delivery"]
            call = progress["call"]
            decision = call["decision"]
            identity = (saved["run"]["workflow_id"], saved["run"]["run_id"])
            require(saved["state"] == progress["state"] == "SUCCEEDED" and
                    call["stage"] == "handoff" and decision["action"] == "approve" and
                    decision["run"] == saved["run"] and all(identity),
                    "expected an approved handoff")
            digest_pin(decision["findings_sha256"])
            require(identity not in records, "duplicate handoff")
            canonical = json.dumps(saved, sort_keys=True, separators=(",", ":")).encode()
            records[identity] = hashlib.sha256(canonical).hexdigest()
        except (KeyError, TypeError, ValueError, OSError, subprocess.SubprocessError):
            raise ValueError("could not verify a distinct retained review and handoff") from None
    require(records, "no retained reviews selected")
    return {"count": len(records), "projects": len(projects),
            "sha256": hashlib.sha256("".join(sorted(records.values())).encode()).hexdigest()}


def observe(args):
    require(platform.system() == "Darwin" and platform.machine() == "arm64", "requires macOS arm64")
    artifacts = {
        "broker": verify_file(BROKER, args.broker_sha256, protected=True),
        "helper": verify_file(HELPER, args.helper_sha256, protected=True),
        "launch_daemon": verify_file(DAEMON, args.daemon_sha256, protected=True),
        "factory": verify_file(args.factory, args.factory_sha256),
    }
    for path in (BROKER, HELPER):
        read_command("/usr/bin/codesign", "--verify", "--strict", str(path))
    manifest = plistlib.loads(DAEMON.read_bytes())
    require(manifest.get("Label") == LABEL and manifest.get("RunAtLoad") is True and
            manifest.get("UserName") == ACCOUNT and
            manifest.get("ProgramArguments") in ([str(BROKER), "serve"], [str(BROKER), "serve-system"]),
            "approved service does not start the dedicated broker at boot")
    uid = int(read_command("/usr/bin/id", "-u", ACCOUNT))
    require(uid > 0 and os.geteuid() != 0 and os.getuid() == os.geteuid() and
            (BASE / "controller.uid").read_text() == f"{os.geteuid()}\n" and
            (BASE / "keychain.mode").read_text() == "system\n",
            "run the check from the enrolled controller account against a System Keychain installation")
    boot = str(uuid.UUID(read_command("/usr/sbin/sysctl", "-n", "kern.bootsessionuuid")))
    gui = command("/bin/launchctl", "print", f"gui/{uid}")
    require(gui.returncode != 0 and f"Could not find domain for user gui: {uid}" in gui.stderr.splitlines(),
            "the dedicated broker GUI session is still active or cannot be verified")
    launch = current_launch(read_command("/bin/launchctl", "print", f"system/{LABEL}"), uid)
    reviews = reviewed_handoffs(args.factory, args.review_handoff) if args.review_handoff else None
    revision = settings_readiness(args.factory, args.settings, args.connection)
    require(launch == current_launch(read_command("/bin/launchctl", "print", f"system/{LABEL}"), uid),
            "broker launch changed during the readiness check")
    result = {"schema_version": 1, "boot_session": boot, "broker_uid": uid, "controller_uid": os.geteuid(),
              "connection": args.connection, "settings_revision": revision, "artifacts": artifacts,
              "launch": launch, "broker_gui_domain_absent": True, "local_status": "keychain-readable"}
    if reviews:
        result["review_handoffs"] = reviews
    return result


def compare(before, after):
    require(isinstance(before, dict) and before.get("schema_version") == 1 and before.get("broker_gui_domain_absent") is True and
            before.get("local_status") == "keychain-readable" and before.get("stage") == "before",
            "the baseline has no verified pre-reboot observation")
    require(str(uuid.UUID(before["boot_session"])) != after["boot_session"], "the Mac has not rebooted since the baseline")
    for field in ("broker_uid", "controller_uid", "connection", "settings_revision", "artifacts"):
        require(before[field] == after[field], f"{field} changed since the baseline")
    if "review_handoffs" in before or "review_handoffs" in after:
        prior = before.get("review_handoffs")
        require(isinstance(prior, dict) and type(prior.get("count")) is int and prior["count"] > 0 and
                type(prior.get("projects")) is int and 0 < prior["projects"] <= prior["count"] and
                prior == after.get("review_handoffs"), "retained review set changed since the baseline")
        digest_pin(prior["sha256"])
    require(after["launch"]["runs"] == 1, "the broker restarted after its first start on this boot")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--factory", required=True, type=Path)
    parser.add_argument("--settings", required=True, type=Path)
    parser.add_argument("--connection", default="openai")
    for name in ("factory", "broker", "helper", "daemon"):
        parser.add_argument(f"--{name}-sha256", required=True)
    parser.add_argument("--review-handoff", type=Path, action="append", nargs=5,
                        metavar=("ENROLLMENT", "RECEIPT", "MANIFEST", "CHECKPOINT", "CANDIDATE_ROOT"),
                        help="repeat for each approved delivery to verify against retained history")
    parser.add_argument("--before", type=Path, help="compare to this pre-reboot receipt")
    args = parser.parse_args()
    try:
        for name in ("factory", "broker", "helper", "daemon"):
            digest_pin(getattr(args, f"{name}_sha256"))
        require(args.settings.is_absolute(), "use the persistent absolute Settings path")
        current = observe(args)
        if args.before:
            with args.before.open("rb") as baseline:
                data = baseline.read(16385)
            require(len(data) <= 16384, "the baseline receipt exceeds its size limit")
            before = json.loads(data)
            compare(before, current)
        current["stage"] = "after" if args.before else "before"
        print(json.dumps(current, indent=2))
    except (KeyError, OSError, ValueError, subprocess.SubprocessError, TypeError) as exc:
        parser.exit(1, f"broker boot verification failed: {exc}\n")


if __name__ == "__main__":
    main()
