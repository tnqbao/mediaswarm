ALTER TABLE agents ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN effort TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS agent_executions (
    id             TEXT PRIMARY KEY,
    task_id        TEXT,
    workflow_id    TEXT,
    agent_id       TEXT NOT NULL REFERENCES agents(id),
    role           TEXT NOT NULL,
    provider       TEXT NOT NULL,
    model          TEXT NOT NULL DEFAULT '',
    effort         TEXT NOT NULL DEFAULT '',
    prompt_version TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL,
    duration_ms    INTEGER NOT NULL DEFAULT 0,
    error_class    TEXT NOT NULL DEFAULT '',
    started_at     TEXT NOT NULL,
    completed_at   TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_agent_executions_agent ON agent_executions(agent_id, started_at);
CREATE INDEX IF NOT EXISTS idx_agent_executions_workflow ON agent_executions(workflow_id, started_at);
