package budget

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) EnsureDefaultLimits(ctx context.Context, companyID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	defaults := []struct {
		provider  string
		operation string
		limit     int
	}{
		{"antigravity", "agent_call", 50},
		{"muse", "image", 20},
		{"muse", "text_to_video", 5},
		{"muse", "image_to_video", 5},
	}

	for _, d := range defaults {
		if _, err := r.db.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO budget_limits (id, scope_type, scope_id, provider, operation, daily_limit, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), ScopeCompany, companyID, d.provider, d.operation, d.limit, now,
		); err != nil {
			return fmt.Errorf("seed default budget limit %s/%s: %w", d.provider, d.operation, err)
		}
	}

	return nil
}

func (r *Repository) ListLimits(ctx context.Context) ([]Limit, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, scope_type, scope_id, provider, operation, daily_limit, updated_at
		 FROM budget_limits ORDER BY scope_type ASC, provider ASC, operation ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list budget limits: %w", err)
	}
	defer rows.Close()

	var out []Limit
	for rows.Next() {
		var l Limit
		if err := rows.Scan(&l.ID, &l.ScopeType, &l.ScopeID, &l.Provider, &l.Operation, &l.DailyLimit, &l.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan budget limit: %w", err)
		}
		out = append(out, l)
	}

	return out, rows.Err()
}

func (r *Repository) UpsertLimit(ctx context.Context, input UpsertLimitInput) (Limit, error) {
	scopeType := strings.TrimSpace(input.ScopeType)
	if scopeType != ScopeCompany && scopeType != ScopeChannel {
		return Limit{}, fmt.Errorf("%w: scope_type must be company or channel", ErrInvalidLimit)
	}
	if strings.TrimSpace(input.ScopeID) == "" || strings.TrimSpace(input.Provider) == "" || strings.TrimSpace(input.Operation) == "" {
		return Limit{}, fmt.Errorf("%w: scope_id, provider, and operation are required", ErrInvalidLimit)
	}
	if input.DailyLimit < 0 {
		return Limit{}, fmt.Errorf("%w: daily_limit must be >= 0", ErrInvalidLimit)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	id := uuid.NewString()
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO budget_limits (id, scope_type, scope_id, provider, operation, daily_limit, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (scope_type, scope_id, provider, operation) DO UPDATE SET
		   daily_limit = excluded.daily_limit,
		   updated_at = excluded.updated_at`,
		id, scopeType, strings.TrimSpace(input.ScopeID), strings.TrimSpace(input.Provider), strings.TrimSpace(input.Operation), input.DailyLimit, now,
	)
	if err != nil {
		return Limit{}, fmt.Errorf("upsert budget limit: %w", err)
	}

	var l Limit
	err = r.db.QueryRowContext(
		ctx,
		`SELECT id, scope_type, scope_id, provider, operation, daily_limit, updated_at
		 FROM budget_limits WHERE scope_type = ? AND scope_id = ? AND provider = ? AND operation = ?`,
		scopeType, strings.TrimSpace(input.ScopeID), strings.TrimSpace(input.Provider), strings.TrimSpace(input.Operation),
	).Scan(&l.ID, &l.ScopeType, &l.ScopeID, &l.Provider, &l.Operation, &l.DailyLimit, &l.UpdatedAt)
	if err != nil {
		return Limit{}, fmt.Errorf("reload budget limit: %w", err)
	}

	return l, nil
}

// Reserve atomically claims one daily budget unit for operationKey inside a write transaction.
// Retrying with the same operationKey is idempotent and does not consume additional capacity.
func (r *Repository) Reserve(ctx context.Context, opKey, scopeDate, companyID, channelID, prov, op string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin budget reserve tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Serialize concurrent writers cleanly in SQLite by touching a write lock early via idempotency check.
	var existingStatus string
	err = tx.QueryRowContext(ctx, `SELECT status FROM budget_reservations WHERE operation_key = ?`, opKey).Scan(&existingStatus)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check existing reservation: %w", err)
	}

	if err := checkScopeLimitTx(ctx, tx, ScopeCompany, companyID, scopeDate, "", prov, op); err != nil {
		return err
	}
	if channelID != "" {
		if err := checkScopeLimitTx(ctx, tx, ScopeChannel, channelID, scopeDate, channelID, prov, op); err != nil {
			return err
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO budget_reservations (id, operation_key, scope_date, channel_id, provider, operation, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), opKey, scopeDate, channelID, prov, op, StatusReserved, now, now,
	)
	if err != nil {
		return fmt.Errorf("insert budget reservation: %w", err)
	}

	return tx.Commit()
}

func checkScopeLimitTx(ctx context.Context, tx *sql.Tx, scopeType, scopeID, scopeDate, channelFilter, prov, op string) error {
	var limit int
	err := tx.QueryRowContext(
		ctx,
		`SELECT daily_limit FROM budget_limits WHERE scope_type = ? AND scope_id = ? AND provider = ? AND operation = ?`,
		scopeType, scopeID, prov, op,
	).Scan(&limit)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lookup %s budget limit: %w", scopeType, err)
	}

	var used int
	if channelFilter != "" {
		err = tx.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM budget_reservations WHERE scope_date = ? AND channel_id = ? AND provider = ? AND operation = ? AND status IN ('reserved', 'settled', 'unknown')`,
			scopeDate, channelFilter, prov, op,
		).Scan(&used)
	}
	if channelFilter == "" {
		err = tx.QueryRowContext(
			ctx,
			`SELECT COUNT(1) FROM budget_reservations WHERE scope_date = ? AND provider = ? AND operation = ? AND status IN ('reserved', 'settled', 'unknown')`,
			scopeDate, prov, op,
		).Scan(&used)
	}
	if err != nil {
		return fmt.Errorf("count %s budget reservations: %w", scopeType, err)
	}

	if used >= limit {
		return fmt.Errorf("%w: %s %s/%s limit %d reached for %s", ErrBudgetExceeded, scopeType, prov, op, limit, scopeDate)
	}

	return nil
}

func (r *Repository) Settle(ctx context.Context, opKey, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE budget_reservations SET status = ?, updated_at = ? WHERE operation_key = ?`,
		status, now, opKey,
	)
	if err != nil {
		return fmt.Errorf("settle budget reservation: %w", err)
	}

	return nil
}

func (r *Repository) RecordUsage(ctx context.Context, rec UsageRecord) error {
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.RecordedAt == "" {
		rec.RecordedAt = time.Now().UTC().Format(time.RFC3339)
	}

	_, err := r.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO usage_records (id, provider, task_id, channel_id, operation_key, usage_type, observed_amount, unit, recorded_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.Provider, rec.TaskID, rec.ChannelID, rec.OperationKey, rec.UsageType, rec.ObservedAmount, rec.Unit, rec.RecordedAt,
	)
	if err != nil {
		return fmt.Errorf("record usage: %w", err)
	}

	return nil
}

func (r *Repository) QueryUsage(ctx context.Context, from, to, channelID string) ([]UsageRecord, error) {
	query := `SELECT id, provider, task_id, channel_id, operation_key, usage_type, observed_amount, unit, recorded_at FROM usage_records WHERE 1=1`
	var args []any
	if from != "" {
		query += ` AND recorded_at >= ?`
		args = append(args, from)
	}
	if to != "" {
		query += ` AND recorded_at <= ?`
		args = append(args, to)
	}
	if channelID != "" {
		query += ` AND channel_id = ?`
		args = append(args, channelID)
	}
	query += ` ORDER BY recorded_at DESC LIMIT 200`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query usage records: %w", err)
	}
	defer rows.Close()

	var out []UsageRecord
	for rows.Next() {
		var u UsageRecord
		if err := rows.Scan(&u.ID, &u.Provider, &u.TaskID, &u.ChannelID, &u.OperationKey, &u.UsageType, &u.ObservedAmount, &u.Unit, &u.RecordedAt); err != nil {
			return nil, fmt.Errorf("scan usage record: %w", err)
		}
		out = append(out, u)
	}

	return out, rows.Err()
}
