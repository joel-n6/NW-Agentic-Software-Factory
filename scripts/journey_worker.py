"""One signed-in desktop exchange with the independent #156 service account."""
import argparse
import base64
import ctypes
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import pwd
import runpy
import socket
import stat
import sys
import time

D = runpy.run_path(str(Path(__file__).with_name("journey_dispatch.py")))
SOCKET = Path("/private/var/run/nwaf-journey/worker.sock")


def peer_uid(conn):
    if sys.platform != "darwin":
        raise ValueError("macOS service required")
    uid, gid = ctypes.c_uint(), ctypes.c_uint()
    if ctypes.CDLL(None).getpeereid(conn.fileno(), ctypes.byref(uid), ctypes.byref(gid)):
        raise ValueError("unknown controller")
    return uid.value


def exchange(stream, job, root, raw):
    pin = D["digest"](raw)
    stream.write(raw + b"\n")
    stream.flush()
    if stream.readline(128) != f"dispatch {pin}\n".encode():
        raise ValueError("controller did not admit this job")

    def authorize(expected):
        if expected != pin:
            return False
        stream.write(f"guard {pin}\n".encode())
        stream.flush()
        return stream.readline(128) == b"continue\n"

    if D["dispatch"](job, root, pin, authorize=authorize) != "verified_local_proposal":
        raise ValueError("no verified proposal")
    files = {"claim": "claimed", "candidate": "candidate", "result": "result"}
    report = {key: base64.b64encode(D["read"](job / (name + ".json"), 16384)).decode()
              for key, name in files.items()}
    stream.write(json.dumps(report).encode() + b"\n")
    stream.flush()


def prepare(job, root, base, epoch, issue):
    """Freeze public inputs. Only a separate signed policy can activate the digest."""
    uid = os.getuid()
    if (not uid or uid != os.geteuid() or job.is_relative_to(root) or job.resolve() != job
            or root.resolve() != root or D["digest"](issue) != D["J"]["CRITERIA"]):
        raise ValueError("invalid enrollment inputs")
    D["check_base"](root, base)
    start = datetime.now(timezone.utc).replace(microsecond=0)
    window = [t.strftime("%Y-%m-%dT%H:%M:%SZ") for t in (start, start + timedelta(hours=24))]
    identity = D["identity"](job, root, base, uid, D["QUEUE"]["boot_id"](), epoch, *window)
    job.mkdir(mode=0o700)
    with (job / "issue.txt").open("xb") as stream:
        stream.write(issue)
        stream.flush()
        os.fsync(stream.fileno())
    pin = D["J"]["ONCE"]["record"](job / "admission.json", identity)
    return dict(epoch=epoch, issued_at=window[0], expires_at=window[1],
                operator_uid=uid, admission_sha256=pin)


def serve(job, root, service, pin):
    uid = os.getuid()
    folder = SOCKET.parent.lstat()
    if (not uid or uid != os.geteuid() or service <= 0 or service == uid
            or not stat.S_ISDIR(folder.st_mode) or folder.st_uid != uid
            or folder.st_gid != pwd.getpwuid(service).pw_gid or stat.S_IMODE(folder.st_mode) != 0o710):
        raise ValueError("invalid worker identities or directory")
    raw = D["read"](job / "admission.json", 16384)
    if D["digest"](raw) != pin or b"\n" in raw or os.path.lexists(job / "claimed.json"):
        raise ValueError("admission unavailable")
    deadline = datetime.fromisoformat(json.loads(raw)["expires"]).timestamp()
    if not 0 < deadline - time.time() <= 86400:
        raise ValueError("invalid enrollment window")
    # Readiness can be retried only before connecting to the controller.
    if D["QUEUE"]["console_user"]() != uid or not D["QUEUE"]["ready"](
            D["J"]["WORKER"], guard=lambda: deadline - time.time()):
        raise ValueError("login or subscription unavailable")
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener:
        listener.bind(str(SOCKET))
        try:
            if SOCKET.lstat().st_gid != folder.st_gid:
                raise ValueError("socket group changed")
            SOCKET.chmod(0o660)
            listener.listen(2)
            while time.time() < deadline:
                listener.settimeout(max(0.01, deadline - time.time()))
                conn, _ = listener.accept()
                with conn:
                    if peer_uid(conn) != service:
                        continue
                    conn.settimeout(min(300, max(0.01, deadline - time.time())))
                    with conn.makefile("rwb") as stream:
                        return exchange(stream, job, root, raw)
            raise ValueError("expired")
        finally:
            SOCKET.unlink(missing_ok=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("job", type=Path)
    parser.add_argument("root", type=Path)
    commands = parser.add_subparsers(dest="operation", required=True)
    create = commands.add_parser("prepare")
    create.add_argument("base")
    create.add_argument("epoch")
    create.add_argument("issue", type=Path)
    worker = commands.add_parser("serve")
    worker.add_argument("service_uid", type=int)
    worker.add_argument("admission_sha256")
    args = parser.parse_args()
    if args.operation == "prepare":
        print(json.dumps(prepare(args.job, args.root, args.base, args.epoch, D["read"](args.issue, 4096))))
    else:
        serve(args.job, args.root, args.service_uid, args.admission_sha256)
