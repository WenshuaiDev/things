#!/bin/sh
if [ "${0##*/}" = "test-postgres.sh" ]; then exec ./dev test-postgres "$@"; fi

# The empty fixture assembly and the separately checked release database share only the server.
test_postgres() {
    release_db=${THINGS_DATABASE}_release
    reader_password=$(random_token)
    compose exec -T postgres psql -X -v ON_ERROR_STOP=1 -U postgres \
        -v db="$release_db" -v upgrade="${THINGS_DATABASE}_upgrade" -v password="$reader_password" <<'SQL'
CREATE ROLE things_check LOGIN PASSWORD :'password';
ALTER ROLE things_check SET default_transaction_read_only = on;
CREATE DATABASE :"db" OWNER things_owner;
CREATE DATABASE :"upgrade" OWNER things_owner;
SHOW server_version;
SQL
    THINGS_POSTGRES_DSN=$(postgres_url "$THINGS_DATABASE")
    THINGS_TEST_RELEASE_DSN=$(postgres_url "$release_db")
    THINGS_TEST_UPGRADE_DSN=$(postgres_url "${THINGS_DATABASE}_upgrade")
    THINGS_TEST_CHECK_DSN="postgresql://things_check:$reader_password@postgres/$release_db?sslmode=disable"
    export THINGS_POSTGRES_DSN THINGS_TEST_RELEASE_DSN THINGS_TEST_CHECK_DSN THINGS_TEST_UPGRADE_DSN
    run_tool -e THINGS_TEST_RELEASE_DSN -e THINGS_TEST_CHECK_DSN -e THINGS_TEST_UPGRADE_DSN "$image" ./postgres.test -test.v -test.timeout=2m
}
