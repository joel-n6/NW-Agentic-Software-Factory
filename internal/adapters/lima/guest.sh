#!/usr/bin/env bash
# Invoked by the trusted host adapter with a fixed root SSH recipe and ASCII argv.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
state_root=/var/lib/factory-worker
boot_id=$(cat /proc/sys/kernel/random/boot_id)

prepared() {
  [[ $(id -u) = 0 && $(uname -m) = aarch64 ]]
  [[ -d $state_root && ! -L $state_root && $(stat -c '%u:%g:%a' -- "$state_root") = 0:0:700 ]]
  [[ $(id -Gn factoryworker) = factoryworker && $(id -u factoryworker) != 0 ]]
  [[ ! -e /run/host-services/ssh-auth.sock ]]
  if findmnt -rn -t virtiofs,9p,fuse.sshfs >/dev/null; then return 1; fi
  [[ $(stat -fc %T /sys/fs/cgroup) = cgroup2fs ]]
}

doctor() {
  prepared
  # shellcheck source=/dev/null
  . /etc/os-release
  printf 'boot_id=%s\nguest=%s-%s\nkernel=%s\n' "$boot_id" "$ID" "$VERSION_ID" "$(uname -r)"
  printf 'systemd=%s\ngit=%s\n' "$(systemctl --version | awk 'NR==1 { print $2 }')" "$(git --version)"
  # The binary can be verified without launching an agent or touching auth.
  if [[ -f /opt/factory/bin/codex && ! -L /opt/factory/bin/codex && $(stat -c '%u:%a' /opt/factory/bin/codex) = 0:755 ]]; then
    if printf '%s\n' '873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a  /opt/factory/bin/codex' | sha256sum --check --status; then
      printf 'codex=0.173.0\n'
    fi
  fi
}

if [[ $# = 1 && $1 = doctor ]]; then doctor; exit 0; fi
if [[ $# != 7 ]]; then exit 2; fi
operation=$1 unit=$2 expected_boot=$3 digest=$4 deadline=$5 span=$6 limit=$7
[[ $operation =~ ^(start|observe|stop)$ && $unit =~ ^factory-[a-f0-9]{64}\.service$ ]]
[[ $expected_boot =~ ^[a-f0-9-]{36}$ && $digest =~ ^[a-f0-9]{64}$ ]]
[[ $deadline =~ ^[1-9][0-9]{0,10}$ && $span =~ ^(0|[1-9][0-9]?)$ && $limit =~ ^[1-9][0-9]{0,4}$ ]]
(( span <= 60 && limit <= 65536 ))
printf 'boot_id=%s\nunit_name=%s\nrequest_digest=%s\n' "$boot_id" "$unit" "$digest"
unknown() { printf 'state=unknown\n'; exit 0; }
[[ $boot_id = "$expected_boot" ]] || unknown
prepared

record=$state_root/${unit%.service}
expected_group=/system.slice/$unit
group_dir=/sys/fs/cgroup$expected_group

# One private root-side lock covers competing SSH requests. The kernel releases
# it after a transport failure; a durable intent prevents another start.
exec 9>>"$state_root/launch.lock"
flock -x -w 2 9 || unknown

persist() {
  local path=$1 value=$2 tmp
  tmp=$(mktemp "$record/.state.XXXXXXXX")
  printf '%s\n' "$value" > "$tmp"
  sync "$tmp"
  mv -T -- "$tmp" "$path"
  sync -f "$record"
}

read_unit() {
  local body key value
  body=$(systemctl show --property=Id,LoadState,ActiveState,SubState,InvocationID,ControlGroup,MainPID,ExecMainCode,ExecMainStatus,Result -- "$unit") || unknown
  id='' load='' active='' sub='' current='' group='' pid='' exec_code='' exec_status='' result=''
  while IFS='=' read -r key value; do
    case $key in
      Id) id=$value ;;
      LoadState) load=$value ;;
      ActiveState) active=$value ;;
      SubState) sub=$value ;;
      InvocationID) current=$value ;;
      ControlGroup) group=$value ;;
      MainPID) pid=$value ;;
      ExecMainCode) exec_code=$value ;;
      ExecMainStatus) exec_status=$value ;;
      Result) result=$value ;;
    esac
  done <<< "$body"
  [[ $id = "$unit" && $load =~ ^(loaded|not-found)$ ]] || unknown
  [[ -z $group || $group = "$expected_group" ]] || unknown
  [[ -z $current || $current =~ ^[a-f0-9]{32}$ ]] || unknown
}

learn_invocation() {
  invocation=
  if [[ -f $record/invocation ]]; then invocation=$(cat "$record/invocation"); fi
  if [[ -n $current ]]; then
    [[ -z $invocation || $invocation = "$current" ]] || unknown
    if [[ -z $invocation ]]; then
      persist "$record/invocation" "$current"
      invocation=$current
    fi
  fi
}

no_processes() {
  if [[ ! -d $group_dir ]]; then return 0; fi
  [[ -r $group_dir/cgroup.events ]] && grep -Fxq 'populated 0' "$group_dir/cgroup.events"
}

unload() {
  if [[ $load = loaded ]]; then
    systemctl stop -- "$unit" >&2 || unknown
    # A stopped transient unit may already have been garbage collected.
    systemctl reset-failed -- "$unit" >/dev/null 2>&1 || true
    read_unit
  fi
}

output() {
  local a b a_retained b_retained a_hash b_hash clipped=false
  if [[ ! -f $record/stdout || ! -f $record/stderr ]]; then printf 'output=unknown\n'; return; fi
  a=$(stat -c %s "$record/stdout"); b=$(stat -c %s "$record/stderr")
  a_retained=$(( a < limit ? a : limit ))
  b_retained=$(( b < limit - a_retained ? b : limit - a_retained ))
  # The kernel bounds each raw staging file. Receipts have a combined limit,
  # including when the per-file cap stops a write exactly at the limit.
  if (( a > a_retained || b > b_retained || a == limit || b == limit )); then clipped=true; fi
  if ! a_hash=$(head -c "$a_retained" "$record/stdout" | sha256sum) || ! b_hash=$(head -c "$b_retained" "$record/stderr" | sha256sum); then
    printf 'output=error\n'; return
  fi
  printf 'output=captured\nstdout_bytes=%s\nstderr_bytes=%s\nstdout_sha256=%s\nstderr_sha256=%s\ntruncated=%s\n' \
    "$a_retained" "$b_retained" "${a_hash%% *}" "${b_hash%% *}" "$clipped"
}

report_fenced() {
  read_unit
  [[ $load = not-found && $active = inactive && -z $group && ! -d $group_dir ]] || unknown
  printf 'invocation_id=%s\nunit_absent=true\ncgroup_absent=true\nstart_fenced=true\n' "$invocation"
  if [[ -f $record/exit ]]; then
    printf 'state=exited\nexit_code=%s\n' "$(cat "$record/exit")"
  else
    printf 'state=stopped\n'
  fi
  output
  exit 0
}

new=false
if [[ ! -e $record ]]; then
  [[ $operation != observe ]] || unknown
  read_unit
  [[ $load = not-found && ! -d $group_dir ]] || unknown
  mkdir -- "$record"
  # Publish the identity independently of the process/RPC result. A missing or
  # incomplete record is quarantined, never treated as a new launch.
  persist "$record/intent" "$digest:$boot_id"
  new=true
fi
[[ -d $record && ! -L $record && -f $record/intent && $(cat "$record/intent") = "$digest:$boot_id" ]] || unknown

if [[ $operation = start && $new = true ]]; then
  # The root-only source tree is visible to the worker only through the bind
  # inside its unit mount namespace. Each launch receives a separate Git dir.
  if [[ ! -e /run/factory-work ]]; then install -d -m 0700 -o root -g root /run/factory-work; fi
  [[ -d /run/factory-work && ! -L /run/factory-work && $(stat -c '%u:%g:%a' /run/factory-work) = 0:0:700 ]] || unknown
  mkdir -p -- "$record/work/repo" "$record/work/home"
  env -i PATH=/usr/bin:/bin GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
    git -C "$record/work/repo" -c init.defaultBranch=main init --quiet --template= --object-format=sha256
  chown -R factoryworker:factoryworker -- "$record/work"
  install -m 0600 /dev/null "$record/stdout"
  install -m 0600 /dev/null "$record/stderr"
  remaining=$(( deadline - $(date +%s) ))
  (( remaining > 0 && remaining <= 600 )) || unknown
  # PID 1 checks the durable fence too, covering a queued start RPC after SSH
  # loss. Retain the unit after exit until we journal its exact invocation.
  # The relative PID 1 caps are fallback bounds. The payload checks the guest's
  # absolute wall clock after unit setup so activation cannot extend its budget.
  fixture=$(cat <<'FIXTURE'
set -euo pipefail
deadline=$1 span=$2
now_us=${EPOCHREALTIME/./}
remaining_us=$(( deadline * 1000000 - now_us ))
(( remaining_us > 0 )) || exit 124
printf -v limit '%d.%06ds' "$(( remaining_us / 1000000 ))" "$(( remaining_us % 1000000 ))"
exec /usr/bin/timeout --kill-after=1s "$limit" /bin/bash -c '
  set -euo pipefail
  before_deadline() { (( ${EPOCHREALTIME%%.*} < $1 )) || exit 124; }
  before_deadline "$1"
  test "$(git rev-parse --show-object-format)" = sha256
  before_deadline "$1"
  printf "fixture: started\n"
  printf "fixture: diagnostic\n" >&2
  sleep "$2"
  before_deadline "$1"
  printf "fixture: complete\n"
' fixture "$deadline" "$span"
FIXTURE
)
  # shellcheck disable=SC2016
  systemd-run --quiet --unit "$unit" --expand-environment=no \
    -p 'Type=exec' -p 'ExitType=cgroup' -p 'RemainAfterExit=yes' -p 'Restart=no' \
    -p 'KillMode=control-group' -p 'TimeoutStopSec=3s' -p "TimeoutStartSec=${remaining}s" -p "RuntimeMaxSec=${remaining}s" \
    -p "ConditionPathExists=!$record/fence" -p 'User=factoryworker' -p 'Group=factoryworker' \
    -p 'NoNewPrivileges=yes' -p 'PrivateNetwork=yes' -p 'PrivateTmp=yes' -p 'PrivateDevices=yes' \
    -p 'ProtectHome=yes' -p 'ProtectSystem=strict' -p 'ProtectControlGroups=yes' \
    -p 'InaccessiblePaths=-/run/dbus -/run/user' \
    -p "BindPaths=$record/work:/run/factory-work" -p 'ReadWritePaths=/run/factory-work' \
    -p 'WorkingDirectory=/run/factory-work/repo' -p "LimitFSIZE=$limit" -p 'LimitCORE=0' -p 'TasksMax=16' \
    -p "StandardOutput=file:$record/stdout" -p "StandardError=file:$record/stderr" \
    /usr/bin/env -i HOME=/run/factory-work/home PATH=/usr/bin:/bin LC_ALL=C \
    /bin/bash -c "$fixture" fixture "$deadline" "$span" >&2 || unknown
fi

read_unit
learn_invocation
if [[ $operation = stop || -f $record/fence ]]; then
  if [[ ! -f $record/fence ]]; then persist "$record/fence" "$digest"; fi
  unload
  report_fenced
fi

if [[ $load = loaded && -n $invocation ]]; then
  if [[ $active = active && $sub = running && $group = "$expected_group" ]] && grep -Fxq "populated 1" "$group_dir/cgroup.events"; then
    printf 'state=running\ninvocation_id=%s\n' "$invocation"
    output
    exit 0
  fi
  if [[ ( $active = active && $sub = exited || $active = failed ) && $pid = 0 ]] && no_processes; then
    [[ $exec_status =~ ^[0-9]{1,3}$ && $result =~ ^(success|exit-code|signal|core-dump|timeout)$ ]] || unknown
    case $exec_code in
      1) status=$exec_status ;;
      2|3) status=$(( 128 + exec_status )) ;;
      *) unknown ;;
    esac
    (( status <= 255 )) || unknown
    persist "$record/exit" "$status"
    persist "$record/fence" "$digest"
    unload
    report_fenced
  fi
fi
unknown
