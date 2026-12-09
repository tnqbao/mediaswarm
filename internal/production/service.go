package production

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type ContentBrief struct {
	ProposalRevisionID string   `json:"proposal_revision_id"`
	Title              string   `json:"title"`
	Caption            string   `json:"caption"`
	Locale             string   `json:"locale"`
	MediaType          provider.MediaType `json:"media_type"`
	Prompt             string   `json:"prompt"`
	SourceRefs         []string `json:"source_refs"`
	Disclosures        string   `json:"disclosures"`
}

type QualityReport struct {
	RevisionID string   `json:"revision_id"`
	Passed     bool     `json:"passed"`
	Issues     []string `json:"issues,omitempty"`
}

type Service struct {
	db        *sql.DB
	workflows *workflow.Service
	media     provider.MediaProvider
	dataDir   string
}

func NewService(db *sql.DB, workflows *workflow.Service, media provider.MediaProvider, dataDir string) *Service {
	return &Service{db: db, workflows: workflows, media: media, dataDir: dataDir}
}

func (s *Service) ProduceAndReview(ctx context.Context, workflowID string, brief ContentBrief) (workflow.Revision, QualityReport, error) {
	wf, err := s.workflows.GetWorkflow(ctx, workflowID)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	if wf.State != workflow.StateIdeaApproved {
		return workflow.Revision{}, QualityReport{}, fmt.Errorf("workflow must be IDEA_APPROVED before production, got %s", wf.State)
	}

	wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateCreating)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateProducing)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	job, err := s.media.Submit(ctx, provider.GenerationRequest{
		WorkflowID:      wf.ID,
		RevisionID:      brief.ProposalRevisionID,
		ClientRequestID: uuid.NewString(),
		Type:            brief.MediaType,
		Prompt:          brief.Prompt,
		Locale:          brief.Locale,
	})
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	dest := filepath.Join(s.dataDir, "artifacts", wf.ID, job.ProviderJobID+".bin")
	artifact, err := s.media.Download(ctx, job, dest)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	payload, err := json.Marshal(brief)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	rev, err := s.workflows.CreateRevision(ctx, wf.ID, "final", &brief.ProposalRevisionID, 2, string(payload))
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	if err := s.persistArtifact(ctx, rev.ID, artifact); err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateQCReview)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	report := runDeterministicQC(rev.ID, brief, artifact)
	nextState := workflow.StateFinalReviewPending
	if !report.Passed {
		nextState = workflow.StateBlocked
	}

	if _, err := s.workflows.Transition(ctx, wf.ID, wf.Version, nextState); err != nil {
		return workflow.Revision{}, report, err
	}

	return rev, report, nil
}

func (s *Service) persistArtifact(ctx context.Context, revisionID string, a provider.Artifact) error {
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO artifacts (id, revision_id, storage_key, sha256, mime, size, metadata_json, provenance, created_at) VALUES (?, ?, ?, ?, ?, ?, '{}', 'muse', ?)`,
		uuid.NewString(), revisionID, a.Path, a.SHA256, a.MIME, a.SizeBytes, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func runDeterministicQC(revisionID string, brief ContentBrief, artifact provider.Artifact) QualityReport {
	var issues []string

	if strings.TrimSpace(brief.Caption) == "" {
		issues = append(issues, "caption is required")
	}

	if strings.TrimSpace(brief.Locale) == "" {
		issues = append(issues, "locale is required")
	}

	if len(brief.SourceRefs) == 0 {
		issues = append(issues, "at least one source reference is required")
	}

	if artifact.SizeBytes <= 0 || artifact.SHA256 == "" {
		issues = append(issues, "valid media artifact with SHA-256 is required")
	}

	return QualityReport{
		RevisionID: revisionID,
		Passed:     len(issues) == 0,
		Issues:     issues,
	}
}
