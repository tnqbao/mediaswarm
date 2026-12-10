CREATE TABLE IF NOT EXISTS generation_jobs (
    id TEXT PRIMARY KEY,
    client_request_id TEXT NOT NULL UNIQUE,
    workflow_id TEXT NOT NULL REFERENCES workflows(id),
    proposal_revision_id TEXT NOT NULL,
    revision_attempt INTEGER NOT NULL DEFAULT 1,
    provider_job_id TEXT NOT NULL DEFAULT '',
    media_type TEXT NOT NULL,
    status TEXT NOT NULL,
    media_url TEXT NOT NULL DEFAULT '',
    artifact_path TEXT NOT NULL DEFAULT '',
    artifact_sha256 TEXT NOT NULL DEFAULT '',
    artifact_mime TEXT NOT NULL DEFAULT '',
    artifact_size INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_generation_jobs_workflow ON generation_jobs(workflow_id, created_at);
