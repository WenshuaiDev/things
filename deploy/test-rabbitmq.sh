#!/bin/sh
if [ "${0##*/}" = "test-rabbitmq.sh" ]; then exec ./dev test-rabbitmq "$@"; fi

test_rabbitmq() {
    run_tool "$image" ./rabbitmq.test -test.v -test.run='^TestMemoryContract$'
    for scenario in Topology Contract Permissions LostConfirmation ProcessTakeover NodeRecovery; do
        vhost="$project-$scenario"
        write_rabbit_config "$work/$scenario.json" "$vhost"
        THINGS_RABBITMQ_CONFIG_FILE="/work/$scenario.json"
        export THINGS_RABBITMQ_CONFIG_FILE
        if [ "$scenario" != Topology ]; then
            run_tool "$image" ./platform migrate --store rabbitmq
        fi
        if [ "$scenario" = NodeRecovery ]; then
            observer="$project-recovery"
            tool_container run -d --name "$observer" -e THINGS_RECOVERY_DIR=/work \
                "$image" ./rabbitmq.test -test.v -test.timeout=3m -test.run='^TestRabbitNodeRecovery$' >/dev/null
            await_marker interrupt-ready
            compose kill -s SIGKILL rabbit
            start_services rabbit
            touch "$work/resumed"
            finish_observer
        else
            run_tool "$image" ./rabbitmq.test -test.v -test.timeout=2m -test.run="^TestRabbit$scenario$"
        fi
    done
}
