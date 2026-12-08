CREATE EXTENSION IF NOT EXISTS btree_gist;
CREATE SCHEMA fixture_periods;
CREATE TABLE fixture_periods.assignments (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    object_id uuid NOT NULL,
    attrs jsonb NOT NULL,
    observed_at timestamptz NOT NULL,
    valid_during tstzrange NOT NULL,
    CHECK (NOT isempty(valid_during) AND lower_inc(valid_during) AND NOT upper_inc(valid_during)),
    EXCLUDE USING gist (object_id WITH =, valid_during WITH &&)
);
