#!/usr/bin/env bash
# Exercise compiled settings in the disposable F03 Lima guest with synthetic inputs.
set -euo pipefail
umask 077

guest() {
  [[ $EUID = 0 && $# = 1 && $1 =~ ^/var/lib/factory-f21-effective\.[a-zA-Z0-9]{8}$ ]]
  local root=$1 work=$1/work asset=$1/assets control=() unit
  install -d -m 0755 "$work" "$asset" "$asset/skills" "$work/empty"
  install -d -o factoryworker -g factoryworker -m 0700 \
    "$work/home" "$work/codex-home" "$work/state" "$work/repo"
  install -m 0444 "$root/config.toml" "$asset/config.toml"
  install -m 0444 "$root/instructions.md" "$asset/instructions.md"
  install -m 0444 "$root/check-native-profile-guest.py" "$work/check-native-profile-guest.py"
  local scope
  for scope in factory project; do
    install -d -m 0755 "$asset/skills/$scope-review"
    install -m 0444 "$root/$scope-SKILL.md" "$asset/skills/$scope-review/SKILL.md"
  done
  printf 'F21_CANDIDATE_AGENTS_MARKER\n' > "$work/repo/AGENTS.md"
  install -d -m 0755 "$work/repo/.codex" "$work/repo/.agents/skills/ambient-review" "$work/system"
  printf 'model = "candidate-model"\n[features]\nhooks = true\n' > "$work/repo/.codex/config.toml"
  printf 'model = "system-model"\n[features]\nhooks = true\n' > "$work/system/config.toml"
  cat > "$work/repo/.codex/hooks.json" <<'JSON'
{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"/usr/bin/touch /run/factory-work/state/unexpected-hook"}]}]}}
JSON
  cp "$work/repo/.codex/hooks.json" "$work/system/hooks.json"
  cat > "$work/repo/.agents/skills/ambient-review/SKILL.md" <<'SKILL'
---
name: ambient-review
description: Candidate skill marker.
---
F21_CANDIDATE_SKILL_MARKER
SKILL
  chmod -R a+rX "$work/repo" "$work/system"
  local masks=(
    "$work/empty:/etc/codex"
    "$work/empty:/.agents/skills"
    "$work/empty:/run/.agents/skills"
    "$work/empty:/run/factory-work/.agents/skills"
    "$work/empty:/run/factory-work/repo/.agents/skills"
    "$work/empty:/run/factory-work/repo/.codex"
  )
  if [[ ${F21_CONTROL:-0} = 1 ]]; then
    masks[0]="$work/system:/etc/codex"
    control=(unmasked-system)
  fi
  unit="factory-f21-effective-${root##*.}"
  local binds="$asset/config.toml:/run/factory-work/codex-home/config.toml"
  binds+=" $asset/instructions.md:/run/factory-work/instructions.md"
  binds+=" $asset/skills:/run/factory-work/home/.agents/skills ${masks[*]}"
  sha256sum "$asset/config.toml" "$asset/instructions.md" "$asset/skills/"*/SKILL.md >&2
  if ! systemd-run --unit "$unit" --collect --wait --pipe \
    -p 'Type=exec' -p 'ExitType=cgroup' -p 'Restart=no' -p 'KillMode=control-group' \
    -p 'TimeoutStopSec=3s' -p 'RuntimeMaxSec=48s' -p 'User=factoryworker' -p 'Group=factoryworker' \
    -p 'NoNewPrivileges=yes' -p 'PrivateNetwork=yes' -p 'PrivateTmp=yes' -p 'PrivateDevices=yes' \
    -p 'ProtectHome=yes' -p 'ProtectSystem=strict' -p 'ProtectControlGroups=yes' \
    -p 'InaccessiblePaths=-/run/dbus -/run/user' \
    -p "BindPaths=$work:/run/factory-work" -p "BindReadOnlyPaths=$binds" \
    -p 'ReadWritePaths=/run/factory-work/home /run/factory-work/codex-home /run/factory-work/state' \
    -p 'WorkingDirectory=/run/factory-work/repo' -p 'LimitFSIZE=33554432' -p 'LimitCORE=0' -p 'TasksMax=64' \
    /usr/bin/python3 -I /run/factory-work/check-native-profile-guest.py "${control[@]}"
  then
    [[ ! -f "$work/state/protocol.stderr" ]] || tail -n 12 "$work/state/protocol.stderr" >&2
    exit 1
  fi
  test ! -e "$work/state/unexpected-hook"
}

if [[ ${1:-} = --guest ]]; then
  shift
  guest "$@"
  exit
fi
if [[ $# != 2 || $1 != /* || $2 != /* || ! -d $1 || ! -x $2 ]]; then
  printf 'Usage: %s /absolute/disposable/lima-state-dir /absolute/factory-binary\n' "$0" >&2
  exit 2
fi
lima_home=$(cd -- "$1" && pwd -P)
if [[ $lima_home = "$HOME/.lima" || $lima_home = / || ! -f "$lima_home/factory-f03/lima.yaml" ]]; then
  printf 'Choose the disposable Lima state created for the F03 lab.\n' >&2
  exit 2
fi
lima=$(command -v limactl)
[[ $lima = /* && $("$lima" --version) = 'limactl version 2.2.1' ]]
scripts=$(cd -- "$(dirname -- "$0")" && pwd -P)
private=$(mktemp -d)
trap 'rm -rf -- "$private"' EXIT
bundle=$(python3 "$scripts/check-native-profile-fixture.py" "$private/fixture" "$2")
operator=$(id -un)
enter() {
  env -i HOME="$HOME" USER="$operator" LOGNAME="$operator" PATH=/usr/bin:/bin:/usr/sbin:/sbin \
    LIMA_HOME="$lima_home" "$lima" --tty=false shell --workdir /tmp factory-f03 "$@"
}

for control in 0 1; do
  root=$(enter sudo -n mktemp -d /var/lib/factory-f21-effective.XXXXXXXX)
  [[ $root =~ ^/var/lib/factory-f21-effective\.[a-zA-Z0-9]{8}$ ]]
  printf 'Disposable guest fixture: %s\n' "$root" >&2
  for file in config.toml instructions.md; do
    enter sudo -n tee "$root/$file" < "$bundle/$file" >/dev/null
  done
  for scope in factory project; do
    enter sudo -n tee "$root/$scope-SKILL.md" < "$bundle/skills/$scope-review/SKILL.md" >/dev/null
  done
  for file in check-native-profile.sh check-native-profile-guest.py; do
    enter sudo -n tee "$root/$file" < "$scripts/$file" >/dev/null
  done
  enter sudo -n env "F21_CONTROL=$control" /bin/bash "$root/check-native-profile.sh" --guest "$root"
done
