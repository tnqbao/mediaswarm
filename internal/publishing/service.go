package publishing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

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

func (s *Service) GetPageByChannel(ctx context.Context, channelID string) (PageConnection, error) {
	return s.repo.GetPageByChannel(ctx, channelID)
}

func (s *Service) PublishApproved(ctx context.Context, input PublishInput) (Publication, error) {
	wf, err := s.workflows.GetWorkflow(ctx, input.WorkflowID)
	if err != nil {
		return Publication{}, err
	}

	if wf.State != workflow.StateFinalApproved && wf.State != workflow.StateScheduled {
		return Publication{}, fmt.Errorf("workflow must be FINAL_APPROVED or SCHEDULED before publishing, got %s", wf.State)
	}

	if err := s.repo.CheckPublishAllowed(ctx, wf.ChannelID); err != nil {
		return Publication{}, err
	}

	if wf.NextActionAt != nil && strings.TrimSpace(*wf.NextActionAt) != "" {
		schedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(*wf.NextActionAt))
		if err != nil {
			return Publication{}, fmt.Errorf("%w: malformed workflow schedule timestamp", ErrIncompleteManifest)
		}
		now := time.Now().UTC()
		if schedAt.After(now) {
			return Publication{}, ErrScheduledInFuture
		}
		if now.Sub(schedAt) > 2*time.Hour {
			return Publication{}, ErrScheduleExpired
		}
	}

	approved, err := s.repo.LoadGate2Approved(ctx, wf.ID, input.RevisionID)
	if err != nil {
		return Publication{}, err
	}

	ch, err := s.repo.GetProviderChannel(ctx, wf.ChannelID)
	if err != nil {
		return Publication{}, err
	}

	if input.ExternalPageID != "" && input.ExternalPageID != ch.ExternalPageID {
		return Publication{}, ErrWrongPage
	}

	caption, mediaPath, err := verifyApprovedPayloadAndArtifact(approved, ch.ExternalPageID, input.IsReel)
	if err != nil {
		return Publication{}, err
	}

	phase := "photo"
	if input.IsReel {
		phase = "reel"
	}

	pub, attemptID, wf, err := s.repo.BeginPublicationAtomic(ctx, wf, approved.RevisionID, wf.ChannelID, phase)
	if err != nil {
		return Publication{}, err
	}

	receipt, pubErr := s.fb.Publish(ctx, provider.PublicationRequest{
		Channel:   ch,
		AttemptID: attemptID,
		Caption:   caption,
		MediaPath: mediaPath,
		IsReel:    input.IsReel,
	})
	if pubErr != nil {
		return s.handlePublishError(ctx, wf, pub, attemptID, pubErr)
	}

	finalState := receipt.Status
	if finalState == "" {
		finalState = "published"
	}

	if err := s.repo.CompletePublicationAtomic(ctx, wf, pub.ID, attemptID, finalState, receipt.RemoteID, receipt.Permalink, finalState); err != nil {
		return Publication{}, err
	}

	pub.State = finalState
	pub.RemoteID = receipt.RemoteID
	pub.Permalink = receipt.Permalink
	return pub, nil
}

func (s *Service) ReconcileByWorkflow(ctx context.Context, workflowID string) (Publication, error) {
	pub, err := s.repo.GetPublicationByWorkflow(ctx, workflowID)
	if err != nil {
		return Publication{}, err
	}

	return s.ReconcilePublication(ctx, pub.ID)
}

func (s *Service) MarkPublicationUnknownByWorkflow(ctx context.Context, workflowID string) error {
	pub, err := s.repo.GetPublicationByWorkflow(ctx, workflowID)
	if err != nil {
		return err
	}

	wf, err := s.workflows.GetWorkflow(ctx, workflowID)
	if err != nil {
		return err
	}

	return s.repo.CompletePublicationAtomic(ctx, wf, pub.ID, "", "unknown", pub.RemoteID, pub.Permalink, "unknown")
}

func (s *Service) CollectInsightsByWorkflow(ctx context.Context, workflowID string) ([]InsightRecord, error) {
	pub, err := s.repo.GetPublicationByWorkflow(ctx, workflowID)
	if err != nil {
		return nil, err
	}

	return s.CollectInsights(ctx, pub.ID)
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

	if approved, appErr := s.repo.LoadGate2Approved(ctx, pub.WorkflowID, pub.FinalRevisionID); appErr == nil {
		var manifest struct {
			ExternalPageID string `json:"external_page_id"`
		}
		if json.Unmarshal([]byte(approved.PayloadJSON), &manifest) == nil && manifest.ExternalPageID != "" && manifest.ExternalPageID != ch.ExternalPageID {
			return Publication{}, ErrWrongPage
		}
	}

	receipt, err := s.fb.Reconcile(ctx, ch, pub.RemoteID)
	if err != nil {
		return Publication{}, err
	}

	wf, err := s.workflows.GetWorkflow(ctx, pub.WorkflowID)
	if err != nil {
		return Publication{}, err
	}

	status := receipt.Status
	if status == "" {
		status = "processing"
	}

	if err := s.repo.CompletePublicationAtomic(ctx, wf, pub.ID, "", status, receipt.RemoteID, receipt.Permalink, status); err != nil {
		return Publication{}, err
	}

	pub.State = status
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

func verifyApprovedPayloadAndArtifact(approved ApprovedRevision, channelExternalPageID string, isReel bool) (string, string, error) {
	sum := sha256.Sum256([]byte(approved.PayloadJSON))
	if hex.EncodeToString(sum[:]) != approved.Digest {
		return "", "", ErrApprovalMismatch
	}

	var payload struct {
		Caption        string             `json:"caption"`
		MediaType      provider.MediaType `json:"media_type"`
		ExternalPageID string             `json:"external_page_id"`
		ArtifactSHA256 string             `json:"artifact_sha256"`
		ScheduleAt     string             `json:"schedule_at"`
	}
	if err := json.Unmarshal([]byte(approved.PayloadJSON), &payload); err != nil {
		return "", "", fmt.Errorf("parse approved revision payload: %w", err)
	}

	if strings.TrimSpace(payload.ExternalPageID) == "" || strings.TrimSpace(payload.ArtifactSHA256) == "" || strings.TrimSpace(string(payload.MediaType)) == "" {
		return "", "", ErrIncompleteManifest
	}

	if payload.ExternalPageID != channelExternalPageID {
		return "", "", ErrWrongPage
	}

	if payload.ArtifactSHA256 != approved.ArtifactSHA256 {
		return "", "", ErrArtifactTampered
	}

	if strings.TrimSpace(payload.ScheduleAt) != "" {
		schedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(payload.ScheduleAt))
		if err != nil {
			return "", "", fmt.Errorf("%w: invalid schedule_at timestamp", ErrIncompleteManifest)
		}
		if schedAt.After(time.Now().UTC()) {
			return "", "", ErrScheduledInFuture
		}
	}

	if payload.MediaType == provider.MediaImage && isReel {
		return "", "", ErrApprovalMismatch
	}

	if (payload.MediaType == provider.MediaTextToVideo || payload.MediaType == provider.MediaImageToVideo) && !isReel {
		return "", "", ErrApprovalMismatch
	}

	if strings.TrimSpace(payload.Caption) == "" {
		return "", "", ErrCaptionMismatch
	}

	if strings.TrimSpace(approved.ArtifactPath) == "" || strings.TrimSpace(approved.ArtifactSHA256) == "" {
		return "", "", ErrArtifactTampered
	}

	actualHash, err := hashFileSHA256(approved.ArtifactPath)
	if err != nil || actualHash != approved.ArtifactSHA256 {
		return "", "", ErrArtifactTampered
	}

	return payload.Caption, approved.ArtifactPath, nil
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Service) handlePublishError(ctx context.Context, wf workflow.Workflow, pub Publication, attemptID string, pubErr error) (Publication, error) {
	var pErr *provider.ProviderError
	if errors.As(pubErr, &pErr) && pErr.Class == provider.ErrOutcomeUnknown {
		_ = s.repo.CompletePublicationAtomic(ctx, wf, pub.ID, attemptID, "unknown", pub.RemoteID, pub.Permalink, "unknown")
		return Publication{}, pubErr
	}

	_ = s.repo.CompletePublicationAtomic(ctx, wf, pub.ID, attemptID, "failed", pub.RemoteID, pub.Permalink, "failed")
	return Publication{}, pubErr
}
