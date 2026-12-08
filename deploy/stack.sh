# Host-side helpers shared by the persistent developer stack and disposable tests.
. ./deploy/middleware-images.sh
. ./deploy/offline/image.sh
umask 077
load_middleware_images

compose() {
    docker compose --env-file /dev/null -p "$project" -f deploy/compose.yml "$@"
}

random_token() {
    bytes=$(od -An -N24 -tx1 /dev/urandom) || return 1
    hex=$(printf '%s' "$bytes" | tr -d '[:space:]') || return 1
    [ "${#hex}" = 48 ] || { echo 'Incomplete random token' >&2; return 1; }
    printf '%s' "$hex"
}

write_credentials() {
    # Keep the four service credentials and the database owner's in one atomic file.
    for role in postgres owner clickhouse rabbit valkey; do
        random_token
        printf '\n'
    done > "$1"
}

load_credentials() {
    {
        IFS= read -r THINGS_POSTGRES_PASSWORD && IFS= read -r THINGS_OWNER_PASSWORD &&
        IFS= read -r THINGS_CLICKHOUSE_PASSWORD && IFS= read -r THINGS_RABBITMQ_ADMIN_PASSWORD &&
        IFS= read -r THINGS_VALKEY_PASSWORD
    } < "$1" || { echo "Incomplete stack credentials: $1" >&2; return 1; }
    export THINGS_POSTGRES_PASSWORD THINGS_OWNER_PASSWORD THINGS_CLICKHOUSE_PASSWORD
    export THINGS_RABBITMQ_ADMIN_PASSWORD THINGS_VALKEY_PASSWORD THINGS_DATABASE
}

write_rabbit_config() {
    # Each test vhost also owns distinct cluster-wide users.
    gateway_pass=$(random_token)
    core_pass=$(random_token)
    runner_pass=$(random_token)
    cat > "$1" <<EOF
{"management_url":"http://rabbit:15672","vhost":"$2","partitions":2,"retention_days":3,
 "installer":{"user":"installer","password":"$THINGS_RABBITMQ_ADMIN_PASSWORD"},
 "gateway":{"user":"$2-gateway","password":"$gateway_pass"},
 "core":{"user":"$2-core","password":"$core_pass"},
 "runners":[{"user":"$2-runner","password":"$runner_pass","kind":"$2-calc"}]}
EOF
}

service_image() {
    case "$1" in
        postgres) echo "$THINGS_POSTGRES_IMAGE" ;;
        clickhouse|replica*|keeper*) echo "$THINGS_CLICKHOUSE_IMAGE" ;;
        rabbit) echo "$THINGS_RABBITMQ_IMAGE" ;;
        valkey) echo "$THINGS_VALKEY_IMAGE" ;;
        *) echo "Unknown middleware service: $1" >&2; return 2 ;;
    esac
}

start_services() {
    for service in "$@"; do
        locked=$(service_image "$service")
        if ! docker image inspect "$locked" >/dev/null 2>&1; then docker pull "$locked"; fi
    done
    compose up -d --pull never --wait --wait-timeout 150 "$@"
    for service in "$@"; do
        locked=$(service_image "$service")
        cid=$(compose ps -q "$service")
        actual=$(docker inspect --format '{{.Config.Image}}' "$cid")
        [ "$actual" = "$locked" ] || { echo "$service expected $locked, ran $actual" >&2; return 1; }
        printf '%s image=%s runtime=%s\n' "$service" "$actual" "$(docker inspect --format '{{.Image}}' "$cid")"
    done
}

destroy_stack() {
    # A helper can exit and auto-remove itself between listing and removal.
    helpers=$(docker ps -aq --filter "label=io.things.tool-project=$project") || return 1
    if [ -n "$helpers" ]; then
        removal=$(docker rm -fv $helpers 2>&1) || {
            helpers=$(docker ps -aq --filter "label=io.things.tool-project=$project") || return 1
            [ -z "$helpers" ] || { printf '%s\n' "$removal" >&2; return 1; }
        }
    fi
    compose --profile '*' down --volumes || return 1
    # Compose can report success while an in-use network or volume remains.
    for kind in container network volume; do
        if [ "$kind" = container ]; then set -- -aq; else set -- -q; fi
        remaining=$(docker "$kind" ls "$@" --filter "label=com.docker.compose.project=$project") || return 1
        [ -z "$remaining" ] || { echo "$project still owns $kind: $remaining" >&2; return 1; }
    done
}

prepare_compiler() {
    select_inputs
    if ! docker image inspect "$local_tag" >/dev/null 2>&1; then fetch_inputs ""; fi
    verify_inputs
}

compile_tools() {
    # One offline module and compiler cache per invocation, shared by all requested suites.
    docker run --rm --pull never --network none --user "$(id -u):$(id -g)" \
        -v "$PWD:/src:ro" -v "$work:/out" -w /src -e CGO_ENABLED=0 -e GOTOOLCHAIN=local \
        -e GOTELEMETRY=off -e GOSUMDB=off -e GOVCS='*:off' -e GOPROXY=file:///inputs/go \
        -e GOCACHE=/tmp/build -e GOPATH=/tmp/go "$image" sh -eu -c '
            for suite do
                tags=${suite}_integration
                case "$suite" in
                    platform) go build -mod=readonly -buildvcs=false -trimpath -o /out/platform ./cmd/platform; continue ;;
                    postgres) pkg=./cmd/platform ;;
                    clickhouse) pkg=./internal/infra/timeseries ;;
                    rabbitmq) pkg=./internal/infra/rabbitmq ;;
                    valkey) pkg=./internal/infra/cache ;;
                    filestore) pkg=./internal/infra/filestore; tags='' ;;
                esac
                go test -mod=readonly -buildvcs=false -tags "$tags" -c -o "/out/$suite.test" "$pkg"
            done
        ' sh "$@"
}

postgres_url() { printf 'postgresql://things_owner:%s@postgres/%s?sslmode=disable' "$THINGS_OWNER_PASSWORD" "$1"; }
clickhouse_url() { printf 'clickhouse://things:%s@%s/%s' "$THINGS_CLICKHOUSE_PASSWORD" "$1" "$THINGS_DATABASE"; }

# All test tools and the developer's migration command use Compose DNS, without host ports.
tool_container() {
    tool_operation=$1
    shift
    docker "$tool_operation" --pull never --network "${project}_default" --user "$(id -u):$(id -g)" \
        --label "io.things.tool-project=$project" \
        -v "$work:/work" -w /work -e TZ=Asia/Shanghai -e THINGS_POSTGRES_DSN -e THINGS_CLICKHOUSE_DSN \
        -e THINGS_RABBITMQ_CONFIG_FILE -e THINGS_TEST_PLATFORM=/work/platform "$@"
}

run_tool() { tool_container run --rm -i "$@"; }
