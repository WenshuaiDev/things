CREATE TABLE platform.registry_entries (
    kind text NOT NULL,
    id text NOT NULL,
    owner_module text NOT NULL,
    PRIMARY KEY (kind, id)
);

CREATE TABLE platform.registry_versions (
    kind text NOT NULL,
    id text NOT NULL,
    version text NOT NULL,
    definition jsonb NOT NULL,
    PRIMARY KEY (kind, id, version),
    FOREIGN KEY (kind, id) REFERENCES platform.registry_entries (kind, id)
);
