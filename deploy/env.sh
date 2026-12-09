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
if command -v sha256sum >/dev/null 2>&1; then
    sum=$(printf '%s' "$PWD" | sha256sum)
else
    sum=$(printf '%s' "$PWD" | shasum -a 256)
fi
digest=${sum%% *}
case "$digest" in ''|*[!a-f0-9]*) echo 'Invalid checkout digest' >&2; exit 1 ;; esac
[ "${#digest}" = 64 ] || { echo 'Incomplete checkout digest' >&2; exit 1; }
project=$(printf 'things-dev-%.24s' "$digest")
work="$PWD/.bin/dev-env"
file_volume=${project}_object-data
THINGS_DATABASE=things

check_file_volume() {
    owner=$(docker volume inspect --format '{{index .Labels "com.docker.compose.project"}}' "$file_volume") &&
        [ "$owner" = "$project" ] && return 0
    echo "Expected checkout-owned object volume $file_volume. Restore it or use ./dev env reset." >&2
    return 1
}

prepare_dev_files() {
    if [ -f "$work/file-volume-ready" ]; then check_file_volume; return; fi
    # Old tools have the host directory mounted and can still write to it.
    helpers=$(docker ps -aq --filter "label=io.things.tool-project=$project")
    if [ -n "$helpers" ]; then
        echo 'Stop developer tools for this checkout and run ./dev env up again to import its files.' >&2
        return 1
    fi
    existing=$(docker volume ls -q --filter "name=^${file_volume}$")
    if [ -n "$existing" ]; then check_file_volume; fi
    compose run --rm --no-deps --pull missing -T -v "$work/objects:/legacy:ro" dev-files "$(id -u)" "$(id -g)"
    touch "$work/file-volume-ready"
}

if [ "$action" = reset ] || [ "$action" = destroy ]; then
    # Compose interpolates the model for down. It needs no live credentials to remove this project.
    export THINGS_DATABASE THINGS_POSTGRES_PASSWORD=unused THINGS_OWNER_PASSWORD=unused
    export THINGS_CLICKHOUSE_PASSWORD=unused THINGS_RABBITMQ_ADMIN_PASSWORD=unused THINGS_VALKEY_PASSWORD=unused
    destroy_stack
    rm -rf -- "$work"
    if [ "$action" = destroy ]; then echo "Destroyed $project"; exit; fi
    action=up
fi

if [ "$action" = up ]; then
    prepare_compiler
    mkdir -p "$work/objects"
    if [ ! -s "$work/credentials" ] || [ ! -s "$work/rabbit.json" ]; then
        volumes=$(docker volume ls -q --filter "label=com.docker.compose.project=$project")
        if [ -n "$volumes" ]; then
            echo "Credentials missing for existing $project data. Restore .bin/dev-env or use ./dev env reset." >&2
            exit 1
        fi
        write_credentials "$work/credentials.new"
        load_credentials "$work/credentials.new"
        write_rabbit_config "$work/rabbit.json.new" things
        # Until both files are ready, a later up must recognize the incomplete pair.
        rm -f "$work/rabbit.json"
        mv "$work/credentials.new" "$work/credentials"
        mv "$work/rabbit.json.new" "$work/rabbit.json"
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
        compile_tools platform
        prepare_dev_files
        start_services postgres clickhouse rabbit valkey
        for store in postgres clickhouse rabbitmq; do
            run_tool "$image" ./platform migrate --store "$store"
            run_tool "$image" ./platform migrate --store "$store" --check
        done
        printf 'Ready: project=%s network=%s_default files=/work/objects volume=%s\n' "$project" "$project" "$file_volume"
        ;;
    exec) compose exec -T "$@" ;;
    run)
        [ -f "$work/file-volume-ready" ] || { echo 'Run ./dev env up to initialize the object volume.' >&2; exit 1; }
        check_file_volume
        prepare_compiler >&2
        THINGS_VALKEY_URL="valkey://:$THINGS_VALKEY_PASSWORD@valkey:6379"
        export THINGS_VALKEY_URL
        tool_container create --rm -i -v "$PWD:/src:ro" -w /src \
            --mount "type=volume,src=$file_volume,dst=/work/objects,volume-subpath=objects,volume-nocopy" \
            -e THINGS_VALKEY_URL -e THINGS_FILE_ROOT=/work/objects "$image" "$@"
        ;;
    migrate)
        prepare_compiler >&2
        tool_container create --rm -i "$image" ./platform migrate "$@"
        ;;
esac
