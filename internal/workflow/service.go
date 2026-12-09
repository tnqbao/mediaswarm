package workflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound          = errors.New("workflow not found")
	ErrInvalidTransition = errors.New("invalid workflow state transition")
	ErrConflict          = errors.New("optimistic version conflict")
	ErrDigestMismatch    = errors.New("revision digest mismatch")
)

type Workflow struct {
	ID           string  `json:"id"`
	DailyRunID   *string `json:"daily_run_id,omitempty"`
	ChannelID    string  `json:"channel_id"`
	State        State   `json:"state"`
	Version      int     `json:"version"`
	NextActionAt *string `json:"next_action_at,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

type Revision struct {
	ID          string  `json:"id"`
	WorkflowID  string  `json:"workflow_id"`
	Kind        string  `json:"kind"`
	ParentID    *string `json:"parent_id,omitempty"`
	RevisionNo  int     `json:"revision_no"`
	PayloadJSON string  `json:"payload_json"`
	Digest      string  `json:"digest"`
	CreatedAt   string  `json:"created_at"`
}

type ApprovalInput struct {
	Gate       string `json:"gate"`
	RevisionID string `json:"revision_id"`
	Digest     string `json:"digest"`
	Decision   string `json:"decision"`
	OperatorID string `json:"operator_id"`
	Reason     string `json:"reason"`
}

type Event struct {
	Sequence      int64  `json:"sequence"`
	AggregateType string `json:"aggregate_type"`
	AggregateID   string `json:"aggregate_id"`
	EventType     string `json:"event_type"`
	PayloadJSON   string `json:"payload_json"`
	CreatedAt     string `json:"created_at"`
}

type Service struct {
	db *sql.DB
}

func NewService(db *sql.DB) *Service {
	return &Service{db: db}
}

func (s *Service) CreateWorkflow(ctx context.Context, channelID string, dailyRunID *string) (Workflow, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	wf := Workflow{
		ID:         uuid.NewString(),
		DailyRunID: dailyRunID,
		ChannelID:  channelID,
		State:      StatePlanned,
		Version:    1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Workflow{}, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO workflows (id, daily_run_id, channel_id, state, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		wf.ID, wf.DailyRunID, wf.ChannelID, string(wf.State), wf.Version, wf.CreatedAt, wf.UpdatedAt,
	)
	if err != nil {
		return Workflow{}, err
	}

	if err := appendEvent(ctx, tx, "workflow", wf.ID, "workflow.created", map[string]any{"state": wf.State}, now); err != nil {
		return Workflow{}, err
	}

	if err := tx.Commit(); err != nil {
		return Workflow{}, err
	}

	return wf, nil
}

func (s *Service) GetWorkflow(ctx context.Context, id string) (Workflow, error) {
	var wf Workflow
	var state string

	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, daily_run_id, channel_id, state, version, next_action_at, created_at, updated_at FROM workflows WHERE id = ?`,
		id,
	).Scan(&wf.ID, &wf.DailyRunID, &wf.ChannelID, &state, &wf.Version, &wf.NextActionAt, &wf.CreatedAt, &wf.UpdatedAt)

	if errors.Is(err, sql.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}

	if err != nil {
		return Workflow{}, err
	}

	wf.State = State(state)
	return wf, nil
}

func (s *Service) ListWorkflows(ctx context.Context, limit int) ([]Workflow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, daily_run_id, channel_id, state, version, next_action_at, created_at, updated_at FROM workflows ORDER BY created_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Workflow
	for rows.Next() {
		var wf Workflow
		var state string
		if err := rows.Scan(&wf.ID, &wf.DailyRunID, &wf.ChannelID, &state, &wf.Version, &wf.NextActionAt, &wf.CreatedAt, &wf.UpdatedAt); err != nil {
			return nil, err
		}
		wf.State = State(state)
		out = append(out, wf)
	}

	return out, rows.Err()
}

func (s *Service) Transition(ctx context.Context, workflowID string, expectedVersion int, to State) (Workflow, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Workflow{}, err
	}
	defer func() { _ = tx.Rollback() }()

	wf, err := transitionTx(ctx, tx, workflowID, expectedVersion, to)
	if err != nil {
		return Workflow{}, err
	}

	if err := tx.Commit(); err != nil {
		return Workflow{}, err
	}

	return wf, nil
}

func (s *Service) CreateRevision(ctx context.Context, workflowID, kind string, parentID *string, revisionNo int, payloadJSON string) (Revision, error) {
	sum := sha256.Sum256([]byte(payloadJSON))
	rev := Revision{
		ID:          uuid.NewString(),
		WorkflowID:  workflowID,
		Kind:        kind,
		ParentID:    parentID,
		RevisionNo:  revisionNo,
		PayloadJSON: payloadJSON,
		Digest:      hex.EncodeToString(sum[:]),
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO content_revisions (id, workflow_id, kind, parent_id, revision_no, payload_json, digest, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rev.ID, rev.WorkflowID, rev.Kind, rev.ParentID, rev.RevisionNo, rev.PayloadJSON, rev.Digest, rev.CreatedAt,
	)
	if err != nil {
		return Revision{}, err
	}

	return rev, nil
}

func (s *Service) RecordApproval(ctx context.Context, workflowID string, input ApprovalInput) (Workflow, error) {
	nextState, err := resolveApprovalTargetState(input.Gate, input.Decision)
	if err != nil {
		return Workflow{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Workflow{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var storedDigest string
	err = tx.QueryRowContext(
		ctx,
		`SELECT digest FROM content_revisions WHERE id = ? AND workflow_id = ?`,
		input.RevisionID, workflowID,
	).Scan(&storedDigest)

	if errors.Is(err, sql.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}

	if err != nil {
		return Workflow{}, err
	}

	if storedDigest != input.Digest {
		return Workflow{}, ErrDigestMismatch
	}

	var version int
	if err := tx.QueryRowContext(ctx, `SELECT version FROM workflows WHERE id = ?`, workflowID).Scan(&version); err != nil {
		return Workflow{}, err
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
		return Workflow{}, err
	}

	if err := appendEvent(ctx, tx, "workflow", workflowID, "approval.decided", map[string]any{
		"gate":        input.Gate,
		"revision_id": input.RevisionID,
		"decision":    input.Decision,
		"operator_id": input.OperatorID,
	}, now); err != nil {
		return Workflow{}, err
	}

	if err := tx.Commit(); err != nil {
		return Workflow{}, err
	}

	return wf, nil
}

func (s *Service) ListEvents(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT sequence, aggregate_type, aggregate_id, event_type, payload_json, created_at FROM events WHERE sequence > ? ORDER BY sequence ASC LIMIT ?`,
		afterSeq, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Event
	for rows.Next() {
		var ev Event
		if err := rows.Scan(&ev.Sequence, &ev.AggregateType, &ev.AggregateID, &ev.EventType, &ev.PayloadJSON, &ev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}

	return out, rows.Err()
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
		return Workflow{}, err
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
		return Workflow{}, err
	}

	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return Workflow{}, ErrConflict
	}

	if err := appendEvent(ctx, tx, "workflow", workflowID, "workflow.transitioned", map[string]any{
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

func appendEvent(ctx context.Context, tx *sql.Tx, aggType, aggID, eventType string, payload any, now string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO events (aggregate_type, aggregate_id, event_type, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		aggType, aggID, eventType, string(raw), now,
	)
	return err
}

func resolveApprovalTargetState(gate, decision string) (State, error) {
	if gate == "gate1" {
		switch decision {
		case "approve":
			return StateIdeaApproved, nil
		case "revise":
			return StateResearching, nil
		case "reject":
			return StateRejected, nil
		}
	}

	if gate == "gate2" {
		switch decision {
		case "approve":
			return StateFinalApproved, nil
		case "revise":
			return StateCreating, nil
		case "reject":
			return StateRejected, nil
		}
	}

	return "", fmt.Errorf("invalid gate %q or decision %q", gate, decision)
}
