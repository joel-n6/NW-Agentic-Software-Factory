"""Load only public Developer ID selectors from the user's private build settings."""
import json
import os
from pathlib import Path
import re
import stat
import sys


def unique(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate field")
    return obj


def selectors(path, checkout):
    if not path.is_absolute() or path.resolve().is_relative_to(checkout.resolve()):
        raise ValueError("settings must be outside the checkout")
    parent = path.parent.stat()
    if parent.st_uid != os.geteuid() or parent.st_mode & 0o077:
        raise ValueError("expected a private directory")
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(fd)
        if (not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or
                info.st_uid != os.geteuid() or info.st_mode & 0o077 or info.st_size > 1024):
            raise ValueError("expected a private file")
        data = json.loads(stream.read(1025), object_pairs_hook=unique)
    if not isinstance(data, dict) or set(data) != {"team_id", "certificate_sha1"}:
        raise ValueError("unexpected fields")
    team, fingerprint = data["team_id"], data["certificate_sha1"]
    if not re.fullmatch("[A-Z0-9]{10}", team) or not re.fullmatch("[A-Fa-f0-9]{40}", fingerprint):
        raise ValueError("invalid selector")
    return team, fingerprint


if __name__ == "__main__":
    default = Path.home() / "Library/Application Support/NW Agentic Software Factory/service-signing.local.json"
    try:
        print(*selectors(Path(os.environ.get("FACTORY_SIGNING_SETTINGS", default)),
                         Path(__file__).resolve().parents[1]))
    except (OSError, ValueError, TypeError):
        sys.exit("Provide private service signing settings outside the checkout. See the migration guide.")
