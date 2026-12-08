ALTER TABLE fixture_catalog.entries ADD COLUMN note text;
-- Pause after DDL so the acceptance test can interrupt an in-flight script.
SELECT pg_advisory_xact_lock(13021002);
INSERT INTO fixture_catalog.entries (code, note) VALUES ('migration-0002', 'added');
