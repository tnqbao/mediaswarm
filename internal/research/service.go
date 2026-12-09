package research

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type Proposal struct {
	ChannelID         string   `json:"channel_id"`
	Topic             string   `json:"topic"`
	Angle             string   `json:"angle"`
	Format            string   `json:"format"`
	Locale            string   `json:"locale"`
	SourceURLs        []string `json:"source_urls"`
	Rationale         string   `json:"rationale"`
	ProposedPublishAt string   `json:"proposed_publish_at"`
}

type Service struct {
	db        *sql.DB
	workflows *workflow.Service
	provider  provider.ResearchProvider
}

func NewService(db *sql.DB, workflows *workflow.Service, rp provider.ResearchProvider) *Service {
	return &Service{db: db, workflows: workflows, provider: rp}
}

func (s *Service) Run(ctx context.Context, workflowID string, req provider.ResearchRequest, proposal Proposal) (workflow.Revision, error) {
	wf, err := s.workflows.GetWorkflow(ctx, workflowID)
	if err != nil {
		return workflow.Revision{}, err
	}

	wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateResearching)
	if err != nil {
		return workflow.Revision{}, err
	}

	records, err := s.provider.Search(ctx, req)
	if err != nil {
		return workflow.Revision{}, err
	}

	for _, rec := range records {
		if err := s.persistSource(ctx, workflowID, rec); err != nil {
			return workflow.Revision{}, err
		}

		proposal.SourceURLs = append(proposal.SourceURLs, rec.CanonicalURL)
	}

	payload, err := json.Marshal(proposal)
	if err != nil {
		return workflow.Revision{}, err
	}

	rev, err := s.workflows.CreateRevision(ctx, wf.ID, "proposal", nil, 1, string(payload))
	if err != nil {
		return workflow.Revision{}, err
	}

	if _, err := s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateIdeaReviewPending); err != nil {
		return workflow.Revision{}, err
	}

	return rev, nil
}

func (s *Service) persistSource(ctx context.Context, workflowID string, rec provider.SourceRecord) error {
	sourceID := uuid.NewString()
	observedAt := rec.ObservedAt.UTC().Format(time.RFC3339)

	_, err := s.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO sources (id, canonical_url, publisher, observed_at, metadata_json) VALUES (?, ?, ?, ?, '{}')`,
		sourceID, rec.CanonicalURL, rec.Publisher, observedAt,
	)
	if err != nil {
		return err
	}

	var existingID string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM sources WHERE canonical_url = ?`, rec.CanonicalURL).Scan(&existingID); err != nil {
		return err
	}

	_, err = s.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO workflow_sources (workflow_id, source_id, purpose) VALUES (?, ?, 'research')`,
		workflowID, existingID,
	)
	return err
}
