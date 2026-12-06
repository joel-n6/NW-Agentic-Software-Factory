#!/bin/bash
# Build this optional macOS component separately from the portable Go CLI archive.
set -euo pipefail
if [[ $# != 1 || $1 != /* || $(uname -sm) != "Darwin arm64" ]]; then
    echo "Supply a new absolute output path on macOS arm64." >&2
    exit 1
fi
# Establish a path that only this build user and trusted system administrators
# can rename or modify. Walk from / down so each next lookup is protected.
output=$(/usr/bin/python3 -I -S - "$1" <<'PY'
import os
from pathlib import Path
import re
import stat
import subprocess
import sys

requested = sys.argv[1]
if any(ord(char) < 32 or ord(char) == 127 for char in requested) or requested.rsplit("/", 1)[1] in ("", ".", ".."):
    sys.exit("Supply a new absolute output file path.")
parent = Path(requested).parent.resolve(strict=True)
uid = os.geteuid()
for part in reversed((parent, *parent.parents)):
    info = part.lstat()
    # A root-owned sticky ancestor protects the next checked directory entry
    # (for instance a user-owned workspace inside /private/tmp).
    sticky_ancestor = part != parent and info.st_uid == 0 and info.st_mode & stat.S_ISVTX
    if (any(ord(char) < 32 or ord(char) == 127 for char in str(part))
            or not stat.S_ISDIR(info.st_mode) or info.st_uid not in (0, uid)
            or (info.st_mode & 0o022 and not sticky_ancestor)):
        sys.exit("Broker output needs a directory protected from other accounts.")
    listing = subprocess.check_output(["/bin/ls", "-lde", str(part)], env={"LC_ALL": "C"}).splitlines()[1:]
    if any(not re.fullmatch(rb"\s*\d+: (?:user|group):[^ \t]+ deny [a-z_,]+", row) for row in listing):
        sys.exit("Broker output ancestors must have no extended allow permissions.")
path = parent / Path(requested).name
if os.path.lexists(path):
    sys.exit("Supply a new absolute output file path.")
print(path)
PY
)
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d "$(dirname "$output")/.broker-build.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
(
    cd "$repo"
    GOENV=off GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
        go build -trimpath -buildvcs=true -mod=readonly -o "$work/factory-credential-broker" ./cmd/factory-credential-broker
)
/usr/bin/codesign --force --sign "${FACTORY_BROKER_SIGN_IDENTITY:--}" --options runtime \
    --identifier org.nwagentic.software-factory.credential-broker "$work/factory-credential-broker"
/usr/bin/codesign --verify --strict "$work/factory-credential-broker"
chmod 0755 "$work/factory-credential-broker"
/usr/bin/python3 -I -S -c 'import os, sys; os.link(sys.argv[1], sys.argv[2], follow_symlinks=False)' \
    "$work/factory-credential-broker" "$output"
/usr/bin/shasum -a 256 "$output"
