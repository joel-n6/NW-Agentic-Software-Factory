#!/usr/bin/env bash
# Exercise compiled settings in the disposable F03 Lima guest with synthetic inputs.
set -euo pipefail
umask 077

guest() {
  [[ $EUID = 0 && $# = 1 && $1 =~ ^/var/lib/factory-f21-effective\.[a-zA-Z0-9]{8}$ ]]
  local root=$1 work=$1/work asset=$1/assets control=() unit
  install -d -m 0755 "$work" "$asset" "$asset/skills" "$work/empty"
  install -d -o factoryworker -g factoryworker -m 0700 \
    "$work/home" "$work/codex-home" "$work/state"
  install -m 0444 "$root/config.toml" "$asset/config.toml"
  install -m 0444 "$root/instructions.md" "$asset/instructions.md"
  install -m 0444 "$root/check-native-profile-guest.py" "$work/check-native-profile-guest.py"
  install -m 0444 "$root/native-recipe.py" "$work/native-recipe.py"
  local scope
  for scope in factory project; do
    install -d -m 0755 "$asset/skills/$scope-review"
    install -m 0444 "$root/$scope-SKILL.md" "$asset/skills/$scope-review/SKILL.md"
  done
  install -m 0444 "$root/manifest.json" "$work/manifest.json"
  local revision
  revision=$(/usr/bin/python3 -I -c 'import json, sys; print(json.load(open(sys.argv[1]))["subject_revision"])' "$root/manifest.json")
  [[ $revision =~ ^[0-9a-f]+$ ]]
  local git=(env -i PATH=/usr/bin:/bin GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_NO_REPLACE_OBJECTS=1 git)
  "${git[@]}" clone --quiet --no-checkout "$root/project.bundle" "$work/repo"
  "${git[@]}" -C "$work/repo" checkout --quiet --detach "$revision"
  [[ $("${git[@]}" -C "$work/repo" rev-parse --verify 'HEAD^{commit}') = "$revision" ]]
  chown -R factoryworker:factoryworker "$work/repo"
  install -d -m 0755 "$work/system"
  printf 'model = "system-model"\n[features]\nhooks = true\n' > "$work/system/config.toml"
  install -m 0444 "$work/repo/.codex/hooks.json" "$work/system/hooks.json"
  chmod 0644 "$work/system/config.toml"
  if [[ ${F21_CONTROL:-0} = 1 ]]; then
    control=(unmasked-system)
  fi
  if [[ ! -e /run/factory-work ]]; then install -d -m 0700 -o root -g root /run/factory-work; fi
  [[ -d /run/factory-work && ! -L /run/factory-work && $(stat -c '%u:%g:%a' /run/factory-work) = 0:0:700 ]]
  unit="factory-f21-effective-${root##*.}.service"
  local binds
  binds=$(/usr/bin/python3 -I "$work/check-native-profile-guest.py" --mounts "$root" "${F21_CONTROL:-0}")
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
bundle_dir="$private/fixture"
root=
cleanup() {
  local status=$?
  trap - EXIT
  if [[ $root =~ ^/var/lib/factory-f21-effective\.[a-zA-Z0-9]{8}$ ]]; then
    if ! cleanup_guest; then
      printf 'Guest fixture cleanup unconfirmed: %s\n' "$root" >&2
      status=1
    fi
  fi
  rm -rf -- "$private"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
bundle=$(python3 -I "$scripts/check-native-profile-fixture.py" "$bundle_dir" "$2")
operator=$(id -un)
enter() {
  env -i HOME="$HOME" USER="$operator" LOGNAME="$operator" PATH=/usr/bin:/bin:/usr/sbin:/sbin \
    LIMA_HOME="$lima_home" "$lima" --tty=false shell --workdir /tmp factory-f03 "$@"
}

cleanup_guest() {
  # The script expands its variables inside the guest.
  # shellcheck disable=SC2016
  enter sudo -n /bin/bash -ceu '
    root=$1
    [[ $root =~ ^/var/lib/factory-f21-effective\.[a-zA-Z0-9]{8}$ ]]
    unit="factory-f21-effective-${root##*.}.service"
    if [[ $(systemctl show -p LoadState --value "$unit") != "not-found" ]]; then
      systemctl stop "$unit"
    fi
    state=$(systemctl show -p ActiveState --value "$unit")
    [[ $state = inactive || $state = failed ]]
    rm -rf -- "$root"
    [[ ! -e $root ]]
  ' factory-cleanup "$root"
}

for control in 0 1; do
  root=$(enter sudo -n mktemp -d /var/lib/factory-f21-effective.XXXXXXXX)
  [[ $root =~ ^/var/lib/factory-f21-effective\.[a-zA-Z0-9]{8}$ ]]
  printf 'Disposable guest fixture: %s\n' "$root" >&2
  for file in config.toml instructions.md manifest.json; do
    enter sudo -n tee "$root/$file" < "$bundle/$file" >/dev/null
  done
  for scope in factory project; do
    enter sudo -n tee "$root/$scope-SKILL.md" < "$bundle/skills/$scope-review/SKILL.md" >/dev/null
  done
  enter sudo -n tee "$root/project.bundle" < "$bundle_dir/project.bundle" >/dev/null
  for file in check-native-profile.sh check-native-profile-guest.py; do
    enter sudo -n tee "$root/$file" < "$scripts/$file" >/dev/null
  done
  enter sudo -n tee "$root/native-recipe.py" < "$scripts/../internal/adapters/lima/native.py" >/dev/null
  enter sudo -n env "F21_CONTROL=$control" /bin/bash "$root/check-native-profile.sh" --guest "$root"     > "$private/readback.json"
  cleanup_guest
  root=
  python3 -I "$scripts/check-native-profile-fixture.py" --check-receipt "$bundle" "$private/readback.json" "$control"
done
