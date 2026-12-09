package publishing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type Service struct {
	repo      *Repository
	workflows *workflow.Service
	fb        provider.PublishingProvider
}

func NewService(repo *Repository, workflows *workflow.Service, fb provider.PublishingProvider) *Service {
	return &Service{
		repo:      repo,
		workflows: workflows,
		fb:        fb,
	}
}

func (s *Service) ConnectPage(ctx context.Context, input ConnectPageInput) (PageConnection, error) {
	if strings.TrimSpace(input.ChannelID) == "" || strings.TrimSpace(input.ExternalPageID) == "" || strings.TrimSpace(input.AccessToken) == "" {
		return PageConnection{}, fmt.Errorf("channel_id, external_page_id, and access_token are required")
	}

	caps, err := s.fb.VerifyConnection(ctx, provider.Channel{
		ID:             input.ChannelID,
		ExternalPageID: input.ExternalPageID,
		AccessToken:    input.AccessToken,
	})
	if err != nil {
		return PageConnection{}, fmt.Errorf("verify Facebook Page connection: %w", err)
	}

	return s.repo.UpsertPageConnection(ctx, input.ChannelID, input.ExternalPageID, input.AccessToken, caps)
}

func (s *Service) ListPages(ctx context.Context) ([]PageConnection, error) {
	return s.repo.ListPages(ctx)
}

func (s *Service) PublishApproved(ctx context.Context, input PublishInput) (Publication, error) {
	wf, err := s.workflows.GetWorkflow(ctx, input.WorkflowID)
	if err != nil {
		return Publication{}, err
	}

	if wf.State != workflow.StateFinalApproved && wf.State != workflow.StateScheduled {
		return Publication{}, fmt.Errorf("workflow must be FINAL_APPROVED or SCHEDULED before publishing, got %s", wf.State)
	}

	ch, err := s.repo.GetProviderChannel(ctx, wf.ChannelID)
	if err != nil {
		return Publication{}, err
	}

	if wf.State == workflow.StateFinalApproved {
		wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateScheduled)
		if err != nil {
			return Publication{}, err
		}
	}

	wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StatePublishing)
	if err != nil {
		return Publication{}, err
	}

	phase := "photo"
	if input.IsReel {
		phase = "reel"
	}

	pub, attemptID, err := s.repo.CreatePublicationAndAttempt(ctx, wf.ID, input.RevisionID, wf.ChannelID, phase)
	if err != nil {
		return Publication{}, err
	}

	receipt, pubErr := s.fb.Publish(ctx, provider.PublicationRequest{
		Channel:   ch,
		AttemptID: attemptID,
		Caption:   input.Caption,
		MediaPath: input.MediaPath,
		IsReel:    input.IsReel,
	})
	if pubErr != nil {
		return s.handlePublishError(ctx, wf, pub, attemptID, pubErr)
	}

	finalState := receipt.Status
	if finalState == "" {
		finalState = "published"
	}

	if err := s.repo.UpdatePublicationResult(ctx, pub.ID, attemptID, finalState, receipt.RemoteID, receipt.Permalink, finalState); err != nil {
		return Publication{}, err
	}

	if finalState == "published" {
		if _, err := s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StatePublished); err != nil {
			return Publication{}, err
		}
	}

	pub.State = finalState
	pub.RemoteID = receipt.RemoteID
	pub.Permalink = receipt.Permalink
	return pub, nil
}

func (s *Service) ReconcilePublication(ctx context.Context, publicationID string) (Publication, error) {
	pub, err := s.repo.GetPublication(ctx, publicationID)
	if err != nil {
		return Publication{}, err
	}

	if pub.RemoteID == "" {
		return pub, fmt.Errorf("publication %s has no remote_id to reconcile", pub.ID)
	}

	ch, err := s.repo.GetProviderChannel(ctx, pub.ChannelID)
	if err != nil {
		return Publication{}, err
	}

	receipt, err := s.fb.Reconcile(ctx, ch, pub.RemoteID)
	if err != nil {
		return Publication{}, err
	}

	if err := s.repo.UpdatePublicationResult(ctx, pub.ID, "", receipt.Status, receipt.RemoteID, receipt.Permalink, receipt.Status); err != nil {
		return Publication{}, err
	}

	if receipt.Status == "published" {
		wf, wfErr := s.workflows.GetWorkflow(ctx, pub.WorkflowID)
		if wfErr == nil && (wf.State == workflow.StatePublishing || wf.State == workflow.StatePublishUnknown) {
			_, _ = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StatePublished)
		}
	}

	pub.State = receipt.Status
	pub.Permalink = receipt.Permalink
	return pub, nil
}

func (s *Service) CollectInsights(ctx context.Context, publicationID string) ([]InsightRecord, error) {
	pub, err := s.repo.GetPublication(ctx, publicationID)
	if err != nil {
		return nil, err
	}

	if pub.RemoteID == "" {
		return nil, fmt.Errorf("publication %s has no remote_id for insights", pub.ID)
	}

	ch, err := s.repo.GetProviderChannel(ctx, pub.ChannelID)
	if err != nil {
		return nil, err
	}

	snap, err := s.fb.Insights(ctx, provider.InsightsRequest{
		Channel:  ch,
		RemoteID: pub.RemoteID,
		Period:   "lifetime",
	})
	if err != nil {
		return nil, err
	}

	return s.repo.SaveInsights(ctx, pub.ID, pub.ChannelID, snap)
}

func (s *Service) handlePublishError(ctx context.Context, wf workflow.Workflow, pub Publication, attemptID string, pubErr error) (Publication, error) {
	var pErr *provider.ProviderError
	if errors.As(pubErr, &pErr) && pErr.Class == provider.ErrOutcomeUnknown {
		_ = s.repo.UpdatePublicationResult(ctx, pub.ID, attemptID, "unknown", "", "", "unknown")
		_, _ = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StatePublishUnknown)
		return Publication{}, pubErr
	}

	_ = s.repo.UpdatePublicationResult(ctx, pub.ID, attemptID, "failed", "", "", "failed")
	_, _ = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateRetryWait)
	return Publication{}, pubErr
}
