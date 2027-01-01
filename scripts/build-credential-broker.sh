#!/bin/bash
# Build this optional macOS component separately from the portable Go CLI archive.
set -euo pipefail
component=factory-credential-broker
broker_id=org.nwagentic.software-factory.credential-broker
build_tags=
if [[ ${1:-} == --service ]]; then
    if [[ $# != 3 || ! ${FACTORY_SERVICE_SIGN_IDENTITY:-} =~ ^[A-Fa-f0-9]{40}$ ||
          ! ${FACTORY_SERVICE_TEAM:-} =~ ^[A-Z0-9]{10}$ ]]; then
        echo "Supply a service, Developer ID Application certificate fingerprint, team and output path." >&2
        exit 1
    fi
    component=$2
    case "$component" in
        factoryd) role=publisher ;;
        factory-evidence-reader) role=evidence-reader ;;
        factory-review-service) role=review-service ;;
        factory-acceptance) role=acceptance-service ;;
        *) echo "Unknown service role." >&2; exit 1 ;;
    esac
    broker_id="org.nwagentic.software-factory.$role.developer-id"
    build_tags=nwaf_service_developer_id
    shift 2
elif [[ ${1:-} == --developer-id ]]; then
    shift
    if [[ -z ${FACTORY_BROKER_SIGN_IDENTITY:-} || $FACTORY_BROKER_SIGN_IDENTITY == - ]]; then
        echo "Select a Developer ID Application signing identity." >&2
        exit 1
    fi
    broker_id+=.developer-id
    build_tags=factory_developer_id
elif [[ ${1:-} == --connect ]]; then
    component=factory-openai-connect
    shift
fi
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
if [[ $component == factory-openai-connect ]]; then
    /usr/bin/clang -Wall -Wextra -Werror -Wno-deprecated-declarations -arch arm64 -fobjc-arc \
        -framework AppKit "$repo/cmd/factory-openai-connect/main.m" -o "$work/$component"
    identifier=org.nwagentic.software-factory.openai-connect
else
    (
        cd "$repo"
        GOENV=off GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
            go build -tags="$build_tags" -trimpath -buildvcs=true -mod=readonly -o "$work/$component" "./cmd/$component"
    )
    identifier=$broker_id
fi
if [[ $build_tags == nwaf_service_developer_id ]]; then
    /usr/bin/codesign --force --sign "$FACTORY_SERVICE_SIGN_IDENTITY" --options runtime --timestamp=none \
        --identifier "$identifier" "$work/$component"
    digest=$(/usr/bin/shasum -a 256 "$work/$component")
    /usr/bin/python3 -I -S "$repo/scripts/verify-service-identity.py" "$component" "$FACTORY_SERVICE_TEAM" \
        "$work/$component" "${digest%% *}"
else
    /usr/bin/codesign --force --sign "${FACTORY_BROKER_SIGN_IDENTITY:--}" --options runtime \
        --identifier "$identifier" "$work/$component"
fi
/usr/bin/codesign --verify --strict "$work/$component"
chmod 0755 "$work/$component"
/usr/bin/python3 -I -S -c 'import os, sys; os.link(sys.argv[1], sys.argv[2], follow_symlinks=False)' \
    "$work/$component" "$output"
/usr/bin/shasum -a 256 "$output"
