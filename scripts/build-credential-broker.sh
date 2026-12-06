#!/bin/bash
# Build this optional macOS component separately from the portable Go CLI archive.
set -euo pipefail
if [[ $# != 1 || $1 != /* || -e $1 || -L $1 || $(uname -sm) != "Darwin arm64" ]]; then
    echo "Supply a new absolute output path on macOS arm64." >&2
    exit 1
fi
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d "$(dirname "$1")/.broker-build.XXXXXXXX")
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
ln "$work/factory-credential-broker" "$1"
/usr/bin/shasum -a 256 "$1"
