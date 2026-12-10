#!/usr/bin/env bash
set -euo pipefail

deploy_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
root_dir=$(cd -- "$deploy_dir/.." && pwd)

case "${1:-}" in
  api|cache-worker|ai-cache-worker|worker|aisvc|core-internal|ai-query|ai-command|core-rpc-worker|ai-content-worker|ai-embedding-worker|ai-summary-worker|ai-text-projector|ai-vector-projector|ai-migrate|parser-svc|async-control|core-outbox-relay|ai-outbox-relay|gc-worker|upload-worker|object-worker|media-worker|search-indexer|async-import|async-admin|cache-domain-admin|cache-reader-init|reader-init|ai-reader-init|migrate) target=$1; shift ;;
  *)
    echo "Usage: ./deploy/local-run.sh {api|cache-worker|ai-cache-worker|async-control|core-outbox-relay|ai-outbox-relay|upload-worker|object-worker|media-worker|gc-worker|core-internal|ai-query|ai-command|core-rpc-worker|ai-content-worker|ai-embedding-worker|ai-summary-worker|ai-text-projector|ai-vector-projector|ai-migrate|parser-svc|async-import|async-admin|reader-init|ai-reader-init|migrate} [args...]" >&2
    exit 2
    ;;
esac

# shellcheck disable=SC1091
task_metrics_addr=${WORKER_METRICS_ADDR:-}
source "$deploy_dir/local-env.sh"
if [[ "$target" == cache-domain-admin ]]; then exec python3 "$deploy_dir/cache-domain-admin.py" "$@"; fi
if [[ "$target" == cache-reader-init ]]; then
  python3 "$deploy_dir/cache-access-init.py"
  exec psql -X -q "$ASYNC_CONTROL_DSN" -f "$deploy_dir/cache-control-init.sql"
fi
if [[ "$target" == ai-reader-init ]]; then
 exec docker compose --env-file "$deploy_dir/.env" -f "$deploy_dir/compose.yaml" --profile app --profile ai-split run --rm ai-role-init
fi
if [[ "$target" == reader-init ]]; then
  exec docker compose --env-file "$deploy_dir/.env" -f "$deploy_dir/compose.yaml" --profile app run --rm --no-deps async-reader-init
fi
if [[ -n "$task_metrics_addr" ]]; then
  export WORKER_METRICS_ADDR=$task_metrics_addr
elif [[ ${WORKER_METRICS_ADDR:-:8083} == :8083 ]]; then
  case "$target" in
    async-control|worker) metrics_port=18083 ;;
    core-outbox-relay) metrics_port=18084 ;;
    upload-worker) metrics_port=18085 ;;
    object-worker) metrics_port=18086 ;;
    media-worker) metrics_port=18087 ;;
    gc-worker) metrics_port=18088 ;;
    core-rpc-worker) metrics_port=18101 ;;
    ai-command) metrics_port=18102 ;;
    cache-worker) metrics_port=18100 ;;
    ai-cache-worker) metrics_port=18103 ;;
    ai-outbox-relay) metrics_port=18104 ;;
    aisvc) metrics_port=18089 ;;
    parser-svc) metrics_port=18090 ;;
    search-indexer) metrics_port=18091 ;;
    core-internal) metrics_port=18092 ;;
    ai-query) metrics_port=18093 ;;
    ai-content-worker) metrics_port=18095 ;;
    ai-embedding-worker) metrics_port=18096 ;;
    ai-summary-worker) metrics_port=18097 ;;
    ai-text-projector) metrics_port=18098 ;;
    ai-vector-projector) metrics_port=18099 ;;
    *) metrics_port=18100 ;;
  esac
  export WORKER_METRICS_ADDR="127.0.0.1:$metrics_port"
fi
case "$target" in
  cache-worker)
    export APP_ROLE=cache-worker
    export ASYNC_CONTROL_DSN="${CORE_CACHE_CONTROL_DSN:-postgres://yunpan_core_cache_control:${CORE_CACHE_CONTROL_PASSWORD:-}@${infra_host}:${ASYNC_POSTGRES_PORT:-5433}/${ASYNC_POSTGRES_DB:-yunpan_control}?sslmode=disable}"
    export ASYNC_CONTROL_DSN="${ASYNC_CONTROL_DSN//@async-postgres:5432/@${infra_host}:${ASYNC_POSTGRES_PORT:-5433}}"
    unset AI_QUERY_DSN AI_COMMIT_DSN AI_MIGRATION_DSN AI_CONTROL_MIGRATION_DSN AI_INTENT_MIGRATION_DSN AI_OUTBOX_DSN CORE_OUTBOX_DSN POSTGRES_PRIMARY_DSN POSTGRES_DSN
    ;;
  ai-cache-worker)
    export APP_ROLE=ai-cache-worker
    export ASYNC_CONTROL_DSN="${AI_CACHE_CONTROL_DSN:-postgres://yunpan_ai_cache_control:${AI_CACHE_CONTROL_PASSWORD:-}@${infra_host}:${ASYNC_POSTGRES_PORT:-5433}/${ASYNC_POSTGRES_DB:-yunpan_control}?sslmode=disable}"
    export ASYNC_CONTROL_DSN="${ASYNC_CONTROL_DSN//@async-postgres:5432/@${infra_host}:${ASYNC_POSTGRES_PORT:-5433}}"
    unset POSTGRES_PRIMARY_DSN POSTGRES_DSN POSTGRES_READONLY_DSN CACHE_RECEIPT_DSN CORE_OUTBOX_DSN AI_OUTBOX_DSN AI_QUERY_DSN AI_MIGRATION_DSN AI_CONTROL_MIGRATION_DSN AI_INTENT_MIGRATION_DSN
    target=cache-worker
    ;;
  core-outbox-relay)
    unset POSTGRES_PRIMARY_DSN POSTGRES_DSN POSTGRES_READONLY_DSN CACHE_RECEIPT_DSN AI_QUERY_DSN AI_COMMIT_DSN AI_MIGRATION_DSN AI_CONTROL_MIGRATION_DSN AI_INTENT_MIGRATION_DSN AI_OUTBOX_DSN RABBITMQ_URL
    ;;
  ai-outbox-relay)
    unset POSTGRES_PRIMARY_DSN POSTGRES_DSN POSTGRES_READONLY_DSN CACHE_RECEIPT_DSN AI_QUERY_DSN AI_COMMIT_DSN AI_MIGRATION_DSN AI_CONTROL_MIGRATION_DSN AI_INTENT_MIGRATION_DSN CORE_OUTBOX_DSN RABBITMQ_URL
    ;;
  async-control|worker)
    unset CORE_OUTBOX_DSN AI_OUTBOX_DSN
    unset POSTGRES_PRIMARY_DSN POSTGRES_DSN POSTGRES_READONLY_DSN CACHE_RECEIPT_DSN AI_QUERY_DSN AI_COMMIT_DSN AI_MIGRATION_DSN AI_CONTROL_MIGRATION_DSN AI_INTENT_MIGRATION_DSN
    ;;
esac
cd "$root_dir/backend"
exec go run "./cmd/$target" "$@"
