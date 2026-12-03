# shellcheck shell=bash disable=SC2034,SC2154
# Rendered only for the separately pinned two-skill reviewer fixture.
claude_review_stage() {
  claude_prepared || return 1
  [[ -n ${claude_review_payload:-} && ${#claude_review_payload} -le 98304 &&
     $claude_review_payload =~ ^[A-Za-z0-9+/=]+$ ]] || return 1
  chmod 0755 "$record/work" "$record/work/repo" || return 1
  rmdir -- "$record/work/home" || return 1
  install -d -m 0755 "$record/work/empty-config" || return 1
  printf '%s\n' "$claude_responder" > "$record/work/claude.py" || return 1
  printf '%s\n' "$claude_review_responder" > "$record/work/review.py" || return 1
  chmod 0444 "$record/work/claude.py" "$record/work/review.py" || return 1
  printf '%s' "$claude_review_payload" | base64 --decode |
    /usr/bin/python3 -I -B "$record/work/review.py" stage "$record/work" "$prepared_manifest" "$prepared_revision" "$prepared_config" ||
    return 1
  unset claude_review_payload
}

claude_review_unit() {
  local workspace_name=${unit%.service}
  workspace_home=/run/$workspace_name
  writable='' internal_limit=1048576 task_limit=32
  unit_user=(-p 'DynamicUser=yes' -p "RuntimeDirectory=$workspace_name" -p 'RuntimeDirectoryMode=0700')
  workspace_mounts=(-p "BindReadOnlyPaths=$record/work:/run/factory-work"
    -p 'WorkingDirectory=/run/factory-work/repo')
  native_options=(-p "InaccessiblePaths=$state_root -/run/factory-gateway-fixture"
    -p 'ProtectProc=invisible' -p 'ProtectKernelTunables=yes'
    -p 'CapabilityBoundingSet=' -p 'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK' -p 'MemoryMax=512M')
  if [[ -d /etc/claude-code ]]; then
    native_options+=(-p "BindReadOnlyPaths=$record/work/empty-config:/etc/claude-code")
  fi
  workload=(/usr/bin/python3 -I -B /run/factory-work/review.py run "$deadline" "$span"
    "$prepared_manifest" "$prepared_revision" "$prepared_config")
}

claude_review_result() {
  local encoded part bytes
  [[ -f $record/exit && $(cat "$record/exit") = 0 && -s $record/stdout ]] || return 0
  bytes=$(stat -c %s "$record/stdout") || return 0
  [[ $bytes -le $limit && $bytes -le 4096 ]] || return 0
  encoded=$(base64 --wrap=0 -- "$record/stdout") || return 1
  for ((part=0; part*200<${#encoded}; part++)); do
    printf 'claude_review_%s=%s\n' "$part" "${encoded:part*200:200}"
  done
}
