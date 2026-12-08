#!/bin/sh
# Host entry point. Compile against the staged offline dependencies, then run on an internal network.
set -eu
root=$PWD
if [ "$#" -gt 1 ]; then echo 'usage: ./dev test-postgres [platform-package.tar.gz]' >&2; exit 2; fi
. ./deploy/offline/image.sh
select_inputs
if ! docker image inspect "$local_tag" >/dev/null 2>&1; then fetch_inputs ""; fi
verify_inputs
IFS= read -r pg_image < deploy/postgres-image
if ! docker image inspect "$pg_image" >/dev/null 2>&1; then docker pull "$pg_image"; fi

work=$(mktemp -d "${TMPDIR:-/tmp}/things-postgres.XXXXXXXX")
network=
db=
cleanup() {
    if [ -n "$db" ]; then docker rm -fv "$db" >/dev/null; fi
    if [ -n "$network" ]; then docker network rm "$network" >/dev/null; fi
    rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

# In CI exercise the executable from the actual release archive. Local runs build it from source.
if [ "$#" = 1 ]; then
    tar -xzOf "$1" platform > "$work/platform"
    chmod 755 "$work/platform"
fi
docker run --rm --network none --pull never --user "$(id -u):$(id -g)" \
    -v "$root:/src:ro" -v "$work:/out" -w /src \
    -e CGO_ENABLED=0 -e GOTOOLCHAIN=local -e GOTELEMETRY=off -e GOSUMDB=off \
    -e GOVCS='*:off' -e GOPROXY=file:///inputs/go -e GOCACHE=/tmp/build -e GOPATH=/tmp/go \
    "$image" sh -ec '
        if [ ! -f /out/platform ]; then
            go build -mod=readonly -buildvcs=false -trimpath -o /out/platform ./cmd/platform
        fi
        go test -mod=readonly -buildvcs=false -tags postgres_integration -c -o /out/postgres.test ./cmd/platform
    '

network=$(docker network create --internal "$(basename "$work")")
random_password() { od -An -N24 -tx1 /dev/urandom | tr -d ' \n'; }
password=$(random_password)
reader_password=$(random_password)
db=$(POSTGRES_PASSWORD="$(random_password)" docker run -d --pull never --network "$network" --network-alias database \
    --tmpfs /var/lib/postgresql -e POSTGRES_PASSWORD "$pg_image")
attempt=0
until docker exec "$db" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; do
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 60 ]; then docker logs "$db" >&2; exit 1; fi
    sleep 1
done
docker exec -i "$db" psql -X -v ON_ERROR_STOP=1 -U postgres -v pass="$password" -v reader_pass="$reader_password" <<'SQL'
CREATE ROLE things_test LOGIN PASSWORD :'pass';
CREATE ROLE things_check LOGIN PASSWORD :'reader_pass';
ALTER ROLE things_check SET default_transaction_read_only = on;
CREATE DATABASE things_test OWNER things_test;
CREATE DATABASE things_release OWNER things_test;
SHOW server_version;
SQL
printf 'PostgreSQL image: %s\n' "$pg_image"
THINGS_POSTGRES_DSN="postgresql://things_test:$password@database/things_test?sslmode=disable" \
THINGS_TEST_RELEASE_DSN="postgresql://things_test:$password@database/things_release?sslmode=disable" \
THINGS_TEST_CHECK_DSN="postgresql://things_check:$reader_password@database/things_release?sslmode=disable" \
docker run --rm --pull never --network "$network" -v "$work:/test:ro" -w /test \
    -e THINGS_POSTGRES_DSN -e THINGS_TEST_RELEASE_DSN -e THINGS_TEST_CHECK_DSN -e THINGS_TEST_PLATFORM=/test/platform \
    -e TZ=Asia/Shanghai "$image" /test/postgres.test -test.v -test.timeout=2m
