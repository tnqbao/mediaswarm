package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) CreateWorkflow(ctx context.Context, wf Workflow) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create workflow tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO workflows (id, daily_run_id, channel_id, state, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		wf.ID, wf.DailyRunID, wf.ChannelID, string(wf.State), wf.Version, wf.CreatedAt, wf.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert workflow: %w", err)
	}

	if err := appendEventTx(ctx, tx, "workflow", wf.ID, "workflow.created", map[string]any{"state": wf.State}, wf.CreatedAt); err != nil {
		return err
	}

	return tx.Commit()
}

func (r *Repository) GetWorkflow(ctx context.Context, id string) (Workflow, error) {
	var wf Workflow
	var state string

	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, daily_run_id, channel_id, state, version, next_action_at, created_at, updated_at FROM workflows WHERE id = ?`,
		id,
	).Scan(&wf.ID, &wf.DailyRunID, &wf.ChannelID, &state, &wf.Version, &wf.NextActionAt, &wf.CreatedAt, &wf.UpdatedAt)

	if errors.Is(err, sql.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}

	if err != nil {
		return Workflow{}, fmt.Errorf("get workflow: %w", err)
	}

	wf.State = State(state)
	return wf, nil
}

func (r *Repository) ListWorkflows(ctx context.Context, limit int) ([]Workflow, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, daily_run_id, channel_id, state, version, next_action_at, created_at, updated_at FROM workflows ORDER BY created_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	defer rows.Close()

	var out []Workflow
	for rows.Next() {
		var wf Workflow
		var state string
		if err := rows.Scan(&wf.ID, &wf.DailyRunID, &wf.ChannelID, &state, &wf.Version, &wf.NextActionAt, &wf.CreatedAt, &wf.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan workflow: %w", err)
		}
		wf.State = State(state)
		out = append(out, wf)
	}

	return out, rows.Err()
}

func (r *Repository) Transition(ctx context.Context, workflowID string, expectedVersion int, to State) (Workflow, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Workflow{}, fmt.Errorf("begin transition tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	wf, err := transitionTx(ctx, tx, workflowID, expectedVersion, to)
	if err != nil {
		return Workflow{}, err
	}

	if err := tx.Commit(); err != nil {
		return Workflow{}, fmt.Errorf("commit transition: %w", err)
	}

	return wf, nil
}

func (r *Repository) CreateRevisionAtomic(ctx context.Context, rev Revision) (Revision, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Revision{}, fmt.Errorf("begin create revision tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var maxNo int
	if err := tx.QueryRowContext(
		ctx,
		`SELECT COALESCE(MAX(revision_no), 0) FROM content_revisions WHERE workflow_id = ?`,
		rev.WorkflowID,
	).Scan(&maxNo); err != nil {
		return Revision{}, fmt.Errorf("next revision no: %w", err)
	}

	rev.RevisionNo = maxNo + 1
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO content_revisions (id, workflow_id, kind, parent_id, revision_no, payload_json, digest, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rev.ID, rev.WorkflowID, rev.Kind, rev.ParentID, rev.RevisionNo, rev.PayloadJSON, rev.Digest, rev.CreatedAt,
	)
	if err != nil {
		return Revision{}, fmt.Errorf("insert revision: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Revision{}, fmt.Errorf("commit revision: %w", err)
	}

	return rev, nil
}

func (r *Repository) LatestRevisionByKind(ctx context.Context, workflowID, kind string) (Revision, error) {
	var rev Revision
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, workflow_id, kind, parent_id, revision_no, payload_json, digest, created_at
		 FROM content_revisions WHERE workflow_id = ? AND kind = ? ORDER BY revision_no DESC LIMIT 1`,
		workflowID, kind,
	).Scan(&rev.ID, &rev.WorkflowID, &rev.Kind, &rev.ParentID, &rev.RevisionNo, &rev.PayloadJSON, &rev.Digest, &rev.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Revision{}, ErrNotFound
	}
	if err != nil {
		return Revision{}, fmt.Errorf("load latest %s revision: %w", kind, err)
	}

	return rev, nil
}

func (r *Repository) RecordApproval(ctx context.Context, workflowID string, input ApprovalInput, nextState State) (Workflow, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Workflow{}, fmt.Errorf("begin approval tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	wf, err := ApplyApprovalTx(ctx, tx, workflowID, input, nextState)
	if err != nil {
		return Workflow{}, err
	}

	if err := tx.Commit(); err != nil {
		return Workflow{}, fmt.Errorf("commit approval: %w", err)
	}

	return wf, nil
}

func ApplyApprovalTx(ctx context.Context, tx *sql.Tx, workflowID string, input ApprovalInput, nextState State) (Workflow, error) {
	expectedKind := "proposal"
	if input.Gate == "gate2" {
		expectedKind = "final"
	}

	var latestID, storedDigest string
	err := tx.QueryRowContext(
		ctx,
		`SELECT id, digest FROM content_revisions WHERE workflow_id = ? AND kind = ? ORDER BY revision_no DESC LIMIT 1`,
		workflowID, expectedKind,
	).Scan(&latestID, &storedDigest)

	if errors.Is(err, sql.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}

	if err != nil {
		return Workflow{}, fmt.Errorf("lookup latest %s revision: %w", expectedKind, err)
	}

	if latestID != input.RevisionID || storedDigest != input.Digest {
		return Workflow{}, ErrDigestMismatch
	}

	var version int
	if err := tx.QueryRowContext(ctx, `SELECT version FROM workflows WHERE id = ?`, workflowID).Scan(&version); err != nil {
		return Workflow{}, fmt.Errorf("lookup workflow version: %w", err)
	}

	wf, err := transitionTx(ctx, tx, workflowID, version, nextState)
	if err != nil {
		return Workflow{}, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO approvals (id, workflow_id, gate, revision_id, digest, decision, operator_id, decided_at, reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), workflowID, input.Gate, input.RevisionID, input.Digest, input.Decision, input.OperatorID, now, input.Reason,
	)
	if err != nil {
		return Workflow{}, fmt.Errorf("insert approval: %w", err)
	}

	if err := appendEventTx(ctx, tx, "workflow", workflowID, "approval.decided", map[string]any{
		"gate":        input.Gate,
		"revision_id": input.RevisionID,
		"decision":    input.Decision,
		"operator_id": input.OperatorID,
	}, now); err != nil {
		return Workflow{}, err
	}

	if input.Decision == "approve" || input.Decision == "revise" || input.Decision == "new_topic" {
		if err := enqueueNextStageTx(ctx, tx, workflowID, input.Gate, input.Decision, now); err != nil {
			return Workflow{}, err
		}
	}

	// Invalidate any remaining unconsumed callback buttons for this workflow revision.
	_, _ = tx.ExecContext(
		ctx,
		`UPDATE callback_actions SET consumed_at = ? WHERE consumed_at IS NULL AND approval_target LIKE ?`,
		now, "%"+input.RevisionID+"%",
	)

	return wf, nil
}

func enqueueNextStageTx(ctx context.Context, tx *sql.Tx, workflowID, gate, decision, now string) error {
	var stage string
	var priority int

	switch {
	case gate == "gate1" && decision == "approve":
		stage = "produce"
		priority = 8
	case gate == "gate2" && decision == "approve":
		stage = "publish"
		priority = 10
	case gate == "gate1" && (decision == "revise" || decision == "new_topic"):
		stage = "research"
		priority = 6
	case gate == "gate2" && decision == "revise":
		stage = "produce"
		priority = 9
	default:
		return nil
	}

	runAfter := now
	if stage == "publish" {
		var nextActionAt sql.NullString
		_ = tx.QueryRowContext(ctx, `SELECT next_action_at FROM workflows WHERE id = ?`, workflowID).Scan(&nextActionAt)
		if nextActionAt.Valid && nextActionAt.String > now {
			runAfter = nextActionAt.String
		}
	}

	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO tasks (id, workflow_id, agent_id, type, status, priority, attempts, run_after, created_at, updated_at)
		 VALUES (?, ?, NULL, ?, 'queued', ?, 0, ?, ?, ?)`,
		uuid.NewString(), workflowID, stage, priority, runAfter, now, now,
	)
	if err != nil {
		return fmt.Errorf("enqueue next stage %s: %w", stage, err)
	}

	return nil
}

func (r *Repository) ListEvents(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT sequence, aggregate_type, aggregate_id, event_type, payload_json, created_at FROM events WHERE sequence > ? ORDER BY sequence ASC LIMIT ?`,
		afterSeq, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()

	var out []Event
	for rows.Next() {
		var ev Event
		if err := rows.Scan(&ev.Sequence, &ev.AggregateType, &ev.AggregateID, &ev.EventType, &ev.PayloadJSON, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		out = append(out, ev)
	}

	return out, rows.Err()
}

// TransitionTx validates and applies a workflow state transition with optimistic concurrency
// and appends the corresponding journal event inside the caller-managed transaction.
func TransitionTx(ctx context.Context, tx *sql.Tx, workflowID string, expectedVersion int, to State) (Workflow, error) {
	return transitionTx(ctx, tx, workflowID, expectedVersion, to)
}

func transitionTx(ctx context.Context, tx *sql.Tx, workflowID string, expectedVersion int, to State) (Workflow, error) {
	var wf Workflow
	var stateStr string

	err := tx.QueryRowContext(
		ctx,
		`SELECT id, daily_run_id, channel_id, state, version, next_action_at, created_at, updated_at FROM workflows WHERE id = ?`,
		workflowID,
	).Scan(&wf.ID, &wf.DailyRunID, &wf.ChannelID, &stateStr, &wf.Version, &wf.NextActionAt, &wf.CreatedAt, &wf.UpdatedAt)

	if errors.Is(err, sql.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}

	if err != nil {
		return Workflow{}, fmt.Errorf("load workflow for transition: %w", err)
	}

	wf.State = State(stateStr)
	if wf.Version != expectedVersion {
		return Workflow{}, ErrConflict
	}

	if !CanTransition(wf.State, to) {
		return Workflow{}, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, wf.State, to)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	res, err := tx.ExecContext(
		ctx,
		`UPDATE workflows SET state = ?, version = version + 1, updated_at = ? WHERE id = ? AND version = ?`,
		string(to), now, workflowID, expectedVersion,
	)
	if err != nil {
		return Workflow{}, fmt.Errorf("update workflow state: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return Workflow{}, ErrConflict
	}

	if err := appendEventTx(ctx, tx, "workflow", workflowID, "workflow.transitioned", map[string]any{
		"from": wf.State,
		"to":   to,
	}, now); err != nil {
		return Workflow{}, err
	}

	wf.State = to
	wf.Version++
	wf.UpdatedAt = now
	return wf, nil
}

func appendEventTx(ctx context.Context, tx *sql.Tx, aggType, aggID, eventType string, payload any, now string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal event payload: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO events (aggregate_type, aggregate_id, event_type, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		aggType, aggID, eventType, string(raw), now,
	)
	if err != nil {
		return fmt.Errorf("insert event: %w", err)
	}

	return nil
}
