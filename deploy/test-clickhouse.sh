#!/bin/sh
if [ "${0##*/}" = "test-clickhouse.sh" ]; then exec ./dev test-clickhouse "$@"; fi

test_clickhouse() {
    for topology in single replicated; do
        case "$topology" in
            single) hosts=clickhouse:9000 ;;
            replicated)
                compose stop clickhouse
                start_services keeper1 keeper2 keeper3 replica1 replica2
                hosts=replica1:9000,replica2:9000
                ;;
        esac
        THINGS_CLICKHOUSE_DSN=$(clickhouse_url "$hosts")
        export THINGS_CLICKHOUSE_DSN
        printf 'Testing ClickHouse %s\n' "$topology"
        run_tool "$image" ./clickhouse.test -test.v -test.timeout=4m
    done
}
