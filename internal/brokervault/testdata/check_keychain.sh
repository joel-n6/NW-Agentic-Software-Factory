#!/bin/bash
# Use only an explicit disposable Keychain and synthetic credential values.
set -euo pipefail
umask 077
source_dir="$(cd "$(dirname "$0")/.." && pwd -P)"
temp="$(mktemp -d /private/tmp/factory-broker-keychain.XXXXXXXX)"
keychain="$temp/disposable.keychain"
unsafe="$temp/wrong-policy.keychain"

cleanup() {
    if [[ -x $temp/trusted ]]; then
        "$temp/trusted" delete "$keychain" || true
        "$temp/trusted" delete "$unsafe" || true
    fi
    rm -rf -- "$temp"
}
trap cleanup EXIT

cd "$source_dir"
for name in trusted other; do
    flags=(-Wno-deprecated-declarations)
    if [[ $name = other ]]; then
        flags+=(-DSECOND_FIXTURE=1)
    fi
    /usr/bin/clang -Wall -Wextra -Werror "${flags[@]}" \
        vault_darwin.c testdata/keychain_fixture.c -framework Security -framework CoreFoundation \
        -o "$temp/$name"
    /usr/bin/codesign --force --sign - --options runtime \
        --identifier org.nwagentic.software-factory.credential-broker "$temp/$name"
done

"$temp/trusted" create "$keychain"
"$temp/trusted" unlock "$keychain"
"$temp/trusted" enroll "$keychain"
"$temp/trusted" duplicate "$keychain"
"$temp/trusted" use "$keychain"
"$temp/trusted" use "$keychain"
"$temp/trusted" oversize-content "$keychain"
"$temp/trusted" invalid-content "$keychain"
"$temp/trusted" delete "$keychain"
"$temp/trusted" create "$keychain"
"$temp/trusted" unlock "$keychain"
"$temp/trusted" enroll "$keychain"
"$temp/trusted" owner-policy "$keychain"
"$temp/other" blocked "$keychain"
"$temp/trusted" lock "$keychain"
"$temp/trusted" locked "$keychain"
"$temp/trusted" delete "$keychain"
"$temp/trusted" create "$keychain"
"$temp/trusted" unlock "$keychain"
"$temp/trusted" locked "$keychain"
"$temp/trusted" enroll-rotated "$keychain"
"$temp/trusted" use-rotated "$keychain"
"$temp/trusted" remove "$keychain"
"$temp/trusted" removed "$keychain"
"$temp/trusted" remove-missing "$keychain"
"$temp/trusted" enroll "$keychain"
"$temp/trusted" use "$keychain"
"$temp/trusted" create "$unsafe"
"$temp/trusted" unlock "$unsafe"
"$temp/other" wrong-policy-item "$unsafe"
"$temp/trusted" blocked "$unsafe"
printf '%s\n' 'Disposable Keychain allowed two separate unattended uses, classified malformed item content, and denied a different executable, a locked or empty store and unsafe read or owner policies. It recovered after credential replacement, and removed its item so that a later read was unavailable and a repeated removal reported a missing item.'
