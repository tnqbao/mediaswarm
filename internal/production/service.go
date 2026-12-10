package production

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/media/ffmpeg"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type ContentBrief struct {
	ProposalRevisionID string             `json:"proposal_revision_id"`
	RevisionAttempt    int                `json:"revision_attempt,omitempty"`
	ContentMode        string             `json:"content_mode,omitempty"`
	ExternalPageID     string             `json:"external_page_id,omitempty"`
	ArtifactSHA256     string             `json:"artifact_sha256,omitempty"`
	ScheduleAt         string             `json:"schedule_at,omitempty"`
	Title              string             `json:"title"`
	Caption            string             `json:"caption"`
	Locale             string             `json:"locale"`
	MediaType          provider.MediaType `json:"media_type"`
	MediaOrigin        string             `json:"media_origin,omitempty"`
	SourceImageURL     string             `json:"source_image_url,omitempty"`
	ReferencePath      string             `json:"reference_path,omitempty"`
	ReuseArtifactPath  string             `json:"-"`
	AspectRatio        string             `json:"aspect_ratio,omitempty"`
	Prompt             string             `json:"prompt"`
	SourceRefs         []string           `json:"source_refs"`
	Disclosures        string             `json:"disclosures"`
}

type QualityReport struct {
	RevisionID string   `json:"revision_id"`
	Passed     bool     `json:"passed"`
	Issues     []string `json:"issues,omitempty"`
}

type Service struct {
	repo         *Repository
	workflows    *workflow.Service
	media        provider.MediaProvider
	processor    *ffmpeg.Processor
	dataDir      string
	pollInterval time.Duration
	pollTimeout  time.Duration
	sourceHTTP   *http.Client
}

func NewService(repo *Repository, workflows *workflow.Service, media provider.MediaProvider, processor *ffmpeg.Processor, dataDir string) *Service {
	return &Service{
		repo:         repo,
		workflows:    workflows,
		media:        media,
		processor:    processor,
		dataDir:      dataDir,
		pollInterval: 2 * time.Second,
		pollTimeout:  10 * time.Minute,
	}
}

func (s *Service) WithPolling(interval, timeout time.Duration) *Service {
	if interval > 0 {
		s.pollInterval = interval
	}

	if timeout > 0 {
		s.pollTimeout = timeout
	}

	return s
}

func (s *Service) WithSourceHTTPClient(client *http.Client) *Service {
	s.sourceHTTP = client
	return s
}

func (s *Service) LatestArtifactPath(ctx context.Context, revisionID string) (string, error) {
	return s.repo.LatestArtifactPath(ctx, revisionID)
}

func (s *Service) ProduceAndReview(ctx context.Context, workflowID string, brief ContentBrief) (workflow.Revision, QualityReport, error) {
	wf, err := s.workflows.GetWorkflow(ctx, workflowID)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	switch wf.State {
	case workflow.StateIdeaApproved:
		wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateCreating)
		if err != nil {
			return workflow.Revision{}, QualityReport{}, err
		}
		wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateProducing)
		if err != nil {
			return workflow.Revision{}, QualityReport{}, err
		}
	case workflow.StateCreating:
		wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateProducing)
		if err != nil {
			return workflow.Revision{}, QualityReport{}, err
		}
	case workflow.StateProducing:
		// Resuming an interrupted production attempt.
	default:
		return workflow.Revision{}, QualityReport{}, fmt.Errorf("workflow must be IDEA_APPROVED, CREATING, or PRODUCING before production, got %s", wf.State)
	}

	revAttempt := brief.RevisionAttempt
	if revAttempt <= 0 {
		finalCount, countErr := s.repo.CountFinalRevisions(ctx, wf.ID)
		if countErr != nil {
			return workflow.Revision{}, QualityReport{}, countErr
		}
		revAttempt = finalCount + 1
	}

	var artifact provider.Artifact
	mediaResolved := false

	if strings.TrimSpace(brief.ReuseArtifactPath) != "" {
		if reused, rErr := s.copyReusableArtifact(wf.ID, revAttempt, brief.ReuseArtifactPath); rErr == nil {
			artifact = reused
			if brief.MediaOrigin == "" {
				brief.MediaOrigin = "reused_existing"
			}
			mediaResolved = true
		}
	}

	if !mediaResolved && brief.ContentMode != "creative" && brief.MediaType == provider.MediaImage && len(brief.SourceRefs) > 0 && revAttempt == 1 {
		if srcArt, srcImgURL, srcErr := s.fetchSourceImage(ctx, wf.ID, revAttempt, brief.SourceRefs); srcErr == nil {
			artifact = srcArt
			brief.MediaOrigin = "source_image"
			brief.SourceImageURL = srcImgURL
			mediaResolved = true
		}
	}

	if !mediaResolved {
		stableReqID := fmt.Sprintf("gen:%s:%s:rev%d:%s", wf.ID, brief.ProposalRevisionID, revAttempt, brief.MediaType)
		artifact, err = s.executeOrResumeGeneration(ctx, wf.ID, brief, revAttempt, stableReqID)
		if err != nil {
			return workflow.Revision{}, QualityReport{}, err
		}
		brief.MediaOrigin = "muse"
	}

	brief.ArtifactSHA256 = artifact.SHA256
	payload, err := json.Marshal(brief)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, fmt.Errorf("marshal brief: %w", err)
	}

	rev, err := s.workflows.CreateRevision(ctx, wf.ID, "final", &brief.ProposalRevisionID, string(payload))
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	if err := s.repo.PersistArtifact(ctx, rev.ID, artifact); err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	wf, err = s.workflows.Transition(ctx, wf.ID, wf.Version, workflow.StateQCReview)
	if err != nil {
		return workflow.Revision{}, QualityReport{}, err
	}

	report := s.runDeterministicQC(ctx, rev.ID, brief, artifact)
	nextState := workflow.StateFinalReviewPending
	if !report.Passed {
		nextState = workflow.StateBlocked
	}

	if _, err := s.workflows.Transition(ctx, wf.ID, wf.Version, nextState); err != nil {
		return workflow.Revision{}, report, err
	}

	return rev, report, nil
}

func (s *Service) copyReusableArtifact(workflowID string, revAttempt int, srcPath string) (provider.Artifact, error) {
	data, err := os.ReadFile(strings.TrimSpace(srcPath))
	if err != nil {
		return provider.Artifact{}, fmt.Errorf("read reusable artifact: %w", err)
	}
	if len(data) == 0 {
		return provider.Artifact{}, fmt.Errorf("reusable artifact is empty")
	}

	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])

	ext := strings.ToLower(filepath.Ext(srcPath))
	mimeType := "image/png"
	switch ext {
	case ".jpg", ".jpeg":
		mimeType = "image/jpeg"
	case ".mp4":
		mimeType = "video/mp4"
	case ".png":
		mimeType = "image/png"
	default:
		if ext == "" {
			ext = ".png"
		}
	}

	dir := filepath.Join(s.dataDir, "artifacts", filepath.Base(workflowID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return provider.Artifact{}, fmt.Errorf("create artifact dir: %w", err)
	}

	outPath := filepath.Join(dir, fmt.Sprintf("reused_rev%d_%s%s", revAttempt, hashHex[:8], ext))
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return provider.Artifact{}, fmt.Errorf("write reused artifact: %w", err)
	}

	return provider.Artifact{
		Path:      outPath,
		SHA256:    hashHex,
		MIME:      mimeType,
		SizeBytes: int64(len(data)),
	}, nil
}

func (s *Service) executeOrResumeGeneration(ctx context.Context, workflowID string, brief ContentBrief, revAttempt int, stableReqID string) (provider.Artifact, error) {
	existing, err := s.repo.GetGenerationJob(ctx, stableReqID)
	if err != nil {
		return provider.Artifact{}, err
	}

	if existing != nil {
		if existing.Status == "downloaded" && existing.ArtifactPath != "" && existing.ArtifactSHA256 != "" {
			if actualHash, hashErr := hashArtifactFile(existing.ArtifactPath); hashErr == nil && actualHash == existing.ArtifactSHA256 {
				return provider.Artifact{
					Path:      existing.ArtifactPath,
					SHA256:    existing.ArtifactSHA256,
					MIME:      existing.ArtifactMIME,
					SizeBytes: existing.ArtifactSize,
				}, nil
			}
		}

		if existing.Status == "unknown" || existing.Status == "submitting" {
			return provider.Artifact{}, provider.NewError("muse", provider.ErrOutcomeUnknown, "previous generation attempt outcome is unknown; manual reconciliation required", nil)
		}

		if existing.ProviderJobID != "" && existing.Status != "failed" {
			job := provider.GenerationJob{
				ProviderJobID: existing.ProviderJobID,
				Status:        existing.Status,
				MediaURL:      existing.MediaURL,
			}
			return s.finishGenerationJob(ctx, workflowID, stableReqID, job)
		}
	}

	if existing == nil {
		if err := s.repo.CreateGenerationIntent(ctx, GenerationRecord{
			ClientRequestID:    stableReqID,
			WorkflowID:         workflowID,
			ProposalRevisionID: brief.ProposalRevisionID,
			RevisionAttempt:    revAttempt,
			MediaType:          brief.MediaType,
			Status:             "submitting",
		}); err != nil {
			return provider.Artifact{}, err
		}
	}

	job, err := s.media.Submit(ctx, provider.GenerationRequest{
		WorkflowID:      workflowID,
		RevisionID:      brief.ProposalRevisionID,
		ClientRequestID: stableReqID,
		Type:            brief.MediaType,
		Prompt:          brief.Prompt,
		ReferencePath:   brief.ReferencePath,
		AspectRatio:     brief.AspectRatio,
		Locale:          brief.Locale,
	})
	if err != nil {
		var pErr *provider.ProviderError
		if errors.As(err, &pErr) && pErr.Class == provider.ErrOutcomeUnknown {
			_ = s.repo.UpdateGenerationJob(ctx, stableReqID, "", "unknown", "")
			return provider.Artifact{}, err
		}
		_ = s.repo.UpdateGenerationJob(ctx, stableReqID, "", "failed", "")
		return provider.Artifact{}, err
	}

	status := job.Status
	if status == "" {
		status = "submitted"
	}
	if err := s.repo.UpdateGenerationJob(ctx, stableReqID, job.ProviderJobID, status, job.MediaURL); err != nil {
		return provider.Artifact{}, err
	}

	return s.finishGenerationJob(ctx, workflowID, stableReqID, job)
}

func (s *Service) finishGenerationJob(ctx context.Context, workflowID, stableReqID string, job provider.GenerationJob) (provider.Artifact, error) {
	job, err := s.awaitCompletion(ctx, job)
	if err != nil {
		return provider.Artifact{}, err
	}

	if err := s.repo.UpdateGenerationJob(ctx, stableReqID, job.ProviderJobID, "completed", job.MediaURL); err != nil {
		return provider.Artifact{}, err
	}

	dest, err := safeArtifactPath(s.dataDir, workflowID, job.ProviderJobID)
	if err != nil {
		return provider.Artifact{}, err
	}

	artifact, err := s.media.Download(ctx, job, dest)
	if err != nil {
		return provider.Artifact{}, err
	}

	if err := s.repo.MarkGenerationDownloaded(ctx, stableReqID, artifact); err != nil {
		return provider.Artifact{}, err
	}

	return artifact, nil
}

func hashArtifactFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Service) runDeterministicQC(ctx context.Context, revisionID string, brief ContentBrief, artifact provider.Artifact) QualityReport {
	var issues []string

	if strings.TrimSpace(brief.Caption) == "" {
		issues = append(issues, "caption is required")
	}

	if strings.TrimSpace(brief.Locale) == "" {
		issues = append(issues, "locale is required")
	}

	if brief.ContentMode != "creative" && len(brief.SourceRefs) == 0 {
		issues = append(issues, "at least one source reference is required")
	}

	if artifact.SizeBytes <= 0 || artifact.SHA256 == "" {
		issues = append(issues, "valid media artifact with SHA-256 is required")
	}

	if err := s.validateMediaContent(ctx, brief.MediaType, artifact.Path); err != nil {
		issues = append(issues, err.Error())
	}

	return QualityReport{
		RevisionID: revisionID,
		Passed:     len(issues) == 0,
		Issues:     issues,
	}
}

func (s *Service) validateMediaContent(ctx context.Context, mediaType provider.MediaType, path string) error {
	if mediaType == provider.MediaImage {
		return s.validateImageContent(ctx, path)
	}

	if s.processor == nil {
		return fmt.Errorf("ffprobe processor is required for video QC")
	}

	info, err := s.processor.Probe(ctx, path)
	if err != nil || info.Width <= 0 || info.Height <= 0 || info.VideoCodec == "" {
		return fmt.Errorf("artifact is not a valid decodable video")
	}

	return nil
}

func (s *Service) validateImageContent(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open image artifact: %w", err)
	}

	cfg, _, decodeErr := image.DecodeConfig(f)
	_ = f.Close()
	if decodeErr == nil && cfg.Width > 0 && cfg.Height > 0 {
		return nil
	}

	// Fallback to ffprobe for image formats outside Go stdlib (e.g., WebP returned by Muse).
	if s.processor != nil {
		info, probeErr := s.processor.Probe(ctx, path)
		if probeErr == nil && info.Width > 0 && info.Height > 0 {
			return nil
		}
	}

	return fmt.Errorf("artifact is not a valid decodable image")
}

func (s *Service) awaitCompletion(ctx context.Context, job provider.GenerationJob) (provider.GenerationJob, error) {
	if job.Status == "completed" {
		return job, nil
	}

	interval := s.pollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}

	timeout := s.pollTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return provider.GenerationJob{}, ctx.Err()
		case <-time.After(interval):
		}

		updated, err := s.media.Status(ctx, job.ProviderJobID)
		if err != nil {
			return provider.GenerationJob{}, err
		}

		if updated.Status == "completed" {
			return updated, nil
		}

		if updated.Status == "failed" || updated.Status == "cancelled" {
			return provider.GenerationJob{}, fmt.Errorf("media generation %s: %s", updated.Status, updated.Error)
		}
	}

	return provider.GenerationJob{}, fmt.Errorf("media generation job %s did not complete within %s", job.ProviderJobID, timeout)
}

func safeArtifactPath(dataDir, workflowID, providerJobID string) (string, error) {
	if providerJobID == "" || strings.ContainsAny(providerJobID, "/\\") || strings.Contains(providerJobID, "..") {
		return "", fmt.Errorf("unsafe provider job ID %q", providerJobID)
	}

	dest := filepath.Join(dataDir, "artifacts", workflowID, providerJobID+".bin")
	return ffmpeg.SafePath(dataDir, dest)
}
