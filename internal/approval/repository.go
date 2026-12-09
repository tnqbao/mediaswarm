package approval

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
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

// RecordUpdate inserts a Telegram update ID idempotently and returns true if it was already processed.
func (r *Repository) RecordUpdate(ctx context.Context, updateID int64) (bool, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := r.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO telegram_updates (update_id, received_at, processing_state) VALUES (?, ?, 'processed')`,
		updateID, now,
	)
	if err != nil {
		return false, fmt.Errorf("record telegram update %d: %w", updateID, err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("telegram update rows affected: %w", err)
	}

	return affected == 0, nil
}

func (r *Repository) LastUpdateID(ctx context.Context) (int64, error) {
	var last int64
	if err := r.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(update_id), 0) FROM telegram_updates`).Scan(&last); err != nil {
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
