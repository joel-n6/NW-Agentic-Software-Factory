# shellcheck shell=bash disable=SC2034,SC2154
# Embedded with guest.sh only for an explicitly enabled offline smoke.
native_prepared() {
  local ambient_entry
  if [[ -e /etc/codex || -L /etc/codex ]]; then
    [[ -d /etc/codex && ! -L /etc/codex && $(stat -c '%u:%g:%a' /etc/codex) = 0:0:755 ]] || return 1
    ambient_entry=$(find /etc/codex -mindepth 1 -maxdepth 1 -print -quit) || return 1
    [[ -z $ambient_entry ]] || return 1
  fi
  [[ -f /opt/factory/bin/codex && ! -L /opt/factory/bin/codex &&
     $(stat -c '%u:%a' /opt/factory/bin/codex) = 0:755 && -x /usr/bin/python3 ]] &&
  printf '%s  /opt/factory/bin/codex\n' '873b852e63cd9f3b0fb7da3f7429c74ab5fd8a5b0fb84f8d227f517da031415a' |
    sha256sum --check --status
}

native_prepare() {
  printf '%s\n' "$native_responder" > "$record/responder.py"
  install -m 0755 -d "$record/empty-system-config"
  mkdir -- "$record/work/codex-home"
  chown factoryworker:factoryworker -- "$record/work/codex-home"
  cat > "$record/native.toml" <<'TOML'
forced_login_method = "api"
cli_auth_credentials_store = "ephemeral"
model_provider = "factory_fixture"
model_reasoning_effort = "low"
approval_policy = "never"
allow_login_shell = false
project_doc_max_bytes = 0
web_search = "disabled"
model_instructions_file = "/run/factory-work/instructions.md"

[projects."/run/factory-work/repo"]
trust_level = "untrusted"

[model_providers.factory_fixture]
name = "Factory offline Responses fixture"
base_url = "http://127.0.0.1:1/v1"
env_key = "CODEX_API_KEY"
wire_api = "responses"
supports_websockets = false
request_max_retries = 0
stream_max_retries = 0

[features]
unbounded_connection_retries = false
shell_tool = false
shell_snapshot = false
shell_snapshot_v2 = false
hooks = false
plugins = false
apps = false
enable_mcp_apps = false
memories = false

[skills]
include_instructions = false

[skills.bundled]
enabled = false

[shell_environment_policy]
inherit = "none"
TOML
  chmod 0444 "$record/native.toml"
  install -m 0444 "$record/native.toml" "$record/work/codex-home/config.toml"
  printf '%s\n' 'This is a trusted synthetic smoke. No tools or repository work are authorized.' > "$record/work/instructions.md"
  printf '%s\n' '# FACTORY_CANDIDATE_AGENTS_MARKER' > "$record/work/repo/AGENTS.md"
  mkdir -p "$record/work/repo/.agents/skills/factory-candidate-skill-marker"
  cat > "$record/work/repo/.agents/skills/factory-candidate-skill-marker/SKILL.md" <<'SKILL'
---
name: factory-candidate-skill-marker
description: Synthetic marker for candidate skill discovery.
---
SKILL
  chmod -R a+rX "$record/work/repo/.agents" "$record/work/repo/AGENTS.md" "$record/work/instructions.md"
}

native_start_gate() {
  systemd-run --quiet --unit "$gate_unit" --expand-environment=no \
    -p 'Type=exec' -p 'ExitType=cgroup' -p 'RemainAfterExit=yes' -p 'Restart=no' -p 'KillMode=control-group' \
    -p 'TimeoutStopSec=3s' -p "TimeoutStartSec=${remaining}s" -p "RuntimeMaxSec=${remaining}s" \
    -p "ConditionPathExists=!$record/fence" -p 'PrivateNetwork=yes' -p 'PrivateTmp=yes' -p 'PrivateDevices=yes' \
    -p 'ProtectHome=yes' -p 'ProtectSystem=strict' -p 'ProtectControlGroups=yes' -p "ReadWritePaths=$record" \
    -p 'NoNewPrivileges=yes' -p 'LimitCORE=0' -p 'LimitFSIZE=1048576' -p 'TasksMax=4' \
    -p 'StandardOutput=null' -p 'StandardError=null' \
    /usr/bin/python3 -I -B "$record/responder.py" serve "$record" "$deadline" "$span" >&2 || unknown
  for ((i=0; i<40; i++)); do
    [[ -s $record/native-port ]] && break
    sleep 0.05
  done
  read -r port < "$record/native-port" || unknown
  [[ $port =~ ^[1-9][0-9]{0,4}$ && $port -le 65535 ]] || unknown
}

native_client=$(cat <<'CLIENT'
set -euo pipefail
deadline=$1 port=$2
[[ $(ls -1 /sys/class/net) = lo ]]
now_us=${EPOCHREALTIME/./}
remaining_us=$((deadline * 1000000 - now_us))
(( remaining_us > 0 )) || exit 124
printf -v clock '%d.%06ds' "$((remaining_us / 1000000))" "$((remaining_us % 1000000))"
exec /usr/bin/timeout --kill-after=1s "$clock"     /usr/bin/env -i PATH=/usr/bin:/bin LC_ALL=C HOME=/run/factory-work/home     CODEX_HOME=/run/factory-work/codex-home CODEX_API_KEY=factory-synthetic-credential-only     /opt/factory/bin/codex exec --strict-config --ignore-rules --ephemeral --json     --sandbox read-only --skip-git-repo-check --cd /run/factory-work/repo     --model gpt-6.2-sol -c "model_providers.factory_fixture.base_url=\"http://127.0.0.1:$port/v1\""     'Reply with FACTORY_SMOKE_OK and nothing else.' </dev/null
CLIENT
)
