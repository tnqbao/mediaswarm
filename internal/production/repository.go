package production

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type GenerationRecord struct {
	ID                 string
	ClientRequestID    string
	WorkflowID         string
	ProposalRevisionID string
	RevisionAttempt    int
	ProviderJobID      string
	MediaType          provider.MediaType
	Status             string
	MediaURL           string
	ArtifactPath       string
	ArtifactSHA256     string
	ArtifactMIME       string
	ArtifactSize       int64
}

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

func (r *Repository) CountFinalRevisions(ctx context.Context, workflowID string) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM content_revisions WHERE workflow_id = ? AND kind = 'final'`, workflowID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count final revisions: %w", err)
	}

	return count, nil
}

func (r *Repository) LatestArtifactPath(ctx context.Context, revisionID string) (string, error) {
	var path string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT storage_key FROM artifacts WHERE revision_id = ? ORDER BY created_at DESC LIMIT 1`,
		revisionID,
	).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("load latest artifact path: %w", err)
	}

	return path, nil
}

func (r *Repository) GetGenerationJob(ctx context.Context, clientRequestID string) (*GenerationRecord, error) {
	var rec GenerationRecord
	var mediaType string
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, client_request_id, workflow_id, proposal_revision_id, revision_attempt, provider_job_id, media_type, status, media_url, artifact_path, artifact_sha256, artifact_mime, artifact_size
		 FROM generation_jobs WHERE client_request_id = ?`,
		clientRequestID,
	).Scan(
		&rec.ID, &rec.ClientRequestID, &rec.WorkflowID, &rec.ProposalRevisionID,
		&rec.RevisionAttempt, &rec.ProviderJobID, &mediaType, &rec.Status,
		&rec.MediaURL, &rec.ArtifactPath, &rec.ArtifactSHA256, &rec.ArtifactMIME, &rec.ArtifactSize,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get generation job: %w", err)
	}

	rec.MediaType = provider.MediaType(mediaType)
	return &rec, nil
}

func (r *Repository) CreateGenerationIntent(ctx context.Context, rec GenerationRecord) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO generation_jobs (id, client_request_id, workflow_id, proposal_revision_id, revision_attempt, provider_job_id, media_type, status, media_url, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), rec.ClientRequestID, rec.WorkflowID, rec.ProposalRevisionID, rec.RevisionAttempt, rec.ProviderJobID, string(rec.MediaType), rec.Status, rec.MediaURL, now, now,
	)
	if err != nil {
		return fmt.Errorf("create generation intent: %w", err)
	}

	return nil
}

func (r *Repository) UpdateGenerationJob(ctx context.Context, clientRequestID, providerJobID, status, mediaURL string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE generation_jobs SET provider_job_id = ?, status = ?, media_url = ?, updated_at = ? WHERE client_request_id = ?`,
		providerJobID, status, mediaURL, now, clientRequestID,
	)
	if err != nil {
		return fmt.Errorf("update generation job: %w", err)
	}

	return nil
}

func (r *Repository) MarkGenerationDownloaded(ctx context.Context, clientRequestID string, a provider.Artifact) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE generation_jobs SET status = 'downloaded', artifact_path = ?, artifact_sha256 = ?, artifact_mime = ?, artifact_size = ?, updated_at = ? WHERE client_request_id = ?`,
		a.Path, a.SHA256, a.MIME, a.SizeBytes, now, clientRequestID,
	)
	if err != nil {
		return fmt.Errorf("mark generation downloaded: %w", err)
	}

	return nil
}
