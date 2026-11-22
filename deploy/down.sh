#!/usr/bin/env bash
set -euo pipefail

deploy_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
env_file="$deploy_dir/.env"
remove_volumes=false

command -v docker >/dev/null 2>&1 || { echo "docker is required" >&2; exit 1; }
docker compose version >/dev/null 2>&1 || { echo "Docker Compose v2 is required" >&2; exit 1; }

# shellcheck disable=SC1091
source "$deploy_dir/common.sh"
yunpan_assert_compose_owner "$deploy_dir"

[[ -f "$env_file" ]] || { echo "Missing $env_file; run ./deploy/init-env.sh first." >&2; exit 1; }

if [[ ${1:-} == "--volumes" ]]; then
  remove_volumes=true
elif (($#)); then
  echo "Usage: ./deploy/down.sh [--volumes]" >&2
  exit 2
fi

args=(--env-file "$env_file" -f "$deploy_dir/compose.yaml" --profile app --profile client-cache --profile ai --profile ai-split --profile parser --profile distributed --profile redis-split --profile observability --profile search --profile search-external down --remove-orphans)
if [[ "$remove_volumes" == true ]]; then
  args+=(--volumes)
fi

docker compose "${args[@]}"
