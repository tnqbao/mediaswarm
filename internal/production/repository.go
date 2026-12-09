package production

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

func (r *Repository) PersistArtifact(ctx context.Context, revisionID string, a provider.Artifact) error {
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO artifacts (id, revision_id, storage_key, sha256, mime, size, metadata_json, provenance, created_at) VALUES (?, ?, ?, ?, ?, ?, '{}', 'muse', ?)`,
		uuid.NewString(), revisionID, a.Path, a.SHA256, a.MIME, a.SizeBytes, time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("persist artifact: %w", err)
	}

	return nil
}
