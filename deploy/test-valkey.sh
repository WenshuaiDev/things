#!/bin/sh
# Exercise the Go contracts against a private Valkey and an authoritative
# PostgreSQL registration fixture, then replace the cache while a reader is live.
set -eu
if [ "$#" -ne 0 ]; then echo 'usage: ./dev test-valkey' >&2; exit 2; fi
. ./deploy/offline/image.sh
select_inputs
if ! docker image inspect "$local_tag" >/dev/null 2>&1; then fetch_inputs ""; fi
verify_inputs
IFS= read -r THINGS_VALKEY_IMAGE < deploy/valkey-image
IFS= read -r THINGS_POSTGRES_IMAGE < deploy/postgres-image
export THINGS_VALKEY_IMAGE THINGS_POSTGRES_IMAGE
for dependency in "$THINGS_VALKEY_IMAGE" "$THINGS_POSTGRES_IMAGE"; do
    if ! docker image inspect "$dependency" >/dev/null 2>&1; then docker pull "$dependency"; fi
done
umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/things-valkey.XXXXXXXX")
project=$(basename "$work" | tr '[:upper:].' '[:lower:]-')
observer="$project-reader"
password() { od -An -N24 -tx1 /dev/urandom | tr -d ' \n'; }
THINGS_VALKEY_TEST_PASSWORD=$(password)
THINGS_FILE_TEST_PASSWORD=$(password)
export THINGS_VALKEY_TEST_PASSWORD THINGS_FILE_TEST_PASSWORD
compose() { docker compose -p "$project" -f deploy/valkey/compose.yml "$@"; }
cleanup() {
    status=$?
    if [ "$status" -ne 0 ]; then
        docker logs --tail 40 "$observer" 2>/dev/null || :
        compose logs --tail 20 >&2 || :
    fi
    docker rm -f "$observer" >/dev/null 2>&1 || :
    compose down --volumes >/dev/null
    rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
mkdir "$work/objects"
docker run --rm --network none --pull never --user "$(id -u):$(id -g)" \
    -v "$PWD:/src:ro" -v "$work:/out" -w /src -e CGO_ENABLED=0 -e GOTOOLCHAIN=local \
    -e GOTELEMETRY=off -e GOSUMDB=off -e GOVCS='*:off' -e GOPROXY=file:///inputs/go \
    -e GOCACHE=/tmp/build -e GOPATH=/tmp/go "$image" \
    go test -mod=readonly -buildvcs=false -tags valkey_integration -c -o /out/cache.test ./internal/infra/cache
compose up -d --pull never --wait --wait-timeout 90
compose exec -T valkey valkey-server --version
THINGS_TEST_VALKEY_URL="valkey://:$THINGS_VALKEY_TEST_PASSWORD@valkey:6379"
THINGS_POSTGRES_DSN="postgresql://things_test:$THINGS_FILE_TEST_PASSWORD@postgres/things_test?sslmode=disable"
export THINGS_TEST_VALKEY_URL THINGS_POSTGRES_DSN
set -- --user "$(id -u):$(id -g)" --network "${project}_default" --pull never \
    -e THINGS_TEST_VALKEY_URL -e THINGS_POSTGRES_DSN -v "$work:/test" -e THINGS_TEST_CHECKPOINTS=/test
docker run --rm "$@" "$image" /test/cache.test -test.v -test.timeout=2m \
    -test.run='^(TestMemoryContract|TestValkeyContract|TestFileRegistration)$'
docker run -d --name "$observer" "$@" "$image" /test/cache.test -test.v -test.timeout=3m \
    -test.run='^TestCacheLossDoesNotLoseFile$' >/dev/null
await_marker() {
    tries=0
    until [ -f "$work/$1" ]; do
        tries=$((tries + 1))
        if [ "$tries" -ge 400 ] || [ "$(docker inspect -f '{{.State.Running}}' "$observer")" != true ]; then
            echo "Cache reader missed checkpoint $1" >&2; return 1
        fi
        sleep 0.1
    done
}
await_marker prepared
compose stop valkey
touch "$work/offline"
await_marker observed
compose rm --force valkey
compose up -d --pull never --wait --wait-timeout 90 valkey
touch "$work/rebuilt"
outcome=$(docker wait "$observer")
docker logs "$observer"
test "$outcome" = 0
