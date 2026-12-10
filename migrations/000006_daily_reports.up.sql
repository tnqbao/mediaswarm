CREATE TABLE IF NOT EXISTS daily_reports (
    id              TEXT PRIMARY KEY,
    company_id      TEXT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    report_type     TEXT NOT NULL,
    local_date      TEXT NOT NULL,
    timezone        TEXT NOT NULL,
    payload_json    TEXT NOT NULL,
    delivery_status TEXT NOT NULL DEFAULT 'pending',
    delivery_error  TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    UNIQUE (company_id, report_type, local_date)
);
