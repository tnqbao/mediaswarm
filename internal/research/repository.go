package research

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) PersistWorkflowSource(ctx context.Context, workflowID string, rec provider.SourceRecord) error {
	sourceID := uuid.NewString()
	observedAt := rec.ObservedAt.UTC().Format(time.RFC3339)

	_, err := r.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO sources (id, canonical_url, publisher, observed_at, metadata_json) VALUES (?, ?, ?, ?, '{}')`,
		sourceID, rec.CanonicalURL, rec.Publisher, observedAt,
	)
	if err != nil {
		return fmt.Errorf("insert source: %w", err)
	}

	var existingID string
	if err := r.db.QueryRowContext(ctx, `SELECT id FROM sources WHERE canonical_url = ?`, rec.CanonicalURL).Scan(&existingID); err != nil {
		return fmt.Errorf("lookup source id: %w", err)
	}

	_, err = r.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO workflow_sources (workflow_id, source_id, purpose) VALUES (?, ?, 'research')`,
		workflowID, existingID,
	)
	if err != nil {
		return fmt.Errorf("link workflow source: %w", err)
	}

	return nil
}
