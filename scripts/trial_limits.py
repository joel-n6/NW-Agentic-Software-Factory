"""Bound public trial inputs and collect child output without unbounded buffers."""
import os
import selectors
import signal
import stat
import subprocess
import tempfile
import time


def read_regular(path, limit):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_size > limit:
            raise ValueError("invalid or oversized trial file")
        data = stream.read(limit + 1)
        if len(data) > limit or len(data) != info.st_size:
            raise ValueError("trial file changed during read")
        return data


def bounded(command, *, timeout, payload=b"", limit=8192, guard=None, **options):
    # Only public prompts or public verifier inputs go to stdin.
    with tempfile.TemporaryFile() as source, selectors.DefaultSelector() as selector:
        source.write(payload)
        source.seek(0)
        if guard is not None:
            remaining = guard()
            if remaining is not None:
                if remaining <= 0:
                    raise ValueError("expired before launch")
                timeout = min(timeout, remaining)
        until = time.monotonic() + timeout
        proc = subprocess.Popen(command, **options, start_new_session=True, stdin=source,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            out, err = bytearray(), bytearray()
            selector.register(proc.stdout, selectors.EVENT_READ, (out, limit))
            selector.register(proc.stderr, selectors.EVENT_READ, (err, 65536))
            while selector.get_map():
                remaining = until - time.monotonic()
                if remaining <= 0:
                    raise subprocess.TimeoutExpired(command, timeout)
                for key, _ in selector.select(remaining):
                    buf, cap = key.data
                    chunk = os.read(key.fd, min(16384, cap - len(buf) + 1))
                    if not chunk:
                        selector.unregister(key.fd)
                    elif len(buf) + len(chunk) > cap:
                        raise ValueError("child output limit exceeded")
                    else:
                        buf.extend(chunk)
            status = proc.wait(timeout=max(0, until - time.monotonic()))
            return subprocess.CompletedProcess(command, status, bytes(out), bytes(err))
        except BaseException:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            proc.wait()
            raise
        finally:
            proc.stdout.close()
            proc.stderr.close()
