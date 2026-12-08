# The development stack, real suites and release input list read these same locks.
load_middleware_images() {
    IFS= read -r THINGS_POSTGRES_IMAGE < deploy/postgres-image
    IFS= read -r THINGS_CLICKHOUSE_IMAGE < deploy/clickhouse-image
    IFS= read -r THINGS_RABBITMQ_IMAGE < deploy/rabbitmq-image
    IFS= read -r THINGS_VALKEY_IMAGE < deploy/valkey-image
    for ref in "$THINGS_POSTGRES_IMAGE" "$THINGS_CLICKHOUSE_IMAGE" "$THINGS_RABBITMQ_IMAGE" "$THINGS_VALKEY_IMAGE"; do
        if ! printf '%s\n' "$ref" | grep -Eq '^[^ @]+@sha256:[0-9a-f]{64}$'; then
            echo "Expected a digest-pinned middleware image: $ref" >&2
            return 1
        fi
    done
    export THINGS_POSTGRES_IMAGE THINGS_CLICKHOUSE_IMAGE THINGS_RABBITMQ_IMAGE THINGS_VALKEY_IMAGE
}

middleware_manifest() {
    printf '%s %s\n' postgres "$THINGS_POSTGRES_IMAGE" clickhouse "$THINGS_CLICKHOUSE_IMAGE" \
        rabbitmq "$THINGS_RABBITMQ_IMAGE" valkey "$THINGS_VALKEY_IMAGE"
}
