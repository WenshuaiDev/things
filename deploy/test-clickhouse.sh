#!/bin/sh
# Compile with the locked offline inputs, then run the same consumer contract on both topologies.
set -eu
if [ "$#" -gt 1 ]; then echo 'usage: ./dev test-clickhouse [platform-package.tar.gz]' >&2; exit 2; fi
root=$PWD
. ./deploy/offline/image.sh
select_inputs
if ! docker image inspect "$local_tag" >/dev/null 2>&1; then fetch_inputs ""; fi
verify_inputs
IFS= read -r THINGS_CLICKHOUSE_IMAGE < deploy/clickhouse-image
export THINGS_CLICKHOUSE_IMAGE
if ! docker image inspect "$THINGS_CLICKHOUSE_IMAGE" >/dev/null 2>&1; then docker pull "$THINGS_CLICKHOUSE_IMAGE"; fi

umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/things-clickhouse.XXXXXXXX")
project=$(basename "$work" | tr '[:upper:].' '[:lower:]-')
THINGS_CLICKHOUSE_PASSWORD=$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')
export THINGS_CLICKHOUSE_PASSWORD
compose() { docker compose -p "$project" -f deploy/clickhouse/compose.yml "$@"; }
cleanup() {
    status=$?
    if [ "$status" -ne 0 ]; then compose --profile '*' logs --tail 35 >&2 || :; fi
    compose --profile '*' down --volumes >/dev/null
    rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

if [ "$#" = 1 ]; then
    tar -xzOf "$1" platform > "$work/platform"
    chmod 755 "$work/platform"
fi
docker run --rm --network none --pull never --user "$(id -u):$(id -g)" \
    -v "$root:/src:ro" -v "$work:/out" -w /src -e CGO_ENABLED=0 -e GOTOOLCHAIN=local \
    -e GOTELEMETRY=off -e GOSUMDB=off -e GOVCS='*:off' -e GOPROXY=file:///inputs/go \
    -e GOCACHE=/tmp/build -e GOPATH=/tmp/go "$image" sh -ec '
        if [ ! -f /out/platform ]; then go build -mod=readonly -buildvcs=false -trimpath -o /out/platform ./cmd/platform; fi
        go test -mod=readonly -buildvcs=false -tags clickhouse_integration -c -o /out/clickhouse.test ./internal/infra/timeseries
    '

printf 'ClickHouse image %s\n' "$THINGS_CLICKHOUSE_IMAGE"
for topology in single replicated; do
    case "$topology" in
        single) hosts=single:9000 ;;
        replicated) hosts=replica1:9000,replica2:9000 ;;
    esac
    compose --profile "$topology" up -d --pull never --wait --wait-timeout 150
    printf 'clickhouse://things:%s@%s/things\n' "$THINGS_CLICKHOUSE_PASSWORD" "$hosts" > "$work/dsn"
    printf 'Testing %s\n' "$topology"
    docker run --rm --network "${project}_default" --pull never --user "$(id -u):$(id -g)" \
        -v "$work:/test:ro" -w /test -e TZ=Asia/Shanghai -e THINGS_CLICKHOUSE_DSN_FILE=/test/dsn \
        -e THINGS_TEST_PLATFORM=/test/platform "$image" /test/clickhouse.test -test.v -test.timeout=4m
    compose --profile "$topology" down --volumes
done
