#!/usr/bin/env bash
# Install the verified binary into the disposable F03 Lima guest only.
set -euo pipefail
umask 077

if [[ $# -lt 1 || $# -gt 2 || $1 != /* || ! -d $1 ]]; then
  printf 'Usage: %s /absolute/disposable/lima-state-dir [absolute/codex-release-archive]\n' "$0" >&2
  exit 2
fi
lima_home=$(cd -- "$1" && pwd -P)
if [[ $lima_home = "$HOME/.lima" || ! -f "$lima_home/factory-f03/lima.yaml" ]]; then
  printf 'Choose the disposable Lima state created for the F03 lab.\n' >&2
  exit 2
fi
lima=$(command -v limactl)
[[ $lima = /* && $("$lima" --version) = 'limactl version 2.2.1' ]]
operator=$(id -un)
enter() {
  env -i HOME="$HOME" USER="$operator" LOGNAME="$operator" PATH=/usr/bin:/bin:/usr/sbin:/sbin \
    LIMA_HOME="$lima_home" "$lima" --tty=false shell --workdir /tmp factory-f03 "$@"
}
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
name=codex-aarch64-unknown-linux-musl
archive=${2:-"$temp/$name.tar.gz"}
if [[ $# = 1 ]]; then
  curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
    --connect-timeout 15 --max-time 180 --max-filesize 130000000 \
    --output "$archive" "https://github.com/openai/codex/releases/download/rust-v0.173.0/$name.tar.gz"
else
  [[ $archive = /* && -f $archive ]]
fi
archive_sha=a85c2cbc13783d191e1828c2474e86099a6d9350dddff42aa5fd88b6d07c39cc
binary_sha=873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a
printf '%s  %s\n' "$archive_sha" "$archive" | shasum -a 256 -c -
tar -xOzf "$archive" "$name" > "$temp/codex"
printf '%s  %s\n' "$binary_sha" "$temp/codex" | shasum -a 256 -c -
# The script expands its variables inside the remote guest.
# shellcheck disable=SC2016
enter sudo -n /bin/bash -ceu '
  [[ $(uname -m) == aarch64 && -d /opt/factory/bin && ! -L /opt/factory/bin ]]
  dir=$(mktemp -d /opt/factory/bin/.codex-install.XXXXXXXX)
  trap '\''rm -rf -- "$dir"'\'' EXIT
  cat > "$dir/codex"
  printf "%s  %s\n" "$1" "$dir/codex" | sha256sum -c -
  chmod 0755 "$dir/codex"
  [[ $("$dir/codex" --version) == "codex-cli 0.173.0" ]]
  dest=/opt/factory/bin/codex
  if [[ -e $dest || -L $dest ]]; then
    [[ -f $dest && ! -L $dest && -x $dest ]]
    printf "%s  %s\n" "$1" "$dest" | sha256sum -c -
  else
    ln --no-target-directory "$dir/codex" "$dest"
  fi
  "$dest" --version
' factory-install "$binary_sha" < "$temp/codex"
