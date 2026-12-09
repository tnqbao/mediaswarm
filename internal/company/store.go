package company

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

type Company struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
	Status   string `json:"status"`
}

type Channel struct {
	ID          string `json:"id"`
	CompanyID   string `json:"company_id"`
	Key         string `json:"key"`
	Topic       string `json:"topic"`
	DailyTarget int    `json:"daily_target"`
	Enabled     bool   `json:"enabled"`
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) EnsureSeeded(ctx context.Context) error {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM companies`).Scan(&count); err != nil {
		return err
	}

	if count > 0 {
		return nil
	}

	now := time.Now().UTC().Format(time.RFC3339)
	compID := uuid.NewString()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO companies (id, name, timezone, settings, status, created_at, updated_at) VALUES (?, 'MediaSwarm', 'UTC', '{}', 'paused', ?, ?)`,
		compID, now, now,
	)
	if err != nil {
		return err
	}

	if err := seedDepartments(ctx, tx, compID); err != nil {
		return err
	}

	if err := seedChannels(ctx, tx, compID, now); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Store) GetCompany(ctx context.Context) (Company, error) {
	var c Company
	err := s.db.QueryRowContext(ctx, `SELECT id, name, timezone, status FROM companies LIMIT 1`).
		Scan(&c.ID, &c.Name, &c.Timezone, &c.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return Company{}, sql.ErrNoRows
	}

	return c, err
}

func (s *Store) SetStatus(ctx context.Context, status string) (Company, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `UPDATE companies SET status = ?, updated_at = ?`, status, now); err != nil {
		return Company{}, err
	}

	return s.GetCompany(ctx)
}

func (s *Store) ListChannels(ctx context.Context) ([]Channel, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, company_id, key, topic, daily_target, enabled FROM channels ORDER BY key ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Channel
	for rows.Next() {
		var ch Channel
		var enabled int
		if err := rows.Scan(&ch.ID, &ch.CompanyID, &ch.Key, &ch.Topic, &ch.DailyTarget, &enabled); err != nil {
			return nil, err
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
			return err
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
			return err
		}
	}

	return nil
}
