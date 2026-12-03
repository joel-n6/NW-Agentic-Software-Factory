#!/usr/bin/env bash
set -euo pipefail

if [[ "$#" -lt 1 || "$#" -gt 3 || "$1" != /* ]]; then
  echo "Usage: $0 /absolute/path/to/disposable-state-directory [port] [http-port]" >&2
  exit 2
fi

repo_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
# shellcheck source-path=SCRIPTDIR/.. source=deploy/local/versions.env
source "$repo_dir/deploy/local/versions.env"
state_dir="$1"
port="${2:-7233}"
http_port="${3:-}"
if [[ ! "$port" =~ ^[1-9][0-9]{0,4}$ ]] || (( port > 65535 )); then
  echo "Port must be an integer between 1 and 65535." >&2
  exit 2
fi

if [[ -n "$http_port" ]]; then
  if [[ ! "$http_port" =~ ^[1-9][0-9]{0,4}$ ]] || (( http_port > 65535 || http_port == port )); then
    echo "HTTP port must be an integer between 1 and 65535 distinct from the gRPC port." >&2
    exit 2
  fi
fi

if ! command -v temporal >/dev/null; then
  echo "Install Temporal CLI $TEMPORAL_CLI_VERSION before starting the fixture." >&2
  exit 1
fi
version="$(temporal --version)"
if [[ "$version" != "temporal version $TEMPORAL_CLI_VERSION (Server $TEMPORAL_SERVER_VERSION,"* ]]; then
  echo "Expected Temporal CLI $TEMPORAL_CLI_VERSION (Server $TEMPORAL_SERVER_VERSION). Found: $version" >&2
  exit 1
fi

umask 077
if [[ ! -e "$state_dir" ]]; then
  mkdir -- "$state_dir"
fi
if [[ -L "$state_dir" || ! -d "$state_dir" || ! -O "$state_dir" ]]; then
  echo "Use a dedicated state directory you own." >&2
  exit 2
fi
state_dir="$(cd -- "$state_dir" && pwd -P)"
if [[ "$state_dir" == "$repo_dir" || "$state_dir" == "$repo_dir/"* ]] ||
   env -i PATH="$PATH" GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -C "$state_dir" rev-parse --git-dir >/dev/null 2>&1; then
  echo "Put the Temporal state directory outside Git repositories." >&2
  exit 2
fi

for file in "$state_dir"/temporal.sqlite*; do
  if [[ -L "$file" || -e "$file" && ! -f "$file" ]]; then
    echo "Temporal state files must be regular files." >&2
    exit 2
  fi
done

args=(--ip 127.0.0.1 --port "$port" --headless --db-filename "$state_dir/temporal.sqlite")
if [[ -n "$http_port" ]]; then
  args+=(--http-port "$http_port")
fi
exec temporal --disable-config-env --disable-config-file server start-dev "${args[@]}"
