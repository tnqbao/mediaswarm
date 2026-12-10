CREATE TABLE IF NOT EXISTS growth_recommendations (
    id                      TEXT PRIMARY KEY,
    channel_id              TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    window_days             INTEGER NOT NULL,
    sample_size             INTEGER NOT NULL,
    status                  TEXT NOT NULL,
    evidence_ids_json       TEXT NOT NULL DEFAULT '[]',
    finding                 TEXT NOT NULL DEFAULT '',
    recommended_change_json TEXT NOT NULL DEFAULT '{}',
    rationale               TEXT NOT NULL DEFAULT '',
    uncertainty             TEXT NOT NULL DEFAULT '',
    digest                  TEXT NOT NULL,
    created_at              TEXT NOT NULL,
    reviewed_at             TEXT,
    reviewer_id             TEXT
);

CREATE INDEX IF NOT EXISTS idx_growth_recs_channel ON growth_recommendations(channel_id, created_at);

CREATE TABLE IF NOT EXISTS coo_plans (
    id                      TEXT PRIMARY KEY,
    company_id              TEXT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    local_date              TEXT NOT NULL,
    timezone                TEXT NOT NULL,
    status                  TEXT NOT NULL,
    recommendation_ids_json TEXT NOT NULL DEFAULT '[]',
    summary                 TEXT NOT NULL DEFAULT '',
    work_orders_json        TEXT NOT NULL DEFAULT '[]',
    config_patch_json       TEXT NOT NULL DEFAULT '{}',
    digest                  TEXT NOT NULL,
    created_at              TEXT NOT NULL,
    reviewed_at             TEXT,
    applied_at              TEXT,
    reviewer_id             TEXT
);

CREATE INDEX IF NOT EXISTS idx_coo_plans_date ON coo_plans(company_id, local_date, status);
