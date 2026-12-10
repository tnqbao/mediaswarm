package research

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type Proposal struct {
	ChannelID         string   `json:"channel_id"`
	ContentMode       string   `json:"content_mode,omitempty"`
	Topic             string   `json:"topic"`
	Angle             string   `json:"angle"`
	Format            string   `json:"format"`
	Locale            string   `json:"locale"`
	SourceURLs        []string `json:"source_urls"`
	Rationale         string   `json:"rationale"`
	ProposedPublishAt string   `json:"proposed_publish_at"`
}

type Service struct {
	repo      *Repository
	workflows *workflow.Service
	provider  provider.ResearchProvider
}

func NewService(repo *Repository, workflows *workflow.Service, rp provider.ResearchProvider) *Service {
	return &Service{repo: repo, workflows: workflows, provider: rp}
}

func (s *Service) FetchSources(ctx context.Context, req provider.ResearchRequest) ([]provider.SourceRecord, error) {
	records, err := s.provider.Search(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("research search: %w", err)
	}

	return records, nil
}

func (s *Service) CreateProposal(ctx context.Context, workflowID string, records []provider.SourceRecord, proposal Proposal) (workflow.Revision, error) {
	wf, err := s.workflows.GetWorkflow(ctx, workflowID)
	if err != nil {
		return workflow.Revision{}, err
	}

	if wf.State != workflow.StateResearching {
		wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateResearching)
		if err != nil {
			return workflow.Revision{}, err
		}
	}

	for _, rec := range records {
		if err := s.repo.PersistWorkflowSource(ctx, workflowID, rec); err != nil {
			return workflow.Revision{}, err
		}
	}

	payload, err := json.Marshal(proposal)
	if err != nil {
		return workflow.Revision{}, fmt.Errorf("marshal proposal: %w", err)
	}

	rev, err := s.workflows.CreateRevision(ctx, wf.ID, "proposal", nil, string(payload))
	if err != nil {
		return workflow.Revision{}, err
	}

	if _, err := s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateIdeaReviewPending); err != nil {
		return workflow.Revision{}, err
	}

	return rev, nil
}

func (s *Service) Run(ctx context.Context, workflowID string, req provider.ResearchRequest, proposal Proposal) (workflow.Revision, error) {
	records, err := s.FetchSources(ctx, req)
	if err != nil {
		return workflow.Revision{}, err
	}

	for _, rec := range records {
		proposal.SourceURLs = append(proposal.SourceURLs, rec.CanonicalURL)
	}

	return s.CreateProposal(ctx, workflowID, records, proposal)
}
