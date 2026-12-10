CREATE TABLE IF NOT EXISTS budget_limits (
    id          TEXT PRIMARY KEY,
    scope_type  TEXT NOT NULL,
    scope_id    TEXT NOT NULL,
    provider    TEXT NOT NULL,
    operation   TEXT NOT NULL,
    daily_limit INTEGER NOT NULL,
    updated_at  TEXT NOT NULL,
    UNIQUE (scope_type, scope_id, provider, operation)
);

CREATE TABLE IF NOT EXISTS budget_reservations (
    id            TEXT PRIMARY KEY,
    operation_key TEXT NOT NULL UNIQUE,
    scope_date    TEXT NOT NULL,
    channel_id    TEXT NOT NULL DEFAULT '',
    provider      TEXT NOT NULL,
    operation     TEXT NOT NULL,
    status        TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_budget_res_date_prov ON budget_reservations(scope_date, provider, operation, status);

ALTER TABLE usage_records ADD COLUMN operation_key TEXT NOT NULL DEFAULT '';
ALTER TABLE usage_records ADD COLUMN channel_id TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_records_dedup
    ON usage_records(operation_key, usage_type, unit)
    WHERE operation_key != '';
