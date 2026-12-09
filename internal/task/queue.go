package task

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
)

type Task struct {
	ID         string  `json:"id"`
	WorkflowID string  `json:"workflow_id"`
	AgentID    *string `json:"agent_id,omitempty"`
	Type       string  `json:"type"`
	Status     string  `json:"status"`
	Priority   int     `json:"priority"`
	Attempts   int     `json:"attempts"`
	RunAfter   string  `json:"run_after"`
	LeaseOwner *string `json:"lease_owner,omitempty"`
	LeaseUntil *string `json:"lease_until,omitempty"`
}

type Queue struct {
	db *sql.DB
}

func NewQueue(db *sql.DB) *Queue {
	return &Queue{db: db}
}

func (q *Queue) Enqueue(ctx context.Context, workflowID string, agentID *string, taskType string, priority int, runAfter time.Time) (Task, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	t := Task{
		ID:         uuid.NewString(),
		WorkflowID: workflowID,
		AgentID:    agentID,
		Type:       taskType,
		Status:     StatusQueued,
		Priority:   priority,
		RunAfter:   runAfter.UTC().Format(time.RFC3339),
	}

	_, err := q.db.ExecContext(
		ctx,
		`INSERT INTO tasks (id, workflow_id, agent_id, type, status, priority, attempts, run_after, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		t.ID, t.WorkflowID, t.AgentID, t.Type, t.Status, t.Priority, t.RunAfter, now, now,
	)
	if err != nil {
		return Task{}, err
	}

	return t, nil
}

func (q *Queue) Claim(ctx context.Context, owner string, leaseTTL time.Duration) (*Task, error) {
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	leaseUntil := now.Add(leaseTTL).Format(time.RFC3339)

	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var t Task
	err = tx.QueryRowContext(
		ctx,
		`SELECT id, workflow_id, agent_id, type, status, priority, attempts, run_after
		 FROM tasks
		 WHERE status = ? AND run_after <= ?
		 ORDER BY priority DESC, run_after ASC
		 LIMIT 1`,
		StatusQueued, nowStr,
	).Scan(&t.ID, &t.WorkflowID, &t.AgentID, &t.Type, &t.Status, &t.Priority, &t.Attempts, &t.RunAfter)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	res, err := tx.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, attempts = attempts + 1, lease_owner = ?, lease_until = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusRunning, owner, leaseUntil, nowStr, t.ID, StatusQueued,
	)
	if err != nil {
		return nil, err
	}

	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return nil, nil
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	t.Status = StatusRunning
	t.Attempts++
	t.LeaseOwner = &owner
	t.LeaseUntil = &leaseUntil
	return &t, nil
}

func (q *Queue) Complete(ctx context.Context, taskID, owner string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE id = ? AND lease_owner = ?`,
		StatusCompleted, now, taskID, owner,
	)
	return err
}

func (q *Queue) Fail(ctx context.Context, taskID, owner string, maxAttempts int, retryDelay time.Duration) error {
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	nextRun := now.Add(retryDelay).Format(time.RFC3339)

	var attempts int
	if err := q.db.QueryRowContext(ctx, `SELECT attempts FROM tasks WHERE id = ?`, taskID).Scan(&attempts); err != nil {
		return err
	}

	if attempts >= maxAttempts {
		_, err := q.db.ExecContext(
			ctx,
			`UPDATE tasks SET status = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE id = ? AND lease_owner = ?`,
			StatusFailed, nowStr, taskID, owner,
		)
		return err
	}

	_, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, run_after = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE id = ? AND lease_owner = ?`,
		StatusQueued, nextRun, nowStr, taskID, owner,
	)
	return err
}

func (q *Queue) RecoverExpiredLeases(ctx context.Context) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE status = ? AND lease_until < ?`,
		StatusQueued, now, StatusRunning, now,
	)
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}
