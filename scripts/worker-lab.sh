#!/usr/bin/env bash
# Create one disposable credential-free guest from the pinned F03 profile.
set -euo pipefail
umask 077

if [[ $# != 1 || $1 != /* ]]; then
  printf 'Usage: %s /absolute/new/lima-state-directory\n' "$0" >&2
  exit 2
fi
if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]] || ! command -v limactl >/dev/null; then
  printf 'Install Lima 2.2.1 on a macOS arm64 host.\n' >&2
  exit 1
fi
lima=$(command -v limactl)
if [[ $lima != /* || $("$lima" --version) != 'limactl version 2.2.1' ]]; then
  printf 'Lima 2.2.1 is required by the pinned profile.\n' >&2
  exit 1
fi
repo=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
parent=$(cd -- "$(dirname -- "$1")" && pwd -P)
state=$parent/$(basename -- "$1")
if [[ -e $state || -L $state || $state = "$HOME/.lima" || $state = "$repo" || $state = "$repo/"* ]] ||
   env -i PATH="$PATH" GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -C "$parent" rev-parse --git-dir >/dev/null 2>&1; then
  printf 'Choose a new private Lima state directory outside Git and personal Lima state.\n' >&2
  exit 2
fi
mkdir -m 0700 -- "$state"
exec env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin HOME="$HOME" LIMA_HOME="$state" \
  "$lima" --tty=false start --name factory-f03 --timeout 4m "$repo/deploy/local/worker-lima.yaml"
