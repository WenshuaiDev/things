#!/bin/sh
set -eu
. ./deploy/stack.sh
. ./deploy/test-postgres.sh
. ./deploy/test-clickhouse.sh
. ./deploy/test-rabbitmq.sh
. ./deploy/test-valkey.sh
. ./deploy/test-roles.sh

suite=$1
shift
case "$suite" in
    integration) suites='postgres rabbitmq valkey filestore clickhouse'; services='postgres clickhouse rabbit valkey' ;;
    roles) suites=postgres; services='' ;;
    postgres) suites=postgres; services=postgres ;;
    clickhouse) suites=clickhouse; services=clickhouse ;;
    rabbitmq) suites=rabbitmq; services=rabbit ;;
    valkey) suites=valkey; services='postgres valkey'; [ "$#" = 0 ] || { echo 'usage: ./dev test-valkey' >&2; exit 2; } ;;
    *) exit 2 ;;
esac
[ "$#" -le 1 ] || { echo "usage: ./dev test-$suite [platform-package.tar.gz]" >&2; exit 2; }

work=$(mktemp -d "${TMPDIR:-/tmp}/things-it.XXXXXXXX")
work=$(cd "$work" && pwd -P)
token=$(random_token)
project=$(printf 'things-it-%.20s' "$token")
THINGS_DATABASE=$(printf 'it_%.20s' "$token")
observer=
started=false
cleanup() {
    status=$?
    trap - EXIT HUP INT TERM
    if [ "$started" = true ]; then
        if [ "$status" != 0 ]; then
            if [ -n "$observer" ]; then docker logs --tail 45 "$observer" >&2 || :; fi
            compose --profile '*' logs --tail 25 >&2 || :
        fi
        destroy_stack || status=1
    fi
    rm -rf -- "$work"
    exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

await_marker() {
    tries=0
    until [ -f "$work/$1" ]; do
        tries=$((tries + 1))
        if [ "$tries" -ge 400 ] || [ "$(docker inspect -f '{{.State.Running}}' "$observer")" != true ]; then
            echo "$observer missed checkpoint $1" >&2
            return 1
        fi
        sleep 0.1
    done
}

finish_observer() {
    outcome=$(docker wait "$observer")
    docker logs "$observer"
    [ "$outcome" = 0 ] || return 1
    docker rm -v "$observer" >/dev/null
    observer=
}

write_credentials "$work/credentials"
load_credentials "$work/credentials"
prepare_compiler
printf 'Integration project=%s database=%s suite=%s\n' "$project" "$THINGS_DATABASE" "$suite"
if [ "$#" = 1 ]; then
    tar -tzf "$1" > "$work/entries"
    if grep -Fxq middleware-images.lock "$work/entries"; then
        tar -xzOf "$1" middleware-images.lock > "$work/package-images"
        middleware_manifest > "$work/expected-images"
        diff -u "$work/expected-images" "$work/package-images"
    elif [ "$suite" = integration ] || [ "$suite" = roles ]; then
        echo 'Missing middleware-images.lock in platform package' >&2
        exit 1
    fi
    tar -xzOf "$1" platform > "$work/platform"
    chmod 755 "$work/platform"
elif [ "$suite" != valkey ]; then
    suites="platform $suites"
fi
compile_tools $suites
started=true
if [ "$suite" = roles ] || [ "$suite" = integration ]; then
    test_roles
    if [ "$suite" = roles ]; then exit 0; fi
    # Existing contracts must still see their own empty databases and topology.
    destroy_stack
fi
start_services $services
for component in $suites; do
    case "$component" in
        postgres) test_postgres ;;
        clickhouse) test_clickhouse ;;
        rabbitmq) test_rabbitmq ;;
        valkey) test_valkey ;;
        filestore) run_tool "$image" ./filestore.test -test.v -test.timeout=2m ;;
    esac
done
