package company

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var ErrNotFound = errors.New("company not found")

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) EnsureSeeded(ctx context.Context) error {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM companies`).Scan(&count); err != nil {
		return fmt.Errorf("count companies: %w", err)
	}

	if count > 0 {
		return nil
	}

	now := time.Now().UTC().Format(time.RFC3339)
	compID := uuid.NewString()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO companies (id, name, timezone, settings, status, created_at, updated_at) VALUES (?, 'MediaSwarm', 'UTC', '{}', 'paused', ?, ?)`,
		compID, now, now,
	)
	if err != nil {
		return fmt.Errorf("insert default company: %w", err)
	}

	if err := seedDepartments(ctx, tx, compID); err != nil {
		return err
	}

	if err := seedChannels(ctx, tx, compID, now); err != nil {
		return err
	}

	return tx.Commit()
}

func (r *Repository) GetCompany(ctx context.Context) (Company, error) {
	var c Company
	err := r.db.QueryRowContext(ctx, `SELECT id, name, timezone, status FROM companies LIMIT 1`).
		Scan(&c.ID, &c.Name, &c.Timezone, &c.Status)

	if errors.Is(err, sql.ErrNoRows) {
		return Company{}, ErrNotFound
	}

	if err != nil {
		return Company{}, fmt.Errorf("get company: %w", err)
	}

	return c, nil
}

func (r *Repository) UpdateStatus(ctx context.Context, id, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE companies SET status = ?, updated_at = ? WHERE id = ?`,
		status, now, id,
	)
	if err != nil {
		return fmt.Errorf("update company status: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}

	if affected == 0 {
		return ErrNotFound
	}

	return nil
}

func (r *Repository) ListChannels(ctx context.Context) ([]Channel, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, company_id, key, topic, daily_target, enabled FROM channels ORDER BY key ASC`)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer rows.Close()

	var out []Channel
	for rows.Next() {
		var ch Channel
		var enabled int
		if err := rows.Scan(&ch.ID, &ch.CompanyID, &ch.Key, &ch.Topic, &ch.DailyTarget, &enabled); err != nil {
			return nil, fmt.Errorf("scan channel: %w", err)
		}
		ch.Enabled = enabled == 1
		out = append(out, ch)
	}

	return out, rows.Err()
}

func seedDepartments(ctx context.Context, tx *sql.Tx, compID string) error {
	depts := []struct{ key, name string }{
		{"research", "Research"},
		{"creative", "Creative"},
		{"production", "Production"},
		{"qc", "Quality Control"},
		{"publishing", "Publishing"},
		{"growth", "Growth"},
	}

	for _, d := range depts {
		_, err := tx.ExecContext(
			ctx,
			`INSERT INTO departments (id, company_id, key, name) VALUES (?, ?, ?, ?)`,
			uuid.NewString(), compID, d.key, d.name,
		)
		if err != nil {
			return fmt.Errorf("seed department %s: %w", d.key, err)
		}
	}

	return nil
}

func seedChannels(ctx context.Context, tx *sql.Tx, compID, now string) error {
	channels := []struct{ key, topic, locale, sched string }{
		{"ai-model", "Fictional adult AI fashion/model imagery", `{"locales":["es-MX","en-US"]}`, `{"timezone":"America/Mexico_City"}`},
		{"ai-film-mx", "Chinese AI short-film trends", `{"locales":["es-MX"]}`, `{"timezone":"America/Mexico_City"}`},
		{"ai-film-en", "Chinese AI short-film trends", `{"locales":["en-US","en-GB"]}`, `{"timezone":"America/New_York"}`},
		{"world-news", "Military and economy news summaries", `{"locales":["en-US","en-GB"]}`, `{"timezone":"Europe/London"}`},
		{"tech-news", "Technology, software and AI news", `{"locales":["en-US","en-GB"]}`, `{"timezone":"America/New_York"}`},
	}

	for _, ch := range channels {
		_, err := tx.ExecContext(
			ctx,
			`INSERT INTO channels (id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 1, 1, ?, ?)`,
			uuid.NewString(), compID, ch.key, ch.topic, ch.locale, ch.sched, now, now,
		)
		if err != nil {
			return fmt.Errorf("seed channel %s: %w", ch.key, err)
		}
	}

	return nil
}
