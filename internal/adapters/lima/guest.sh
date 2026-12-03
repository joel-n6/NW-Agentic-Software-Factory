#!/usr/bin/env bash
# Invoked by the trusted host adapter with a fixed root SSH recipe and ASCII argv.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
state_root=/var/lib/factory-worker
boot_id=$(cat /proc/sys/kernel/random/boot_id)

prepared() {
  [[ $(id -u) = 0 && $(uname -m) = aarch64 ]]
  [[ -x /usr/bin/setsid ]]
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

if [[ ${1:-} = doctor ]]; then
  [[ $# = 1 || ( $# = 2 && $2 =~ ^[0-9a-f]{64}$ ) ]]
  doctor
  if [[ $# = 2 ]]; then
# BEGIN CLAUDE FIXTURE
    # The Claude-only host renderer supplies the pinned digest.
    # shellcheck disable=SC2154
    if [[ $2 = "$claude_profile_sha256" ]]; then
      claude_prepared
      printf 'claude=2.1.332\nnative_profile_sha256=%s\n' "$2"
      exit 0
    fi
# END CLAUDE FIXTURE
# BEGIN CLAUDE REVIEW
    # shellcheck disable=SC2154
    if [[ $2 = "$claude_review_profile_sha256" ]]; then
      claude_prepared
      printf 'claude=2.1.332\nnative_profile_sha256=%s\n' "$2"
      exit 0
    fi
# END CLAUDE REVIEW
    native_prepared
    # The measured adapter preamble sets the fixture transport.
    # shellcheck disable=SC2154
    if "$native_gateway"; then
      native_gateway_ready
      if "$native_reviewed_gateway"; then
        printf 'reviewed_gateway=true\n'
      else
        printf 'synthetic_gateway=true\n'
      fi
    fi
    printf 'native_profile_sha256=%s\n' "$2"
  fi
  exit 0
fi
if [[ $# != 7 && $# != 8 && $# != 11 ]]; then exit 2; fi
operation=$1 unit=$2 expected_boot=$3 digest=$4 deadline=$5 span=$6 limit=$7
profile=${8:-}
# BEGIN CLAUDE FIXTURE
[[ $profile = "$claude_profile_sha256" && $# = 8 ]] || exit 2
claude_launch=true
profile=''
# END CLAUDE FIXTURE
candidate=false
if [[ $profile = candidate-edit && $# = 8 ]]; then
  candidate=true
  profile=''
fi
prepared_manifest=${9:-} prepared_revision=${10:-} prepared_config=${11:-}
verification=false
if [[ $profile = candidate-check && $# = 11 ]]; then
  verification=true
  profile=''
  check_binding=$prepared_manifest check_source=$prepared_revision check_definition=$prepared_config
  [[ $check_binding =~ ^[0-9a-f]{64}$ && $check_source =~ ^[0-9a-f]{64}$ && $check_definition =~ ^[0-9a-f]{64}$ ]]
  prepared_manifest='' prepared_revision='' prepared_config=''
elif [[ $# = 11 ]]; then
  [[ -n $profile && $prepared_manifest =~ ^[0-9a-f]{64}$ && $prepared_config =~ ^[0-9a-f]{64}$ ]]
  [[ $prepared_revision =~ ^[0-9a-f]+$ && ${#prepared_revision} -le 128 ]]
fi
# BEGIN CLAUDE REVIEW
[[ $profile = "$claude_review_profile_sha256" && $# = 11 ]] || exit 2
claude_review_launch=true
profile=''
# END CLAUDE REVIEW
[[ $operation =~ ^(start|observe|stop)$ && $unit =~ ^factory-[a-f0-9]{64}\.service$ ]]
[[ $expected_boot =~ ^[a-f0-9-]{36}$ && $digest =~ ^[a-f0-9]{64}$ ]]
[[ $deadline =~ ^[1-9][0-9]{0,10}$ && $span =~ ^(0|[1-9][0-9]?)$ && $limit =~ ^[1-9][0-9]{0,4}$ ]]
(( span <= 60 && limit <= 65536 ))
[[ -z $profile || $profile =~ ^[0-9a-f]{64}$ ]]
printf 'boot_id=%s\nunit_name=%s\nrequest_digest=%s\n' "$boot_id" "$unit" "$digest"
unknown() { printf 'state=unknown\n'; exit 0; }
[[ $boot_id = "$expected_boot" ]] || unknown
prepared

record=$state_root/${unit%.service}
expected_group=/system.slice/$unit
group_dir=/sys/fs/cgroup$expected_group
gate_unit=${unit%.service}-gate.service
gate_group=/sys/fs/cgroup/system.slice/$gate_unit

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
  local target=${1:-$unit} body key value
  body=$(systemctl show --property=Id,LoadState,ActiveState,SubState,InvocationID,ControlGroup,MainPID,ExecMainCode,ExecMainStatus,Result -- "$target") || unknown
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
  [[ $id = "$target" && $load =~ ^(loaded|not-found)$ ]] || unknown
  [[ -z $group || $group = "/system.slice/$target" ]] || unknown
  [[ -z $current || $current =~ ^[a-f0-9]{32}$ ]] || unknown
}

learn_invocation() {
  local path=${1:-$record/invocation}
  invocation=
  if [[ -f $path ]]; then
    invocation=$(cat "$path")
    [[ $invocation =~ ^[a-f0-9]{32}$ ]] || unknown
  fi
  if [[ -n $current ]]; then
    [[ -z $invocation || $invocation = "$current" ]] || unknown
    if [[ -z $invocation ]]; then
      persist "$path" "$current"
      invocation=$current
    fi
  fi
}

no_processes() {
  if [[ ! -d $group_dir ]]; then return 0; fi
  [[ -r $group_dir/cgroup.events ]] && grep -Fxq 'populated 0' "$group_dir/cgroup.events"
}

unload() {
  local target=${1:-$unit}
  if [[ $load = loaded ]]; then
    systemctl stop -- "$target" >&2 || unknown
    # A stopped transient unit may already have been garbage collected.
    systemctl reset-failed -- "$target" >/dev/null 2>&1 || true
    read_unit "$target"
  fi
}

read_gate() {
  read_unit "$gate_unit"
  learn_invocation "$record/companion_invocation"
  gate_invocation=$invocation
}

report_gate() {
  printf 'profile_sha256=%s\ncompanion_unit=%s\ncompanion_invocation_id=%s\ncompanion_absent=%s\n' \
    "$profile" "$gate_unit" "$gate_invocation" "$1"
  if [[ -n $prepared_manifest ]]; then
    local verified=false inventory='' part
    if [[ -f $record/stderr ]] &&
       grep -Fxqm1 "FACTORY_PREPARED_VERIFIED $prepared_manifest:$prepared_revision:$prepared_config" "$record/stderr"; then
      verified=true
      inventory=$(sed -n '2s/^FACTORY_EFFECTIVE_PROFILE //p;2q' "$record/stderr")
    fi
    printf 'prepared_manifest=%s\nprepared_revision=%s\nprepared_config=%s\nprepared_verified=%s\n' \
      "$prepared_manifest" "$prepared_revision" "$prepared_config" "$verified"
    if [[ $inventory =~ ^[A-Za-z0-9+/=]{1,1600}$ ]]; then
      for ((part=0; part*200<${#inventory}; part++)); do
        printf 'prepared_inventory_%s=%s\n' "$part" "${inventory:part*200:200}"
      done
    fi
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
  if [[ -n $profile ]]; then
    read_gate
    [[ $load = not-found && $active = inactive && -z $group && ! -d $gate_group ]] || unknown
  fi
  read_unit
  learn_invocation
  [[ $load = not-found && $active = inactive && -z $group && ! -d $group_dir ]] || unknown
  if [[ $candidate = true || $verification = true ]]; then
    rm -rf --one-file-system -- "$record/work" || unknown
    [[ ! -e $record/work && ! -L $record/work ]] || unknown
    sync -f "$record" || unknown
  fi
  if [[ $candidate = true ]]; then
    printf 'candidate_workspace_absent=true\n'
    if [[ -f $record/candidate_result && -f $record/exit && $(cat "$record/exit") = 0 ]]; then
      IFS=: read -r artifact payload < "$record/candidate_result" || unknown
      [[ $artifact =~ ^[a-f0-9]{64}$ && $payload =~ ^[A-Za-z0-9+/=]{1,80}$ ]] || unknown
      printf 'candidate_result_sha256=%s\ncandidate_result_base64=%s\n' "$artifact" "$payload"
    fi
  fi
  if [[ $verification = true && -f $record/exit && $(cat "$record/exit") = 0 &&
        -f $record/stdout && $(stat -c %s "$record/stdout") -le 128 ]]; then
    printf 'candidate_check_binding=%s\ncandidate_check_output=%s\n' \
      "$check_binding" "$(base64 --wrap=0 -- "$record/stdout")"
  fi
  printf 'invocation_id=%s\nunit_absent=true\ncgroup_absent=true\nstart_fenced=true\n' "$invocation"
# BEGIN CLAUDE FIXTURE
  if [[ $claude_launch = true ]]; then
    claude_cleanup || unknown
    printf 'profile_sha256=%s\n' "$claude_profile_sha256"
    claude_result || unknown
  fi
# END CLAUDE FIXTURE
# BEGIN CLAUDE REVIEW
  if [[ $claude_review_launch = true ]]; then
    claude_cleanup || unknown
    printf 'profile_sha256=%s\n' "$claude_review_profile_sha256"
    claude_review_result || unknown
  fi
# END CLAUDE REVIEW
  if [[ -n $profile ]]; then
    report_gate true
    if [[ -f $record/native_provider_result && -f $record/exit && $(cat "$record/exit") = 0 ]]; then
      cat "$record/native_provider_result"
    fi
    if [[ -f $record/native_artifact && -f $record/exit && $(cat "$record/exit") = 0 ]]; then
      printf 'native_artifact_sha256=%s\n' "$(cat "$record/native_artifact")"
    fi
  fi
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
  if [[ -n $profile ]]; then
    read_unit "$gate_unit"
    [[ $load = not-found && ! -d $gate_group ]] || unknown
  fi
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
  if [[ $verification = true ]]; then
    [[ ${candidate_check_payload:-} =~ ^[A-Za-z0-9+/=]{1,10924}$ && -x /usr/bin/python3.12 ]] || unknown
    check_root=$record/work
    install -d -m 0755 "$check_root" "$check_root/fixture" "$check_root/usr/bin" \
      "$check_root/usr/lib/python3.12" "$check_root/usr/lib/aarch64-linux-gnu" "$check_root/dev"
    ln -s usr/lib "$check_root/lib"
    ln -s aarch64-linux-gnu/ld-linux-aarch64.so.1 "$check_root/usr/lib/ld-linux-aarch64.so.1"
    printf '%s' "$candidate_check_payload" | base64 --decode > "$check_root/fixture/percent.py" || unknown
    # shellcheck disable=SC2154
    printf '%s\n' "$candidate_check_recipe" > "$check_root/fixture/check.py"
    printf '%s  %s\n' "$check_source" "$check_root/fixture/percent.py" "$check_definition" "$check_root/fixture/check.py" |
      sha256sum --check --status || unknown
    chmod 0444 "$check_root/fixture/percent.py" "$check_root/fixture/check.py"
  else
    mkdir -p -- "$record/work/repo" "$record/work/home"
  fi
  if [[ $candidate = true ]]; then
    [[ ${candidate_payload:-} = IyBEaXNwb3NhYmxlIGZhY3RvcnkgZml4dHVyZQo= ]] || unknown
    printf '%s' "$candidate_payload" | base64 --decode > "$record/work/repo/README.md"
    chmod 0755 "$record/work" "$record/work/repo" "$record/work/home"
    chown factoryworker:factoryworker -- "$record/work/repo/README.md"
# BEGIN CLAUDE FIXTURE
  elif [[ $claude_launch = true ]]; then
    claude_stage || unknown
# END CLAUDE FIXTURE
# BEGIN CLAUDE REVIEW
  elif [[ $claude_review_launch = true ]]; then
    claude_review_stage || unknown
# END CLAUDE REVIEW
  elif [[ $verification = false ]]; then
    git_dir=()
    if [[ -n $prepared_manifest ]]; then
      git_dir=(--separate-git-dir "$record/work/git")
    fi
    env -i PATH=/usr/bin:/bin GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
      git -C "$record/work/repo" -c init.defaultBranch=main init --quiet --template= --object-format=sha256 "${git_dir[@]}"
    chown -R factoryworker:factoryworker -- "$record/work"
  fi
  install -m 0600 /dev/null "$record/stdout"
  install -m 0600 /dev/null "$record/stderr"
  remaining=$(( deadline - $(date +%s) ))
  (( remaining > 0 && remaining <= 600 )) || unknown
  workload=() native_options=() internal_limit=$limit task_limit=16
  writable=/run/factory-work
  unit_user=(-p 'User=factoryworker' -p 'Group=factoryworker')
  workspace_mounts=(-p "BindPaths=$record/work:/run/factory-work" -p 'WorkingDirectory=/run/factory-work/repo')
  workspace_home=/run/factory-work/home
  protect_control_groups=yes
  if [[ $verification = true ]]; then
    if (( remaining > 5 )); then remaining=5; fi
    writable='' workspace_home=/fixture internal_limit=4096 task_limit=6
    # This root has no cgroup filesystem. The systemd compatibility mount
    # used by ProtectControlGroups also mounts proc, which we omit here.
    protect_control_groups=no
    check_user=fcheck-${unit:8:22}
    unit_user=(-p 'DynamicUser=yes' -p "User=$check_user" -p "Group=$check_user")
    workspace_mounts=(-p "RootDirectory=$check_root" -p 'MountAPIVFS=no' -p 'WorkingDirectory=/fixture'
      -p 'BindReadOnlyPaths=/usr/bin/python3.12 /usr/bin/env /usr/lib/python3.12 /usr/lib/aarch64-linux-gnu')
    native_options=(-p 'CapabilityBoundingSet=' -p 'RestrictAddressFamilies=AF_UNIX' -p 'MemoryMax=96M')
    # shellcheck disable=SC2154
    workload=(/usr/bin/python3.12 -I -B -S /fixture/check.py "$(id -u factoryworker)" "$candidate_check_inputs_b64")
  elif [[ $candidate = true ]]; then
    writable=/run/factory-work/repo
    native_options=(-p "InaccessiblePaths=$state_root" -p 'ProtectProc=invisible' -p 'ProtectKernelTunables=yes')
    # No Git directory, controller storage, or user-selected command is staged.
    # The fixed workload checks ordinary path access before making a single edit.
    # shellcheck disable=SC2016
    workload=(/bin/bash -c '
      set -euo pipefail
      deadline=$1 span=$2
      before_deadline() { (( ${EPOCHREALTIME%%.*} < deadline )) || exit 124; }
      before_deadline
      [[ ! -e .git && ! -r /var/lib/factory-worker && ! -w /run/factory-work && ! -w /etc ]]
      [[ -f README.md && -w README.md && ! -w . ]]
      remaining_us=$(( deadline * 1000000 - ${EPOCHREALTIME/./} ))
      (( remaining_us > 0 )) || exit 124
      printf -v duration "%d.%06ds" "$(( remaining_us / 1000000 ))" "$(( remaining_us % 1000000 ))"
      /usr/bin/timeout --kill-after=1s "$duration" /usr/bin/sleep "$span"
      before_deadline
      printf "\nScoped worker edit.\n" >> README.md
    ' fixture "$deadline" "$span")
  elif [[ -n $profile ]]; then
    native_prepared || unknown
    if "$native_gateway" && [[ -z $prepared_manifest ]]; then unknown; fi
    if [[ -n $prepared_manifest ]]; then
      native_prepare_compiled || unknown
    else
      native_prepare
    fi
    native_start_gate
    remaining=$(( deadline - $(date +%s) ))
    (( remaining > 0 && remaining <= 600 )) || unknown
    # The embedded native recipe defines the command and verifies its port.
    # shellcheck disable=SC2154
    workload=(/bin/bash -c "$native_client" fixture "$deadline" "$port")
    native_options=(-p "JoinsNamespaceOf=$gate_unit" -p "BindsTo=$gate_unit" -p "After=$gate_unit"
      -p "BindReadOnlyPaths=$record/native.toml:/run/factory-work/codex-home/config.toml"
      -p 'ReadOnlyPaths=/run/factory-work/repo')
    if [[ -n $prepared_manifest ]]; then
      # The supported compiled layout is fixed. The mounts are verified inside
      # the unit before the credential-free fixture binary starts.
      # shellcheck disable=SC2154
      workload=(/bin/bash -c "$native_client" fixture "$deadline" "$port" \
        "$prepared_manifest" "$prepared_revision" "$prepared_config" "$record/work")
      writable="/run/factory-work/home /run/factory-work/codex-home"
      if "$native_gateway"; then
        if "$native_reviewed_gateway"; then
          workload+=(reviewed-gateway)
        else
          workload+=(synthetic-gateway)
        fi
        native_options+=(
          -p "LoadCredential=gateway-token:/run/factory-gateway-fixture/$unit.token"
          -p 'InaccessiblePaths=/run/factory-gateway-fixture')
      fi
      native_options+=(
        -p 'ReadOnlyPaths=/run/factory-work/git'
        -p "InaccessiblePaths=$state_root"
        -p "BindReadOnlyPaths=$record/work/git:/run/factory-work/git"
        -p "BindReadOnlyPaths=$record/approved/instructions.md:/run/factory-work/instructions.md"
        -p "BindReadOnlyPaths=$record/approved/skills:/run/factory-work/home/.agents/skills"
        -p "BindReadOnlyPaths=$record/responder.py:/run/factory-work/verify-profile.py"
        -p "BindReadOnlyPaths=$record/empty-system-config:/etc/codex"
        -p "BindReadOnlyPaths=$record/empty-system-config:/.agents/skills"
        -p "BindReadOnlyPaths=$record/empty-system-config:/run/.agents/skills"
        -p "BindReadOnlyPaths=$record/empty-system-config:/run/factory-work/.agents/skills"
        -p "BindReadOnlyPaths=$record/empty-system-config:/run/factory-work/repo/.agents/skills"
        -p "BindReadOnlyPaths=$record/empty-system-config:/run/factory-work/repo/.codex")
    else
      native_options+=(-p 'ReadOnlyPaths=/run/factory-work/instructions.md')
      if [[ -d /etc/codex ]]; then
        native_options+=(-p "BindReadOnlyPaths=$record/empty-system-config:/etc/codex")
      fi
    fi
    internal_limit=1048576
    task_limit=32
# BEGIN CLAUDE FIXTURE
  elif [[ $claude_launch = true ]]; then
    workspace_name=${unit%.service}
    workspace_home=/run/$workspace_name
    writable='' internal_limit=1048576 task_limit=32
    unit_user=(-p 'DynamicUser=yes' -p "RuntimeDirectory=$workspace_name" -p 'RuntimeDirectoryMode=0700')
    workspace_mounts=(-p "BindReadOnlyPaths=$record/work:/run/factory-work"
      -p 'WorkingDirectory=/run/factory-work/repo')
    native_options=(-p "InaccessiblePaths=$state_root" -p 'ProtectProc=invisible' -p 'ProtectKernelTunables=yes'
      -p 'CapabilityBoundingSet=' -p 'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK' -p 'MemoryMax=512M')
    if [[ -d /etc/claude-code ]]; then
      native_options+=(-p "BindReadOnlyPaths=$record/work/empty-config:/etc/claude-code")
    fi
    workload=(/usr/bin/python3 -I -B /run/factory-work/fixture.py "$deadline" "$span")
# END CLAUDE FIXTURE
# BEGIN CLAUDE REVIEW
  elif [[ $claude_review_launch = true ]]; then
    claude_review_unit
# END CLAUDE REVIEW
  else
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
  # Its independent session is still in the unit cgroup. Bound the sleep
  # directly as well because the outer timeout signals its own process group.
  budget_us=$(( $1 * 1000000 - ${EPOCHREALTIME/./} ))
  requested_us=$(( $2 * 1000000 ))
  (( budget_us > 0 )) || exit 124
  sleep_us=$(( requested_us < budget_us ? requested_us : budget_us ))
  printf -v duration "%d.%06ds" "$(( sleep_us / 1000000 ))" "$(( sleep_us % 1000000 ))"
  /usr/bin/setsid --fork --wait /usr/bin/sleep "$duration"
  (( sleep_us == requested_us )) || exit 124
  before_deadline "$1"
  printf "fixture: complete\n"
' fixture "$deadline" "$span"
FIXTURE
)
    workload=(/bin/bash -c "$fixture" fixture "$deadline" "$span")
  fi
  # shellcheck disable=SC2016
  systemd-run --quiet --unit "$unit" --expand-environment=no \
    -p 'Type=exec' -p 'ExitType=cgroup' -p 'RemainAfterExit=yes' -p 'Restart=no' \
    -p 'KillMode=control-group' -p 'TimeoutStopSec=3s' -p "TimeoutStartSec=${remaining}s" -p "RuntimeMaxSec=${remaining}s" \
    -p "ConditionPathExists=!$record/fence" "${unit_user[@]}" \
    -p 'NoNewPrivileges=yes' -p 'PrivateNetwork=yes' -p 'PrivateTmp=yes' -p 'PrivateDevices=yes' \
    -p 'ProtectHome=yes' -p 'ProtectSystem=strict' -p "ProtectControlGroups=$protect_control_groups" \
    -p 'InaccessiblePaths=-/run/dbus -/run/user' \
    "${workspace_mounts[@]}" -p "ReadWritePaths=$writable" \
    -p "LimitFSIZE=$internal_limit" -p 'LimitCORE=0' -p "TasksMax=$task_limit" \
    -p "StandardOutput=file:$record/stdout" -p "StandardError=file:$record/stderr" \
    "${native_options[@]}" \
    /usr/bin/env -i "HOME=$workspace_home" PATH=/usr/bin:/bin LC_ALL=C \
    "${workload[@]}" >&2 || unknown
fi

gate_live=false
if [[ -n $profile ]]; then
  read_gate
  if [[ $active = active && $sub = running && -n $gate_invocation ]] && grep -Fxq 'populated 1' "$gate_group/cgroup.events"; then
    gate_live=true
  fi
fi
read_unit
learn_invocation
if [[ $operation = stop || -f $record/fence ]]; then
  if [[ ! -f $record/fence ]]; then persist "$record/fence" "$digest"; fi
  unload
  if [[ -n $profile ]]; then read_gate; unload "$gate_unit"; fi
  report_fenced
fi

if [[ $load = loaded && -n $invocation ]]; then
  if [[ $active = active && $sub = running && $group = "$expected_group" ]] && grep -Fxq "populated 1" "$group_dir/cgroup.events"; then
    if [[ -n $profile ]]; then
      [[ $gate_live = true ]] || unknown
      report_gate false
    fi
# BEGIN CLAUDE FIXTURE
    if [[ $claude_launch = true ]]; then
      printf 'profile_sha256=%s\n' "$claude_profile_sha256"
    fi
# END CLAUDE FIXTURE
# BEGIN CLAUDE REVIEW
    if [[ $claude_review_launch = true ]]; then
      printf 'profile_sha256=%s\n' "$claude_review_profile_sha256"
    fi
# END CLAUDE REVIEW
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
    if [[ -n $profile && $status = 0 && -n $gate_invocation ]]; then
      if "$native_reviewed_gateway"; then
        if provider_result=$(/usr/bin/python3 -I -B "$record/responder.py" verify-provider "$record"); then
          persist "$record/native_provider_result" "$provider_result"
        fi
      elif native_artifact=$(/usr/bin/python3 -I -B "$record/responder.py" verify "$record"); then
        [[ $native_artifact =~ ^[0-9a-f]{64}$ ]] || unknown
        persist "$record/native_artifact" "$native_artifact"
      fi
    fi
    if [[ $candidate = true && $status = 0 ]]; then
      readme=$record/work/repo/README.md
      if [[ -f $readme && ! -L $readme ]] &&
        cmp -s -- "$readme" <(printf '# Disposable factory fixture\n\nScoped worker edit.\n'); then
        artifact=$(sha256sum -- "$readme")
        payload=$(base64 --wrap=0 -- "$readme")
        persist "$record/candidate_result" "${artifact%% *}:$payload"
      fi
    fi
    persist "$record/exit" "$status"
    persist "$record/fence" "$digest"
    unload
    if [[ -n $profile ]]; then read_gate; unload "$gate_unit"; fi
    report_fenced
  fi
fi
unknown
