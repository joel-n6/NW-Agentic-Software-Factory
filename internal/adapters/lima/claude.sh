# shellcheck shell=bash disable=SC2154
# This overlay is rendered only for the pinned Claude Code fixture.
claude_prepared() {
  local binary=/opt/factory/bin/claude ambient
  [[ -f $binary && ! -L $binary && $(stat -c '%u:%g:%a' -- "$binary") = 0:0:755 && -x /usr/bin/python3 ]] || return 1
  printf '%s  %s\n' '50c305fcb8912851ce774429131d94ed6f84edbe3d8d0ed7a59dade5d893acc0' "$binary" |
    sha256sum --check --status || return 1
  if [[ -e /etc/claude-code || -L /etc/claude-code ]]; then
    [[ -d /etc/claude-code && ! -L /etc/claude-code && $(stat -c '%u:%g:%a' /etc/claude-code) = 0:0:755 ]] || return 1
    ambient=$(find /etc/claude-code -mindepth 1 -maxdepth 1 -print -quit) || return 1
    [[ -z $ambient ]] || return 1
  fi
}

claude_stage() {
  claude_prepared || return 1
  chmod 0755 "$record/work" "$record/work/repo"
  rmdir -- "$record/work/home"
  install -d -m 0755 "$record/work/empty-config"
  printf '%s\n' "$claude_responder" > "$record/work/fixture.py"
  printf '%s\n' 'FACTORY_CLAUDE_AMBIENT_MARKER' > "$record/work/repo/CLAUDE.md"
  chmod 0444 "$record/work/fixture.py" "$record/work/repo/CLAUDE.md"
}

claude_cleanup() {
  local runtime_dir=/run/${unit%.service} path
  for path in "$runtime_dir" "/run/private/${unit%.service}"; do
    [[ ! -e $path && ! -L $path ]] || return 1
  done
  rm -rf --one-file-system -- "$record/work" || return 1
  [[ ! -e $record/work && ! -L $record/work ]] && sync -f "$record"
}

claude_output_available() {
  local bytes
  [[ -s $record/stdout ]] || return 1
  bytes=$(stat -c %s "$record/stdout") || return 1
  [[ $bytes -le $limit && $bytes -le 1024 ]]
}

claude_result() {
  local encoded part
  [[ -f $record/exit && $(cat "$record/exit") = 0 ]] || return 0
  # A missing or clipped proof is reconciled by the host, which still observes
  # the actual process exit code and independently checks the receipt.
  claude_output_available || return 0
  encoded=$(base64 --wrap=0 -- "$record/stdout") || return 1
  for ((part=0; part*200<${#encoded}; part++)); do
    printf 'claude_result_%s=%s\n' "$part" "${encoded:part*200:200}"
  done
}
