"""Verify the CLI and daemon selected by the factory installer in a fixture."""

import hashlib
import os
from pathlib import Path
import re
import stat


PROGRAMS = ("factory", "factoryd")
DIGEST = re.compile(r"[0-9a-f]{64}")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def is_digest(value):
    return isinstance(value, str) and DIGEST.fullmatch(value) is not None


def binary_digest(path):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and os.access(path, os.X_OK),
            f"expected a regular installed executable: {path.name}")
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as stream:
        observed = os.fstat(stream.fileno())
        require(os.path.samestat(info, observed), f"installed executable changed during lookup: {path.name}")
        return hashlib.file_digest(stream, "sha256").hexdigest()


def verify_installed_pair(root, installation, expected, result):
    """Return measured executable hashes and optional release status."""
    installation_id = installation.get("installation_id")
    generation = installation.get("generation_sha256")
    require(is_digest(installation_id) and (generation is None or is_digest(generation)),
            "installer returned an invalid installation or release generation")
    bin_dir = root / "bin"
    require(root == root.resolve(strict=True) and stat.S_ISDIR(bin_dir.lstat().st_mode),
            "installation does not have a canonical bin directory")
    launchers = {name: bin_dir / name for name in PROGRAMS}
    require(all(installation.get(name) == str(path) for name, path in launchers.items()),
            "installer returned an unexpected launcher path")
    require(all(is_digest(expected.get(name)) for name in PROGRAMS),
            "expected checksums for the CLI and daemon")

    selection = bin_dir / "current"
    selected = Path("releases") / generation if generation is not None else None
    if selected is not None:
        require(selection.is_symlink() and selection.readlink() == selected,
                "current release path differs from the installed generation")
        active = bin_dir / selected
        require(active.resolve(strict=True) == active and stat.S_ISDIR(active.lstat().st_mode),
                "selected release is not a canonical directory")

    measured = {}
    for name, launcher in launchers.items():
        if selected is None:
            target = Path(f"{name}-{installation_id}-{expected[name]}")
            require(launcher.is_symlink() and launcher.readlink() == target,
                    f"flat installation alias differs from its selected input: {name}")
            payload = bin_dir / target
        else:
            require(stat.S_ISREG(launcher.lstat().st_mode) and os.access(launcher, os.X_OK),
                    f"expected a regular installed launcher: {name}")
            payload = active / (name + "-v2")
        measured[name] = binary_digest(payload)
        require(measured[name] == expected[name], f"installed executable differs from its selected input: {name}")

    if selected is None:
        return measured, None
    status = result(launchers["factory"], "release", "status", "--root", root)
    require(status.get("generation_sha256") == generation and status.get("installation_id") == installation_id
            and selection.readlink() == selected, "selected release differs from the installed generation")
    require(all(status.get(name + "_sha256") == measured[name] for name in PROGRAMS),
            "release status differs from its selected inputs")
    return measured, {**status, "selection_target": str(selected)}
