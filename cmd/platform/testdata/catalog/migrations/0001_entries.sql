-- The acceptance process can hold this barrier to observe two real CLI sessions.
SELECT pg_advisory_xact_lock(13021001);
CREATE SCHEMA fixture_catalog;
CREATE TABLE fixture_catalog.entries (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    code text UNIQUE NOT NULL
);
