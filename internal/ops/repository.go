package ops

import (
	"context"
	"database/sql"
	"fmt"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) CountFacebookConnections(ctx context.Context) (total int, verified int, err error) {
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM channel_connections WHERE platform = 'facebook'`).Scan(&total); err != nil {
		return 0, 0, fmt.Errorf("count facebook connections: %w", err)
	}

	if err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(1) FROM channel_connections WHERE platform = 'facebook' AND capability_snapshot LIKE '%"can_publish_photo":true%'`,
	).Scan(&verified); err != nil {
		return 0, 0, fmt.Errorf("count verified facebook connections: %w", err)
	}

	return total, verified, nil
}

func (r *Repository) WorkflowCounts(ctx context.Context) (map[string]int, error) {
	return r.queryGroupCounts(ctx, `SELECT state, COUNT(1) FROM workflows GROUP BY state`)
}

func (r *Repository) TaskCounts(ctx context.Context) (map[string]int, error) {
	return r.queryGroupCounts(ctx, `SELECT status, COUNT(1) FROM tasks GROUP BY status`)
}

func (r *Repository) RecentPublications(ctx context.Context, limit int) ([]PublicationSummary, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, workflow_id, channel_id, state FROM publications ORDER BY rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent publications: %w", err)
	}
	defer rows.Close()

	var out []PublicationSummary
	for rows.Next() {
		var p PublicationSummary
		if err := rows.Scan(&p.ID, &p.WorkflowID, &p.ChannelID, &p.State); err != nil {
			return nil, fmt.Errorf("scan publication summary: %w", err)
		}
		out = append(out, p)
	}

	return out, rows.Err()
}

func (r *Repository) RecentEvents(ctx context.Context, limit int) ([]EventSummary, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT sequence, aggregate_type, aggregate_id, event_type, created_at FROM events ORDER BY sequence DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent events: %w", err)
	}
	defer rows.Close()

	var out []EventSummary
	for rows.Next() {
		var ev EventSummary
		if err := rows.Scan(&ev.Sequence, &ev.AggregateType, &ev.AggregateID, &ev.EventType, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan event summary: %w", err)
		}
		out = append(out, ev)
	}

	return out, rows.Err()
}

func (r *Repository) queryGroupCounts(ctx context.Context, query string) (map[string]int, error) {
	counts := make(map[string]int)
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query group counts: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return nil, fmt.Errorf("scan group count: %w", err)
		}
		counts[key] = n
	}

	return counts, rows.Err()
}
