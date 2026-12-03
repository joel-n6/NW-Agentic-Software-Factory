#!/usr/bin/env bash
# Install the operator-supplied Linux arm64 release into the disposable guest.
set -euo pipefail
umask 077
if [[ $# != 2 || $1 != /* || $2 != /* || ! -d $1 || ! -f $2 ]]; then
  printf 'Usage: %s /absolute/disposable/lima-state-dir /absolute/claude-linux-arm64\n' "$0" >&2
  exit 2
fi
lima_home=$(cd -- "$1" && pwd -P)
personal=$HOME/.lima
if [[ -d $personal ]]; then personal=$(cd -- "$personal" && pwd -P); fi
[[ $lima_home != "$personal" && $lima_home != "$personal/"* &&
   ! -L $lima_home/factory-f03 && ! -L $lima_home/factory-f03/lima.yaml && -f $lima_home/factory-f03/lima.yaml ]]
lima=$(command -v limactl)
[[ $lima = /* && $("$lima" --version) = 'limactl version 2.2.1' ]]
digest=50c305fcb8912851ce774429131d94ed6f84edbe3d8d0ed7a59dade5d893acc0
size=385475840
[[ $(wc -c < "$2") -eq $size ]]
operator=$(id -un)
# Stage on the same filesystem as the destination. Verify the actual copied
# bytes before making them executable. Preserve an existing installation.
# shellcheck disable=SC2016
env -i HOME="$HOME" USER="$operator" LOGNAME="$operator" PATH=/usr/bin:/bin:/usr/sbin:/sbin \
  LIMA_HOME="$lima_home" "$lima" --tty=false shell --workdir /tmp factory-f03 \
  sudo -n /bin/bash -ceu '
    umask 077
    cd -- /opt/factory/bin
    [[ $(pwd -P) = /opt/factory/bin && $(uname -m) = aarch64 ]]
    [[ $(stat -c %u:%g:%a .) = 0:0:755 ]]
    stage=$(mktemp -d .claude-install.XXXXXXXX)
    trap '\''rm -rf -- "$stage"'\'' EXIT
    head -c "$(( $2 + 1 ))" > "$stage/claude"
    [[ $(stat -c %s "$stage/claude") = "$2" ]]
    printf "%s  %s\n" "$1" "$stage/claude" | sha256sum --check --status
    chmod 0755 "$stage/claude"
    if [[ ! -e claude && ! -L claude ]]; then
      ln --no-target-directory "$stage/claude" claude
    fi
    [[ -f claude && ! -L claude && $(stat -c %u:%g:%a claude) = 0:0:755 ]]
    printf "%s  %s\n" "$1" claude | sha256sum --check
  ' factory-claude-install "$digest" "$size" < "$2"
