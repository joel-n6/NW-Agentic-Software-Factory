"""Run candidate code in its own confined process and emit only observed values."""

import base64
import json
import os
import runpy
import socket
import sys


def main():
    if (len(sys.argv) != 3 or os.getuid() in (0, int(sys.argv[1]))
            or any(os.path.exists(path) for path in ("/proc/1", "/home/factoryworker", "/run/systemd/private", "/var/lib/factory-worker"))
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
    inputs = json.loads(base64.b64decode(sys.argv[2], validate=True))
    evaluate = runpy.run_path("/fixture/percent.py")["clamp_percent"]
    print(json.dumps([evaluate(value) for value in inputs], separators=(",", ":")))
    return 0


if __name__ == "__main__":
    sys.exit(main())
