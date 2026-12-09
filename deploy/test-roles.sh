# The driver owns a disposable Compose project. Each role sees only its own runtime files.
test_roles() (
    set -eu
    dir="$work/role-test"
    mkdir -p "$dir/rules" "$dir/spool"
    runtime_pass=$(random_token)
    vhost="$project-roles"
    write_rabbit_config "$dir/install.json" "$vhost"
    THINGS_RABBITMQ_CONFIG_FILE=/work/role-test/install.json
    THINGS_POSTGRES_DSN=$(postgres_url "$THINGS_DATABASE")
    THINGS_CLICKHOUSE_DSN=$(clickhouse_url clickhouse:9000)
    export THINGS_RABBITMQ_CONFIG_FILE THINGS_POSTGRES_DSN THINGS_CLICKHOUSE_DSN
    printf '{"version":1,"channels":[{"id":"inlet","protocol":"tcp"}]}\n' > "$dir/rules/local.json"
    touch "$dir/spool/1.pending" "$dir/spool/2.pending" "$dir/spool/other"
    cat >"$dir/core.yaml" <<EOF
postgres_dsn: postgresql://roles_reader:$runtime_pass@postgres/$THINGS_DATABASE?sslmode=disable
clickhouse_dsn: $THINGS_CLICKHOUSE_DSN
rabbitmq_stream_url: rabbitmq-stream://$vhost-core:$core_pass@rabbit:5552/$vhost
rabbitmq_amqp_url: amqp://$vhost-core:$core_pass@rabbit:5672/$vhost
rabbitmq_partitions: 2
valkey_url: valkey://:$THINGS_VALKEY_PASSWORD@valkey:6379
http_addr: 0.0.0.0:8000
grpc_addr: 0.0.0.0:9000
internal_addr: 0.0.0.0:9100
probe_interval: 350ms
probe_timeout: 2s
shutdown_timeout: 3s
EOF
    cat >"$dir/gateway.yaml" <<EOF
rabbitmq_stream_url: rabbitmq-stream://$vhost-gateway:$gateway_pass@rabbit/$vhost
gateway_rules_file: /rules/local.json
gateway_spool_dir: /spool
internal_addr: 0.0.0.0:9100
probe_interval: 350ms
probe_timeout: 2s
EOF
    compose create --pull missing postgres clickhouse rabbit valkey >/dev/null
    helper() {
        alias_name=$1
        shift
        docker run -d --name "$project-$alias_name" --network "${project}_default" --network-alias "$alias_name" \
            --user "$(id -u):$(id -g)" --label "io.things.tool-project=$project" \
            --read-only -v "$work/platform:/app/platform:ro" "$@"
    }
    launch_core() {
        name=$1
        selection=$2
        helper "$name" -v "$dir/core.yaml:/config.yaml:ro" "$image" /app/platform server --config /config.yaml --roles "$selection" >/dev/null
    }
    launch_gateway() {
        helper "$1" -v "$dir/gateway.yaml:/config.yaml:ro" -v "$dir/rules:/rules:ro" \
            -v "$dir/spool:/spool:$2" "$image" /app/platform gateway --config /config.yaml >/dev/null
    }
    observe() { docker exec "$project-observe" python3 /checks.py "$@"; }
    stop_role() {
        docker stop -t 8 "$project-$1" >/dev/null
        [ "$(docker inspect -f '{{.State.ExitCode}}' "$project-$1")" = 0 ]
        docker logs "$project-$1" 2>&1 | docker exec -i "$project-observe" python3 /checks.py logs "$1"
    }
    sql() { compose exec -T postgres psql -XqAt -v ON_ERROR_STOP=1 -U postgres -d "$THINGS_DATABASE" "$@"; }
    helper observe -v "$PWD/deploy/role_checks.py:/checks.py:ro" "$image" sleep infinity >/dev/null
    launch_core api api
    launch_core pipeline pipeline
    launch_core worker worker
    launch_core combined api,pipeline,worker
    launch_core background pipeline,worker
    launch_gateway gateway rw
    launch_gateway readonly ro
    helper spool --user 65534:65534 --tmpfs /local:rw,uid=65534,gid=65534,mode=0700 \
        -e THINGS_GATEWAY_RULES_FILE=/local/rules.json -e THINGS_GATEWAY_SPOOL_DIR=/local/spool \
        -e THINGS_RABBITMQ_STREAM_URL=rabbitmq-stream://guest:guest@localhost:5552 "$image" sh -ec '
        mkdir -m 700 /local/spool
        touch /local/spool/one.pending
        echo "{\"version\":1,\"channels\":[{\"id\":\"inlet\",\"protocol\":\"tcp\"}]}" > /local/rules.json
        exec /app/platform gateway --internal-addr 0.0.0.0:9100' >/dev/null
    launch_core waiting worker
    printf 'Role executable SHA-256: '
    docker exec "$project-observe" sha256sum /app/platform
    observe cold
    run_tool -e THINGS_TEST_ROLE_RPC=waiting "$image" ./postgres.test -test.run '^TestRoleRPC$' -test.v
    observe local
    observe readonly
    observe spool-visible
    docker exec "$project-spool" chmod 0300 /local/spool
    observe spool-hidden
    docker exec "$project-spool" chmod 0500 /local/spool
    observe spool-unwritable
    docker exec "$project-spool" chmod 0700 /local/spool
    observe spool-visible
    stop_role spool
    observe waiting
    stop_role waiting
    stop_role readonly
    printf '{}\n' >"$dir/rules/local.json"
    observe rules
    printf '{"version":2,"channels":[{"id":"inlet","protocol":"tcp"}]}\n' >"$dir/rules/local.json"
    observe local

    start_services postgres
    sql -v pass="$runtime_pass" <<'SQL'
CREATE ROLE roles_reader LOGIN PASSWORD :'pass';
ALTER ROLE roles_reader SET default_transaction_read_only=on;
SQL
    run_tool "$image" ./platform migrate
    sql -c 'GRANT USAGE ON SCHEMA platform TO roles_reader; GRANT SELECT ON ALL TABLES IN SCHEMA platform TO roles_reader;'
    observe pg
    run_tool -e THINGS_TEST_ROLE_RPC=ready "$image" ./postgres.test -test.run '^TestRoleRPC$' -test.v
    run_tool "$image" ./platform admin registry >"$dir/admin.json"
    run_tool "$image" ./platform registry >"$dir/registry.json"
    cmp "$dir/admin.json" "$dir/registry.json"
    start_services rabbit
    run_tool "$image" ./platform migrate --store rabbitmq
    observe streams
    start_services clickhouse
    run_tool "$image" ./platform migrate --store clickhouse
    observe timeseries
    start_services valkey
    observe all

    sql -c "BEGIN; DROP SCHEMA data_link; DELETE FROM platform.migration_history WHERE module_id='data-link'; COMMIT;"
    observe old
    [ "$(sql -c 'SELECT count(*) FROM platform.migration_history')" = 5 ]
    # The registration itself is intact throughout this mismatch.
    run_tool "$image" ./platform registry >"$dir/old.json"
    cmp "$dir/registry.json" "$dir/old.json"
    run_tool "$image" ./platform migrate
    observe all
    compose stop rabbit
    observe broker-down
    start_services rabbit
    observe all
    compose stop postgres
    observe postgres-down
    start_services postgres
    observe all
    for name in api pipeline worker combined background gateway; do stop_role "$name"; done
    # This principal can inspect existing queues but initially cannot consume.
    reader="$vhost-receiver"
    reader_pass=$(random_token)
    resources='^things\.(task|sub)\..+$'
    compose exec -T rabbit rabbitmqctl add_user "$reader" "$reader_pass" >/dev/null
    compose exec -T rabbit rabbitmqctl set_permissions -p "$vhost" "$reader" "$resources" '^$' '^$' >/dev/null
    THINGS_TEST_RECEIVER_AMQP="amqp://$reader:$reader_pass@rabbit:5672/$vhost"
    export THINGS_TEST_RECEIVER_AMQP
    observer=$(tool_container run -d -e THINGS_TEST_ROLE_CONFIG=/work/role-test/core.yaml -e THINGS_TEST_RECEIVER_AMQP \
        "$image" ./postgres.test -test.run '^TestWorkerBindings$' -test.v -test.timeout=60s)
    if ! await_marker roles-read-denied; then docker logs "$observer" >&2; return 1; fi
    compose exec -T rabbit rabbitmqctl set_permissions -p "$vhost" "$reader" "$resources" '^$' '^things\.task\..+$' >/dev/null
    if ! await_marker roles-task-released; then docker logs "$observer" >&2; return 1; fi
    compose exec -T rabbit rabbitmqctl set_permissions -p "$vhost" "$reader" "$resources" '^$' '^things\.sub\..+$' >/dev/null
    if ! await_marker roles-event-released; then docker logs "$observer" >&2; return 1; fi
    compose exec -T rabbit rabbitmqctl set_permissions -p "$vhost" "$reader" "$resources" '^$' "$resources" >/dev/null
    finish_observer
)
