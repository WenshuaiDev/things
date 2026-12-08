#!/bin/sh
# Exercise destructive lifecycle commands only in NEW checkouts. The caller's stack is never targeted.
set -eu
scratch=$(mktemp -d "${TMPDIR:-/tmp}/things-env-acceptance.XXXXXXXX")
scratch=$(cd "$scratch" && pwd -P)
revision=$(git rev-parse HEAD)
root=$PWD
one=
two=
active_project=
at() ( cd "$scratch/$1" || exit 1; shift; ./dev "$@" )
cleanup() {
    status=$?
    trap - EXIT INT TERM HUP
    if [ -n "$one" ]; then wait "$one" || status=1; fi
    if [ -n "$two" ]; then wait "$two" || status=1; fi
    if [ -n "$active_project" ]; then
        helpers=$(docker ps -aq --filter "label=io.things.tool-project=$active_project") || status=1
        if [ -n "$helpers" ]; then docker rm -fv $helpers >/dev/null || status=1; fi
    fi
    for name in a b; do
        if [ -f "$scratch/$name/.bin/dev-env/credentials" ]; then at "$name" env destroy || status=1; fi
    done
    rm -rf -- "$scratch"
    exit "$status"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

project_in() { sed -n "s/^$2 project=\([^ ]*\) .*/\1/p" "$1"; }
assert_gone() {
    [ -n "$1" ]
    for resource in container network volume; do
        if [ "$resource" = container ]; then
            found=$(docker ps -aq --filter "label=com.docker.compose.project=$1")
        else
            found=$(docker "$resource" ls -q --filter "label=com.docker.compose.project=$1")
        fi
        [ -z "$found" ] || { echo "Leaked $1 $resource: $found" >&2; return 1; }
    done
    [ -z "$(docker ps -aq --filter "label=io.things.tool-project=$1")" ]
}

sql() {
    at "$1" env exec postgres sh -ec \
        'PGPASSWORD="$THINGS_OWNER_PASSWORD" exec psql -XAtq -v ON_ERROR_STOP=1 -h 127.0.0.1 -U things_owner -d "$POSTGRES_DB" -c "$1"' sh "$2"
}

assert_version() {
    actual=$(at "$1" env run /work/platform version)
    expected=$(printf 'platform %s\ncommit %s' "$2" "$3")
    printf '%s\n' "$actual"
    [ "$actual" = "$expected" ] || { printf 'Expected:\n%s\n' "$expected" >&2; return 1; }
}

with_running_tool() {
    active_project=$3
    marker="$scratch/$1.tool"
    at "$1" env run sh -ec 'touch "$THINGS_FILE_ROOT/running-tool"; echo ready; exec sleep 300' > "$marker" 2>&1 &
    tool_pid=$!
    for attempt in $(seq 1 120); do
        if grep -Fxq ready "$marker"; then break; fi
        kill -0 "$tool_pid" 2>/dev/null || { cat "$scratch/$1.tool" >&2; return 1; }
        sleep 0.25
    done
    grep -Fxq ready "$marker" || { echo "Developer tool did not start in $1" >&2; return 1; }
    at "$1" env "$2"
    helpers=$(docker ps -aq --filter "label=io.things.tool-project=$active_project")
    [ -z "$helpers" ] || { echo "$2 left active developer tools: $helpers" >&2; return 1; }
    if wait "$tool_pid"; then echo "$2 did not interrupt the developer tool" >&2; return 1; fi
    active_project=
}

for name in a b; do
    git clone --quiet --no-local --no-checkout "$root" "$scratch/$name"
    git -C "$scratch/$name" checkout --quiet --detach "$revision"
    if [ "$name" = a ]; then
        # A sealed payload from the old host-backed development directory.
        legacy="$scratch/a/.bin/dev-env/objects/import-check"
        mkdir -p "$legacy"
        printf legacy > "$legacy/.sealed"
    fi
    at "$name" env up > "$scratch/$name.up"
    cat "$scratch/$name.up"
    assert_version "$name" "$(cat "$scratch/$name/VERSION")" "$revision"
    sql "$name" "CREATE TABLE marker(id text); INSERT INTO marker VALUES ('$name')"
done
first=$(project_in "$scratch/a.up" 'Ready:')
second=$(project_in "$scratch/b.up" 'Ready:')
[ -n "$first" ]
[ -n "$second" ]
[ "$first" != "$second" ]
at a env run sh -ec 'test "$(cat "$THINGS_FILE_ROOT/import-check/.sealed")" = legacy; rm "$THINGS_FILE_ROOT/import-check/.sealed"'
at a env run sh -ec '
    export TMPDIR="$THINGS_FILE_ROOT" GOCACHE=/tmp/build GOPATH=/tmp/go
    export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=file:///inputs/go GOSUMDB=off GOTELEMETRY=off
    go test -mod=readonly -buildvcs=false -count=1 -v -run "^TestObjects$/^directory$" ./internal/infra/filestore
'
at a env exec clickhouse sh -ec 'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --database "$CLICKHOUSE_DB" --multiquery --query "CREATE TABLE marker(id UInt8) ENGINE=MergeTree ORDER BY id; INSERT INTO marker VALUES (7)"'
at a env exec rabbit rabbitmqctl -q add_vhost acceptance-marker
[ "$(at a env exec valkey valkey-cli SET acceptance-marker retained)" = OK ]
at a env run sh -ec 'printf retained > "$THINGS_FILE_ROOT/marker"'
mv "$scratch/a/.bin/dev-env/rabbit.json" "$scratch/saved-rabbit.json"
if at a env up > "$scratch/missing.log" 2>&1; then
    echo 'Up accepted missing runtime credentials for an existing node' >&2
    exit 1
fi
grep -F 'Credentials missing for existing' "$scratch/missing.log"
mv "$scratch/saved-rabbit.json" "$scratch/a/.bin/dev-env/rabbit.json"
at a env up
at a env run sh -ec 'test ! -e "$THINGS_FILE_ROOT/import-check/.sealed"'

printf '0.0.0-acceptance\n' > "$scratch/b/VERSION"
with_running_tool b reset "$second"
assert_version b 0.0.0-acceptance "$revision-dirty"
at b env run sh -ec 'test ! -e "$THINGS_FILE_ROOT/running-tool"; test ! -e "$THINGS_FILE_ROOT/marker"'
[ "$(sql b "SELECT to_regclass('public.marker') IS NULL")" = t ]
at b env destroy
assert_gone "$second"

# Follow the README with the developer's data and all four services still present.
for store in postgres clickhouse rabbitmq; do at a env migrate --store "$store" --check; done
[ "$(at a env exec valkey valkey-cli ping)" = PONG ]
if ! at a test-integration > "$scratch/readme.log" 2>&1; then
    cat "$scratch/readme.log" >&2
    exit 1
fi
readme_project=$(project_in "$scratch/readme.log" Integration)
assert_gone "$readme_project"
printf 'README integration passed and cleaned up %s.\n' "$readme_project"

# Identical fixture names, real node replacement and cleanup on the same Docker daemon.
at a test-valkey > "$scratch/one.log" 2>&1 & one=$!
at a test-valkey > "$scratch/two.log" 2>&1 & two=$!
result=0
wait "$one" || result=1
one=
wait "$two" || result=1
two=
if [ "$result" != 0 ]; then cat "$scratch/one.log" "$scratch/two.log" >&2; exit 1; fi
one_project=$(project_in "$scratch/one.log" Integration)
two_project=$(project_in "$scratch/two.log" Integration)
[ -n "$one_project" ]
[ -n "$two_project" ]
[ "$one_project" != "$two_project" ]
assert_gone "$one_project"
assert_gone "$two_project"
[ "$(sql a 'SELECT id FROM marker')" = a ]
[ "$(at a env exec clickhouse sh -ec 'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --database "$CLICKHOUSE_DB" --query "SELECT id FROM marker"')" = 7 ]
at a env exec rabbit rabbitmqctl -q list_vhosts name | grep -Fx acceptance-marker
[ "$(at a env exec valkey valkey-cli GET acceptance-marker)" = retained ]
[ "$(at a env run sh -ec 'cat "$THINGS_FILE_ROOT/marker"')" = retained ]
with_running_tool a destroy "$first"
assert_gone "$first"
printf 'PASS %s: repeated up, reset and destroy with live tools, retained markers in five stores, two concurrent cache-loss suites (%s, %s), zero remaining owned resources.\n' "$revision" "$one_project" "$two_project"
