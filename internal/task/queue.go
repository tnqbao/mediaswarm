package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusFailed    = "failed"

	TypeResearch  = "research"
	TypeProduce   = "produce"
	TypePublish   = "publish"
	TypeReconcile = "reconcile"
	TypeInsights  = "insights"
)

var ErrNotOwned = errors.New("task is not owned by worker or lease expired")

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
		return Task{}, fmt.Errorf("enqueue task: %w", err)
	}

	return t, nil
}

func (q *Queue) Claim(ctx context.Context, owner string, leaseTTL time.Duration) (*Task, error) {
	return q.claimFiltered(ctx, owner, leaseTTL, "")
}

func (q *Queue) ClaimByType(ctx context.Context, owner string, leaseTTL time.Duration, taskType string) (*Task, error) {
	return q.claimFiltered(ctx, owner, leaseTTL, taskType)
}

func (q *Queue) claimFiltered(ctx context.Context, owner string, leaseTTL time.Duration, taskType string) (*Task, error) {
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	leaseUntil := now.Add(leaseTTL).Format(time.RFC3339)

	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var t Task
	if taskType != "" {
		err = tx.QueryRowContext(
			ctx,
			`SELECT id, workflow_id, agent_id, type, status, priority, attempts, run_after
			 FROM tasks
			 WHERE status = ? AND type = ? AND run_after <= ?
			 ORDER BY priority DESC, run_after ASC
			 LIMIT 1`,
			StatusQueued, taskType, nowStr,
		).Scan(&t.ID, &t.WorkflowID, &t.AgentID, &t.Type, &t.Status, &t.Priority, &t.Attempts, &t.RunAfter)
	}
	if taskType == "" {
		err = tx.QueryRowContext(
			ctx,
			`SELECT id, workflow_id, agent_id, type, status, priority, attempts, run_after
			 FROM tasks
			 WHERE status = ? AND run_after <= ?
			 ORDER BY priority DESC, run_after ASC
			 LIMIT 1`,
			StatusQueued, nowStr,
		).Scan(&t.ID, &t.WorkflowID, &t.AgentID, &t.Type, &t.Status, &t.Priority, &t.Attempts, &t.RunAfter)
	}

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("select due task: %w", err)
	}

	res, err := tx.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, attempts = attempts + 1, lease_owner = ?, lease_until = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusRunning, owner, leaseUntil, nowStr, t.ID, StatusQueued,
	)
	if err != nil {
		return nil, fmt.Errorf("claim task: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("claim rows affected: %w", err)
	}

	if affected == 0 {
		return nil, nil
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit claim: %w", err)
	}

	t.Status = StatusRunning
	t.Attempts++
	t.LeaseOwner = &owner
	t.LeaseUntil = &leaseUntil
	return &t, nil
}

func (q *Queue) Heartbeat(ctx context.Context, taskID, owner string, leaseTTL time.Duration) error {
	now := time.Now().UTC()
	res, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET lease_until = ?, updated_at = ? WHERE id = ? AND status = ? AND lease_owner = ?`,
		now.Add(leaseTTL).Format(time.RFC3339), now.Format(time.RFC3339), taskID, StatusRunning, owner,
	)
	if err != nil {
		return fmt.Errorf("heartbeat task: %w", err)
	}

	return requireOwned(res)
}

func (q *Queue) Complete(ctx context.Context, taskID, owner string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE id = ? AND status = ? AND lease_owner = ?`,
		StatusCompleted, now, taskID, StatusRunning, owner,
	)
	if err != nil {
		return fmt.Errorf("complete task: %w", err)
	}

	return requireOwned(res)
}

func (q *Queue) Fail(ctx context.Context, taskID, owner string, maxAttempts int, retryDelay time.Duration) error {
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	nextRun := now.Add(retryDelay).Format(time.RFC3339)

	var attempts int
	err := q.db.QueryRowContext(
		ctx,
		`SELECT attempts FROM tasks WHERE id = ? AND status = ? AND lease_owner = ?`,
		taskID, StatusRunning, owner,
	).Scan(&attempts)

	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotOwned
	}

	if err != nil {
		return fmt.Errorf("load task attempts: %w", err)
	}

	if attempts >= maxAttempts {
		res, err := q.db.ExecContext(
			ctx,
			`UPDATE tasks SET status = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE id = ? AND status = ? AND lease_owner = ?`,
			StatusFailed, nowStr, taskID, StatusRunning, owner,
		)
		if err != nil {
			return fmt.Errorf("mark task failed: %w", err)
		}

		return requireOwned(res)
	}

	res, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, run_after = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE id = ? AND status = ? AND lease_owner = ?`,
		StatusQueued, nextRun, nowStr, taskID, StatusRunning, owner,
	)
	if err != nil {
		return fmt.Errorf("reschedule task: %w", err)
	}

	return requireOwned(res)
}

func (q *Queue) RecoverExpiredLeases(ctx context.Context) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET status = ?, lease_owner = NULL, lease_until = NULL, updated_at = ? WHERE status = ? AND lease_until < ?`,
		StatusQueued, now, StatusRunning, now,
	)
	if err != nil {
		return 0, fmt.Errorf("recover expired leases: %w", err)
	}

	return res.RowsAffected()
}

func (q *Queue) CountByWorkflowAndType(ctx context.Context, workflowID, taskType string) (int, error) {
	var count int
	if err := q.db.QueryRowContext(
		ctx,
		`SELECT COUNT(1) FROM tasks WHERE workflow_id = ? AND type = ?`,
		workflowID, taskType,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count tasks by workflow and type: %w", err)
	}

	return count, nil
}

func (q *Queue) RescheduleQueued(ctx context.Context, workflowID, taskType string, runAfter time.Time) error {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	_, err := q.db.ExecContext(
		ctx,
		`UPDATE tasks SET run_after = ?, updated_at = ? WHERE workflow_id = ? AND type = ? AND status = ?`,
		runAfter.UTC().Format(time.RFC3339), nowStr, workflowID, taskType, StatusQueued,
	)
	if err != nil {
		return fmt.Errorf("reschedule queued %s task: %w", taskType, err)
	}

	return nil
}

func requireOwned(res sql.Result) error {
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}

	if affected == 0 {
		return ErrNotOwned
	}

	return nil
}
