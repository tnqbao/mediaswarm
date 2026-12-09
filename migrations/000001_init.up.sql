CREATE TABLE IF NOT EXISTS companies (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    timezone   TEXT NOT NULL DEFAULT 'UTC',
    settings   TEXT NOT NULL DEFAULT '{}',
    status     TEXT NOT NULL DEFAULT 'paused',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS departments (
    id               TEXT PRIMARY KEY,
    company_id       TEXT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    key              TEXT NOT NULL,
    name             TEXT NOT NULL,
    manager_agent_id TEXT,
    UNIQUE (company_id, key)
);

CREATE TABLE IF NOT EXISTS agents (
    id                   TEXT PRIMARY KEY,
    department_id        TEXT NOT NULL REFERENCES departments(id) ON DELETE CASCADE,
    name                 TEXT NOT NULL,
    role                 TEXT NOT NULL,
    instructions_version TEXT NOT NULL DEFAULT 'v1',
    provider             TEXT NOT NULL,
    capabilities         TEXT NOT NULL DEFAULT '[]',
    enabled              INTEGER NOT NULL DEFAULT 1,
    concurrency_limit    INTEGER NOT NULL DEFAULT 1,
    status               TEXT NOT NULL DEFAULT 'idle'
);

CREATE TABLE IF NOT EXISTS channels (
    id              TEXT PRIMARY KEY,
    company_id      TEXT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    key             TEXT NOT NULL UNIQUE,
    topic           TEXT NOT NULL,
    locale_config   TEXT NOT NULL DEFAULT '{}',
    schedule_config TEXT NOT NULL DEFAULT '{}',
    daily_target    INTEGER NOT NULL DEFAULT 1,
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS provider_connections (
    id           TEXT PRIMARY KEY,
    provider     TEXT NOT NULL UNIQUE,
    secret_ref   TEXT,
    health       TEXT NOT NULL DEFAULT 'not_configured',
    capabilities TEXT NOT NULL DEFAULT '{}',
    checked_at   TEXT
);

CREATE TABLE IF NOT EXISTS channel_connections (
    id                  TEXT PRIMARY KEY,
    channel_id          TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    platform            TEXT NOT NULL,
    external_page_id    TEXT NOT NULL,
    credential_ref      TEXT,
    capability_snapshot TEXT NOT NULL DEFAULT '{}',
    UNIQUE (platform, external_page_id)
);

CREATE TABLE IF NOT EXISTS daily_runs (
    id         TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    local_date TEXT NOT NULL,
    target     INTEGER NOT NULL,
    state      TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (channel_id, local_date)
);

CREATE TABLE IF NOT EXISTS workflows (
    id             TEXT PRIMARY KEY,
    daily_run_id   TEXT REFERENCES daily_runs(id) ON DELETE SET NULL,
    channel_id     TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    state          TEXT NOT NULL,
    version        INTEGER NOT NULL DEFAULT 1,
    next_action_at TEXT,
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_workflows_channel_state ON workflows (channel_id, state);

CREATE TABLE IF NOT EXISTS tasks (
    id          TEXT PRIMARY KEY,
    workflow_id TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    agent_id    TEXT REFERENCES agents(id) ON DELETE SET NULL,
    type        TEXT NOT NULL,
    status      TEXT NOT NULL,
    priority    INTEGER NOT NULL DEFAULT 0,
    attempts    INTEGER NOT NULL DEFAULT 0,
    run_after   TEXT NOT NULL,
    lease_owner TEXT,
    lease_until TEXT,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tasks_due ON tasks (status, run_after);

CREATE TABLE IF NOT EXISTS task_attempts (
    id              TEXT PRIMARY KEY,
    task_id         TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    attempt_no      INTEGER NOT NULL,
    provider_job_id TEXT,
    result_json     TEXT,
    error_text      TEXT,
    started_at      TEXT NOT NULL,
    finished_at     TEXT
);

CREATE TABLE IF NOT EXISTS sources (
    id            TEXT PRIMARY KEY,
    canonical_url TEXT NOT NULL UNIQUE,
    publisher     TEXT,
    observed_at   TEXT NOT NULL,
    published_at  TEXT,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    rights_notes  TEXT
);

CREATE TABLE IF NOT EXISTS workflow_sources (
    workflow_id   TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    source_id     TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    purpose       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (workflow_id, source_id)
);

CREATE TABLE IF NOT EXISTS content_revisions (
    id           TEXT PRIMARY KEY,
    workflow_id  TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    parent_id    TEXT,
    revision_no  INTEGER NOT NULL,
    payload_json TEXT NOT NULL,
    digest       TEXT NOT NULL,
    created_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS artifacts (
    id            TEXT PRIMARY KEY,
    revision_id   TEXT NOT NULL REFERENCES content_revisions(id) ON DELETE CASCADE,
    storage_key   TEXT NOT NULL UNIQUE,
    sha256        TEXT NOT NULL,
    mime          TEXT NOT NULL,
    size          INTEGER NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    provenance    TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS approvals (
    id          TEXT PRIMARY KEY,
    workflow_id TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    gate        TEXT NOT NULL,
    revision_id TEXT NOT NULL REFERENCES content_revisions(id) ON DELETE CASCADE,
    digest      TEXT NOT NULL,
    decision    TEXT NOT NULL,
    operator_id TEXT NOT NULL,
    decided_at  TEXT NOT NULL,
    reason      TEXT
);

CREATE TABLE IF NOT EXISTS publications (
    id                TEXT PRIMARY KEY,
    workflow_id       TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    final_revision_id TEXT NOT NULL REFERENCES content_revisions(id) ON DELETE CASCADE,
    channel_id        TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    schedule_at       TEXT,
    state             TEXT NOT NULL,
    remote_ids_json   TEXT NOT NULL DEFAULT '{}',
    UNIQUE (workflow_id, final_revision_id)
);

CREATE TABLE IF NOT EXISTS publication_attempts (
    id             TEXT PRIMARY KEY,
    publication_id TEXT NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    attempt_no     INTEGER NOT NULL,
    request_id     TEXT NOT NULL UNIQUE,
    phase          TEXT NOT NULL,
    remote_id      TEXT,
    outcome        TEXT NOT NULL,
    created_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS insights (
    id             TEXT PRIMARY KEY,
    publication_id TEXT REFERENCES publications(id) ON DELETE CASCADE,
    channel_id     TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    metric         TEXT NOT NULL,
    value          REAL,
    period         TEXT NOT NULL,
    collected_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS usage_records (
    id              TEXT PRIMARY KEY,
    provider        TEXT NOT NULL,
    task_id         TEXT REFERENCES tasks(id) ON DELETE SET NULL,
    usage_type      TEXT NOT NULL,
    observed_amount REAL,
    unit            TEXT NOT NULL,
    recorded_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS events (
    sequence       INTEGER PRIMARY KEY AUTOINCREMENT,
    aggregate_type TEXT NOT NULL,
    aggregate_id   TEXT NOT NULL,
    event_type     TEXT NOT NULL,
    payload_json   TEXT NOT NULL,
    created_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS notification_outbox (
    id             TEXT PRIMARY KEY,
    destination    TEXT NOT NULL,
    dedupe_key     TEXT NOT NULL UNIQUE,
    payload_ref    TEXT NOT NULL,
    delivery_state TEXT NOT NULL,
    next_attempt   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS telegram_updates (
    update_id        INTEGER PRIMARY KEY,
    received_at      TEXT NOT NULL,
    processing_state TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS callback_actions (
    opaque_id       TEXT PRIMARY KEY,
    approval_target TEXT NOT NULL,
    allowed_actor   TEXT NOT NULL,
    expires_at      TEXT NOT NULL,
    consumed_at     TEXT
);

CREATE TABLE IF NOT EXISTS audit_log (
    id          TEXT PRIMARY KEY,
    actor_type  TEXT NOT NULL,
    actor_id    TEXT NOT NULL,
    action      TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    result      TEXT NOT NULL,
    timestamp   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL
);
