package approval

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

var ErrCallbackUnavailable = errors.New("callback action is expired, already consumed, or unauthorized")

type CallbackTarget struct {
	WorkflowID string `json:"workflow_id"`
	Gate       string `json:"gate"`
	RevisionID string `json:"revision_id"`
	Digest     string `json:"digest"`
	Decision   string `json:"decision"`
}

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// BeginUpdate records a Telegram update as received and returns true only if it was already processed.
func (r *Repository) BeginUpdate(ctx context.Context, updateID int64) (bool, error) {
	var state string
	err := r.db.QueryRowContext(ctx, `SELECT processing_state FROM telegram_updates WHERE update_id = ?`, updateID).Scan(&state)
	if err == nil {
		return state == "processed", nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("check telegram update %d: %w", updateID, err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = r.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO telegram_updates (update_id, received_at, processing_state) VALUES (?, ?, 'received')`,
		updateID, now,
	)
	if err != nil {
		return false, fmt.Errorf("record telegram update %d: %w", updateID, err)
	}

	return false, nil
}

func (r *Repository) MarkUpdateProcessed(ctx context.Context, updateID int64) error {
	_, err := r.db.ExecContext(ctx, `UPDATE telegram_updates SET processing_state = 'processed' WHERE update_id = ?`, updateID)
	if err != nil {
		return fmt.Errorf("mark telegram update %d processed: %w", updateID, err)
	}

	return nil
}

func (r *Repository) LastUpdateID(ctx context.Context) (int64, error) {
	var last int64
	if err := r.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(update_id), 0) FROM telegram_updates WHERE processing_state = 'processed'`).Scan(&last); err != nil {
		return 0, fmt.Errorf("query last telegram update id: %w", err)
	}

	return last, nil
}

func (r *Repository) SaveCallbackAction(ctx context.Context, opaqueID string, target CallbackTarget, allowedActor string, expiresAt time.Time) error {
	payload, err := json.Marshal(target)
	if err != nil {
		return fmt.Errorf("marshal callback target: %w", err)
	}

	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO callback_actions (opaque_id, approval_target, allowed_actor, expires_at) VALUES (?, ?, ?, ?)`,
		opaqueID, string(payload), allowedActor, expiresAt.UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("insert callback action: %w", err)
	}

	return nil
}

// ConsumeCallbackAction atomically marks an unexpired, unconsumed opaque callback as used by allowedActor.
func (r *Repository) ConsumeCallbackAction(ctx context.Context, opaqueID, actor string) (CallbackTarget, error) {
	now := time.Now().UTC().Format(time.RFC3339)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return CallbackTarget{}, fmt.Errorf("begin callback consume tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var rawTarget string
	err = tx.QueryRowContext(
		ctx,
		`SELECT approval_target FROM callback_actions WHERE opaque_id = ? AND allowed_actor = ? AND consumed_at IS NULL AND expires_at > ?`,
		opaqueID, actor, now,
	).Scan(&rawTarget)
	if errors.Is(err, sql.ErrNoRows) {
		return CallbackTarget{}, ErrCallbackUnavailable
	}
	if err != nil {
		return CallbackTarget{}, fmt.Errorf("select callback action: %w", err)
	}

	res, err := tx.ExecContext(
		ctx,
		`UPDATE callback_actions SET consumed_at = ? WHERE opaque_id = ? AND allowed_actor = ? AND consumed_at IS NULL`,
		now, opaqueID, actor,
	)
	if err != nil {
		return CallbackTarget{}, fmt.Errorf("consume callback action: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return CallbackTarget{}, fmt.Errorf("callback consume rows affected: %w", err)
	}
	if affected == 0 {
		return CallbackTarget{}, ErrCallbackUnavailable
	}

	var target CallbackTarget
	if err := json.Unmarshal([]byte(rawTarget), &target); err != nil {
		return CallbackTarget{}, fmt.Errorf("unmarshal callback target: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return CallbackTarget{}, fmt.Errorf("commit callback consume: %w", err)
	}

	return target, nil
}

// PeekCallbackAction checks whether an unexpired, unconsumed callback exists for actor without consuming it.
func (r *Repository) PeekCallbackAction(ctx context.Context, opaqueID, actor string) (CallbackTarget, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	var rawTarget string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT approval_target FROM callback_actions WHERE opaque_id = ? AND allowed_actor = ? AND consumed_at IS NULL AND expires_at > ?`,
		opaqueID, actor, now,
	).Scan(&rawTarget)
	if errors.Is(err, sql.ErrNoRows) {
		return CallbackTarget{}, ErrCallbackUnavailable
	}
	if err != nil {
		return CallbackTarget{}, fmt.Errorf("peek callback action: %w", err)
	}

	var target CallbackTarget
	if err := json.Unmarshal([]byte(rawTarget), &target); err != nil {
		return CallbackTarget{}, fmt.Errorf("unmarshal callback target: %w", err)
	}
	return target, nil
}

// ConsumeAndApprove atomically consumes the callback action, records the workflow approval,
// and enqueues the next pipeline stage inside a single SQLite transaction.
func (r *Repository) ConsumeAndApprove(ctx context.Context, opaqueID, actor string) (CallbackTarget, workflow.Workflow, error) {
	return r.ConsumeAndApproveWithReason(ctx, opaqueID, actor, "")
}

// ConsumeAndApproveWithReason is like ConsumeAndApprove, persisting optional owner revision feedback.
func (r *Repository) ConsumeAndApproveWithReason(ctx context.Context, opaqueID, actor, reason string) (CallbackTarget, workflow.Workflow, error) {
	now := time.Now().UTC().Format(time.RFC3339)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return CallbackTarget{}, workflow.Workflow{}, fmt.Errorf("begin atomic approval tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var rawTarget string
	err = tx.QueryRowContext(
		ctx,
		`SELECT approval_target FROM callback_actions WHERE opaque_id = ? AND allowed_actor = ? AND consumed_at IS NULL AND expires_at > ?`,
		opaqueID, actor, now,
	).Scan(&rawTarget)
	if errors.Is(err, sql.ErrNoRows) {
		return CallbackTarget{}, workflow.Workflow{}, ErrCallbackUnavailable
	}
	if err != nil {
		return CallbackTarget{}, workflow.Workflow{}, fmt.Errorf("select callback action: %w", err)
	}

	res, err := tx.ExecContext(
		ctx,
		`UPDATE callback_actions SET consumed_at = ? WHERE opaque_id = ? AND allowed_actor = ? AND consumed_at IS NULL`,
		now, opaqueID, actor,
	)
	if err != nil {
		return CallbackTarget{}, workflow.Workflow{}, fmt.Errorf("consume callback action: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return CallbackTarget{}, workflow.Workflow{}, fmt.Errorf("callback consume rows affected: %w", err)
	}
	if affected == 0 {
		return CallbackTarget{}, workflow.Workflow{}, ErrCallbackUnavailable
	}

	var target CallbackTarget
	if err := json.Unmarshal([]byte(rawTarget), &target); err != nil {
		return CallbackTarget{}, workflow.Workflow{}, fmt.Errorf("unmarshal callback target: %w", err)
	}

	effectiveDecision := target.Decision
	if effectiveDecision == "feedback" {
		effectiveDecision = "revise"
	}

	nextState, err := resolveGateNextState(target.Gate, effectiveDecision)
	if err != nil {
		return CallbackTarget{}, workflow.Workflow{}, err
	}

	wf, err := workflow.ApplyApprovalTx(ctx, tx, target.WorkflowID, workflow.ApprovalInput{
		Gate:       target.Gate,
		RevisionID: target.RevisionID,
		Digest:     target.Digest,
		Decision:   effectiveDecision,
		OperatorID: actor,
		Reason:     reason,
	}, nextState)
	if err != nil {
		return target, workflow.Workflow{}, err
	}

	if err := tx.Commit(); err != nil {
		return CallbackTarget{}, workflow.Workflow{}, fmt.Errorf("commit atomic approval: %w", err)
	}

	return target, wf, nil
}

func resolveGateNextState(gate, decision string) (workflow.State, error) {
	switch gate {
	case "gate1":
		switch decision {
		case "approve":
			return workflow.StateIdeaApproved, nil
		case "revise", "new_topic":
			return workflow.StateResearching, nil
		case "reject":
			return workflow.StateRejected, nil
		}
	case "gate2":
		switch decision {
		case "approve":
			return workflow.StateFinalApproved, nil
		case "revise":
			return workflow.StateCreating, nil
		case "reject":
			return workflow.StateRejected, nil
		}
	}

	return "", fmt.Errorf("invalid gate %q or decision %q", gate, decision)
}

// TriggerAdHocPost atomically creates an immediate, out-of-schedule workflow (daily_run_id = NULL,
// next_action_at = NULL) and enqueues its initial research task without affecting daily_runs quotas.
func (r *Repository) TriggerAdHocPost(ctx context.Context, channelID string) (string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin ad-hoc post tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	wfID := uuid.NewString()
	nowStr := time.Now().UTC().Format(time.RFC3339)

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO workflows (id, daily_run_id, channel_id, state, version, next_action_at, created_at, updated_at)
		 VALUES (?, NULL, ?, 'PLANNED', 1, NULL, ?, ?)`,
		wfID, channelID, nowStr, nowStr,
	)
	if err != nil {
		return "", fmt.Errorf("insert ad-hoc workflow: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO tasks (id, workflow_id, agent_id, type, status, priority, attempts, run_after, created_at, updated_at)
		 VALUES (?, ?, NULL, 'research', 'queued', 9, 0, ?, ?, ?)`,
		uuid.NewString(), wfID, nowStr, nowStr, nowStr,
	)
	if err != nil {
		return "", fmt.Errorf("enqueue ad-hoc research task: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit ad-hoc post tx: %w", err)
	}

	return wfID, nil
}
