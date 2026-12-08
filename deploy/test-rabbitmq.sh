#!/bin/sh
# Exercise the release binary and the messaging contracts on a private persistent node.
set -eu
if [ "$#" -gt 1 ]; then echo 'usage: ./dev test-rabbitmq [platform-package.tar.gz]' >&2; exit 2; fi
root=$PWD
. ./deploy/offline/image.sh
select_inputs
if ! docker image inspect "$local_tag" >/dev/null 2>&1; then fetch_inputs ""; fi
verify_inputs
IFS= read -r THINGS_RABBITMQ_IMAGE < deploy/rabbitmq-image
export THINGS_RABBITMQ_IMAGE
if ! docker image inspect "$THINGS_RABBITMQ_IMAGE" >/dev/null 2>&1; then docker pull "$THINGS_RABBITMQ_IMAGE"; fi
umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/things-rabbitmq.XXXXXXXX")
project=$(basename "$work" | tr '[:upper:].' '[:lower:]-')
recover="$project-recovery"
password() { od -An -N24 -tx1 /dev/urandom | tr -d ' \n'; }
THINGS_RABBITMQ_ADMIN_PASSWORD=$(password)
export THINGS_RABBITMQ_ADMIN_PASSWORD
compose() { docker compose -p "$project" -f deploy/rabbitmq/compose.yml "$@"; }
cleanup() {
    status=$?
    if [ "$status" -ne 0 ]; then
        docker logs --tail 50 "$recover" 2>/dev/null || :
        compose logs --tail 30 >&2 || :
    fi
    docker rm -f "$recover" >/dev/null 2>&1 || :
    compose down --volumes >/dev/null
    rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
cat > "$work/runtime.json" <<EOF
{"management_url":"http://rabbit:15672","vhost":"things","partitions":2,"retention_days":3,
 "installer":{"user":"installer","password":"$THINGS_RABBITMQ_ADMIN_PASSWORD"},
 "gateway":{"user":"things-gateway","password":"$(password)"},
 "core":{"user":"things-core","password":"$(password)"},
 "runners":[{"user":"things-runner","password":"$(password)","kind":"calc"}]}
EOF
if [ "$#" = 1 ]; then
    tar -xzOf "$1" platform > "$work/platform"
    chmod 755 "$work/platform"
fi
docker run --rm --network none --pull never --user "$(id -u):$(id -g)" \
    -v "$root:/src:ro" -v "$work:/out" -w /src -e CGO_ENABLED=0 -e GOTOOLCHAIN=local \
    -e GOTELEMETRY=off -e GOSUMDB=off -e GOVCS='*:off' -e GOPROXY=file:///inputs/go \
    -e GOCACHE=/tmp/build -e GOPATH=/tmp/go "$image" sh -ec '
        if [ ! -f /out/platform ]; then go build -mod=readonly -buildvcs=false -trimpath -o /out/platform ./cmd/platform; fi
        go test -mod=readonly -buildvcs=false -tags rabbitmq_integration -c -o /out/rabbit.test ./internal/infra/rabbitmq
    '

printf 'RabbitMQ image %s\n' "$THINGS_RABBITMQ_IMAGE"
compose up -d --pull never --wait --wait-timeout 120
set -- --network "${project}_default" --pull never --user "$(id -u):$(id -g)" -w /test \
    -e THINGS_RABBITMQ_CONFIG_FILE=/test/runtime.json -e THINGS_TEST_PLATFORM=/test/platform
docker run --rm "$@" -v "$work:/test:ro" "$image" /test/rabbit.test -test.v -test.timeout=2m \
    -test.run='^(TestMemoryContract|TestRabbit(Topology|Contract|Permissions|LostConfirmation|ProcessTakeover))$'
docker run -d --name "$recover" "$@" -v "$work:/test" -e THINGS_RECOVERY_DIR=/test \
    "$image" /test/rabbit.test -test.v -test.timeout=3m -test.run='^TestRabbitNodeRecovery$' >/dev/null
count=0
until [ -f "$work/interrupt-ready" ]; do
    count=$((count + 1))
    if [ "$count" -gt 300 ] || [ "$(docker inspect -f '{{.State.Running}}' "$recover")" != true ]; then
        echo 'Recovery test stopped before the interruption point' >&2
        exit 1
    fi
    sleep 0.1
done
compose kill -s SIGKILL rabbit
compose up -d --pull never --wait --wait-timeout 85
touch "$work/resumed"
outcome=$(docker wait "$recover")
docker logs "$recover"
test "$outcome" = 0
