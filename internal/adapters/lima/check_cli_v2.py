"""Capture bounded stdout and exit status from separate confined CLI processes."""

import base64
import json
import os
import socket
import subprocess
import sys

MAX_STDOUT = 256


def observe(program, case):
    # The child never inherits the frame writer's stdout or other descriptors.
    argv = [sys.executable, "-I", "-B", "-S", program, *(case["args"] or [])]
    with subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, close_fds=True) as child:
        try:
            child.stdin.write(case["stdin"].encode("utf-8"))
            child.stdin.flush()
        except BrokenPipeError:
            pass
        try:
            child.stdin.close()
        except BrokenPipeError:
            pass
        stdout = child.stdout.read(MAX_STDOUT + 1)
        if len(stdout) > MAX_STDOUT:
            child.kill()
            child.wait()
            return {"failure": "stdout_limit", "observed_bytes": len(stdout)}
        code = child.wait()
        if not 0 <= code <= 255:
            return None
    return {"exit": code, "stdout": base64.b64encode(stdout).decode("ascii")}


def collect(request):
    outputs = []
    for case in request["cases"]:
        result = observe(request["program"], case)
        if result is None or "failure" in result:
            return result
        outputs.append(result)
    return outputs


def main():
    if (len(sys.argv) != 3 or os.getuid() in (0, int(sys.argv[1]))
            or any(os.path.exists(path) for path in
                   ("/proc/1", "/home/factoryworker", "/run/systemd/private", "/var/lib/factory-worker"))
            or not os.statvfs("/fixture").f_flag & os.ST_RDONLY
            or set(os.environ) != {"HOME", "PATH", "LC_ALL"}):
        return 2
    try:
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    except OSError:
        pass
    else:
        sock.close()
        return 2

    request = json.loads(base64.b64decode(sys.argv[2], validate=True))
    result = collect(request)
    if result is None:
        return 2
    print(json.dumps(result, separators=(",", ":")), flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
