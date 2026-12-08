#!/bin/sh
if [ "${0##*/}" = "test-valkey.sh" ]; then exec ./dev test-valkey "$@"; fi

test_valkey() {
    compose exec -T valkey valkey-server --version
    compose exec -T postgres psql -X -v ON_ERROR_STOP=1 -U postgres -d "$THINGS_DATABASE" <<'SQL'
CREATE SCHEMA registration AUTHORIZATION things_owner;
CREATE SCHEMA recovery AUTHORIZATION things_owner;
SQL
    THINGS_TEST_NAMESPACE=$project
    THINGS_TEST_VALKEY_URL="valkey://:$THINGS_VALKEY_PASSWORD@valkey:6379"
    THINGS_POSTGRES_DSN="$(postgres_url "$THINGS_DATABASE")&search_path=registration"
    export THINGS_TEST_NAMESPACE THINGS_TEST_VALKEY_URL THINGS_POSTGRES_DSN
    run_tool -e THINGS_TEST_NAMESPACE -e THINGS_TEST_VALKEY_URL "$image" ./valkey.test -test.v -test.timeout=2m \
        -test.run='^(TestMemoryContract|TestValkeyContract|TestFileRegistration)$'
    mkdir "$work/objects"
    THINGS_POSTGRES_DSN="$(postgres_url "$THINGS_DATABASE")&search_path=recovery"
    observer="$project-cache-reader"
    tool_container run -d --name "$observer" -e THINGS_TEST_NAMESPACE -e THINGS_TEST_VALKEY_URL -e THINGS_TEST_CHECKPOINTS=/work \
        "$image" ./valkey.test -test.v -test.timeout=3m -test.run='^TestCacheLossDoesNotLoseFile$' >/dev/null
    await_marker prepared
    compose stop valkey
    touch "$work/offline"
    await_marker observed
    compose rm --force valkey
    start_services valkey
    touch "$work/rebuilt"
    finish_observer
}
