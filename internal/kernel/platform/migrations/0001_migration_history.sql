CREATE SCHEMA platform;

CREATE TABLE platform.migration_history (
    module_id text NOT NULL,
    schema_name text NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    script_name text NOT NULL,
    sha256 text NOT NULL CHECK (length(sha256) = 64),
    applied_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (module_id, version)
);
