#!/bin/sh
set -eu
. ./deploy/stack.sh

usage() { echo 'usage: ./dev env {up|reset|destroy|exec SERVICE COMMAND...|run COMMAND...|migrate [OPTIONS]}' >&2; exit 2; }
action=${1:-}
[ "$#" -gt 0 ] || usage
shift
case "$action" in
    up|reset|destroy) [ "$#" = 0 ] || usage ;;
    exec) [ "$#" -ge 2 ] || usage ;;
    run) [ "$#" -ge 1 ] || usage ;;
    migrate) ;;
    *) usage ;;
esac
# Derive ownership from the canonical checkout path, even if dev state was copied or lost.
if command -v sha256sum >/dev/null 2>&1; then hash=sha256sum; else hash='shasum -a 256'; fi
checkout=$(printf '%s' "$PWD" | $hash | cut -c1-24)
project=things-dev-$checkout
work="$PWD/.bin/dev-env"
THINGS_DATABASE=things

if [ "$action" = reset ] || [ "$action" = destroy ]; then
    # Compose interpolates the model for down. It needs no live credentials to remove this project.
    export THINGS_DATABASE THINGS_POSTGRES_PASSWORD=unused THINGS_OWNER_PASSWORD=unused
    export THINGS_CLICKHOUSE_PASSWORD=unused THINGS_RABBITMQ_ADMIN_PASSWORD=unused THINGS_VALKEY_PASSWORD=unused
    compose --profile '*' down --volumes
    rm -rf -- "$work"
    if [ "$action" = destroy ]; then echo "Destroyed $project"; exit; fi
    action=up
fi

if [ "$action" = up ]; then
    prepare_compiler
    mkdir -p "$work/objects"
    if [ ! -f "$work/credentials" ]; then
        if [ -n "$(docker volume ls -q --filter "label=com.docker.compose.project=$project")" ]; then
            echo "Credentials missing for existing $project data. Restore .bin/dev-env or use ./dev env reset." >&2
            exit 1
        fi
        write_credentials "$work/credentials.new"
        mv "$work/credentials.new" "$work/credentials"
    fi
fi
[ -f "$work/credentials" ] || { echo 'Start this checkout with ./dev env up first.' >&2; exit 1; }
load_credentials "$work/credentials"
THINGS_POSTGRES_DSN=$(postgres_url "$THINGS_DATABASE")
THINGS_CLICKHOUSE_DSN=$(clickhouse_url clickhouse:9000)
THINGS_RABBITMQ_CONFIG_FILE=/work/rabbit.json
export THINGS_POSTGRES_DSN THINGS_CLICKHOUSE_DSN THINGS_RABBITMQ_CONFIG_FILE

case "$action" in
    up)
        if [ ! -f "$work/rabbit.json" ]; then
            write_rabbit_config "$work/rabbit.json.new" things
            mv "$work/rabbit.json.new" "$work/rabbit.json"
        fi
        compile_tools platform
        start_services postgres clickhouse rabbit valkey
        for store in postgres clickhouse rabbitmq; do
            run_tool "$image" ./platform migrate --store "$store"
            run_tool "$image" ./platform migrate --store "$store" --check
        done
        printf 'Ready: project=%s network=%s_default files=%s/objects\n' "$project" "$project" "$work"
        ;;
    exec) compose exec -T "$@" ;;
    run)
        prepare_compiler
        THINGS_VALKEY_URL="valkey://:$THINGS_VALKEY_PASSWORD@valkey:6379"
        export THINGS_VALKEY_URL
        run_tool -v "$PWD:/src:ro" -w /src -e THINGS_VALKEY_URL -e THINGS_FILE_ROOT=/work/objects "$image" "$@"
        ;;
    migrate)
        prepare_compiler
        run_tool "$image" ./platform migrate "$@"
        ;;
esac
