CREATE TABLE IF NOT EXISTS prompt_versions (
    id             TEXT PRIMARY KEY,
    key            TEXT NOT NULL,
    version        INTEGER NOT NULL,
    template       TEXT NOT NULL,
    schema_version TEXT NOT NULL DEFAULT 'v1',
    checksum       TEXT NOT NULL,
    created_at     TEXT NOT NULL,
    created_by     TEXT NOT NULL DEFAULT 'system',
    UNIQUE (key, version)
);

CREATE TABLE IF NOT EXISTS prompt_pointers (
    key            TEXT PRIMARY KEY,
    active_version INTEGER NOT NULL,
    updated_at     TEXT NOT NULL
);

ALTER TABLE agent_executions ADD COLUMN input_hash TEXT NOT NULL DEFAULT '';
