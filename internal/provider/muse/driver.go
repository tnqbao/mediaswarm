// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/media/ffmpeg"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	stagedScheme     = "staged://"
	imageExecTimeout = 4 * time.Minute
	videoExecTimeout = 10 * time.Minute
	pageReadyTimeout = 45 * time.Second
)

type BrowserDriverConfig struct {
	DataDir     string
	ChromeBin   string
	SiteURL     string
	CDPPort     int
	Concurrency int
	NoSandbox   bool
}

type BrowserDriver struct {
	pool       *AccountPool
	validator  *SessionValidator
	chromium   *ChromiumRunner
	logger     *slog.Logger
	siteURL    string
	jobsDir    string
	stagingDir string
	sem        chan struct{}
	baseCtx    context.Context
	cancelBg   context.CancelFunc

	mu          sync.RWMutex
	jobs        map[string]persistedMuseJob
	byClientReq map[string]string
}

func NewBrowserDriver(cfg BrowserDriverConfig, pool *AccountPool, validator *SessionValidator, logger *slog.Logger) (*BrowserDriver, error) {
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 1
	}

	siteURL := strings.TrimRight(strings.TrimSpace(cfg.SiteURL), "/")
	if siteURL == "" {
		siteURL = defaultSiteURL
	}

	if validator == nil {
		validator = NewSessionValidator(siteURL)
	}

	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	profileDir := filepath.Join(cfg.DataDir, "muse-browser-profile")
	jobsDir := filepath.Join(cfg.DataDir, "muse-jobs")
	stagingDir := filepath.Join(cfg.DataDir, "muse-staging")

	for _, dir := range []string{profileDir, jobsDir, stagingDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create muse runtime directory %s: %w", dir, err)
		}
	}

	baseCtx, cancel := context.WithCancel(context.Background())
	d := &BrowserDriver{
		pool:        pool,
		validator:   validator,
		chromium:    NewChromiumRunner(cfg.ChromeBin, cfg.CDPPort, profileDir, cfg.NoSandbox),
		logger:      logger,
		siteURL:     siteURL,
		jobsDir:     jobsDir,
		stagingDir:  stagingDir,
		sem:         make(chan struct{}, cfg.Concurrency),
		baseCtx:     baseCtx,
		cancelBg:    cancel,
		jobs:        make(map[string]persistedMuseJob),
		byClientReq: make(map[string]string),
	}

	if err := d.loadAndReconcileJobs(); err != nil {
		cancel()
		return nil, err
	}

	return d, nil
}

func (d *BrowserDriver) StartKeepalive(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-d.baseCtx.Done():
				return
			case <-ticker.C:
				d.renewAllActive(ctx)
			}
		}
	}()
}

func (d *BrowserDriver) Shutdown() {
	d.cancelBg()
	d.chromium.Stop()
}

func (d *BrowserDriver) Health(_ context.Context) (provider.ProviderHealth, error) {
	now := time.Now().UTC()
	caps := map[string]bool{
		"text_to_image":     false,
		"text_to_video":     false,
		"image_to_video":    false,
		"session_keepalive": true,
	}

	if _, err := FindChromium(d.chromium.configuredBin); err != nil {
		return provider.ProviderHealth{
			Provider:     providerName,
			Readiness:    provider.ReadinessNotConfigured,
			Capabilities: caps,
			Message:      err.Error(),
			CheckedAt:    now,
		}, nil
	}

	stats := d.pool.Stats(now)
	if stats["available"] == 0 {
		msg := "no active muse.ai session connected; import cookies via Chrome extension"
		if stats["invalid"] > 0 {
			msg = "muse.ai session expired or invalid; reconnect via Chrome extension"
		}
		return provider.ProviderHealth{
			Provider:     providerName,
			Readiness:    provider.ReadinessAuthRequired,
			Capabilities: caps,
			Message:      msg,
			CheckedAt:    now,
		}, nil
	}

	caps["text_to_image"] = true
	caps["text_to_video"] = true
	caps["image_to_video"] = true

	return provider.ProviderHealth{
		Provider:     providerName,
		Readiness:    provider.ReadinessReady,
		Capabilities: caps,
		Message:      "headless Chromium and active muse.ai session ready",
		CheckedAt:    now,
	}, nil
}

func (d *BrowserDriver) Submit(_ context.Context, req provider.GenerationRequest) (provider.GenerationJob, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrInvalidInput, "prompt is required", nil)
	}

	clientReqID := strings.TrimSpace(req.ClientRequestID)
	if existing, ok := d.jobByClientRequest(clientReqID); ok {
		return existing.toGenerationJob(), nil
	}

	if _, err := FindChromium(d.chromium.configuredBin); err != nil {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrTemporary, err.Error(), nil)
	}

	// Verify an active account exists before queueing a persistent job.
	if _, err := d.pool.AcquireActive(time.Now().UTC()); err != nil {
		return provider.GenerationJob{}, err
	}

	rawID := strings.ReplaceAll(uuid.NewString(), "-", "")
	jobID := "muse_" + rawID[:16]
	now := time.Now().UTC()

	rec := persistedMuseJob{
		ProviderJobID:   jobID,
		ClientRequestID: clientReqID,
		WorkflowID:      req.WorkflowID,
		RevisionID:      req.RevisionID,
		Type:            req.Type,
		Status:          "queued",
		SubmittedAt:     now,
	}

	if err := d.saveJob(rec); err != nil {
		return provider.GenerationJob{}, fmt.Errorf("persist muse job: %w", err)
	}

	go d.runJob(jobID, req)
	return rec.toGenerationJob(), nil
}

func (d *BrowserDriver) Status(_ context.Context, providerJobID string) (provider.GenerationJob, error) {
	d.mu.RLock()
	rec, ok := d.jobs[providerJobID]
	d.mu.RUnlock()

	if !ok {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrInvalidInput, "unknown muse job ID: "+providerJobID, nil)
	}

	return rec.toGenerationJob(), nil
}

func (d *BrowserDriver) OpenStaged(_ context.Context, job provider.GenerationJob) (io.ReadCloser, string, error) {
	d.mu.RLock()
	rec, ok := d.jobs[job.ProviderJobID]
	d.mu.RUnlock()

	if !ok || rec.StagedFile == "" {
		return nil, "", provider.NewError(providerName, provider.ErrInvalidInput, "staged artifact not found for job "+job.ProviderJobID, nil)
	}

	safePath, err := ffmpeg.SafePath(d.stagingDir, filepath.Join(d.stagingDir, rec.StagedFile))
	if err != nil {
		return nil, "", provider.NewError(providerName, provider.ErrPolicyBlocked, "invalid staged file path", err)
	}

	f, err := os.Open(safePath)
	if err != nil {
		return nil, "", provider.NewError(providerName, provider.ErrTemporary, "open staged muse artifact failed", err)
	}

	return f, rec.MIME, nil
}

func (d *BrowserDriver) RenewAccount(ctx context.Context, accountID string) (SessionCheckResult, error) {
	acc, ok := d.pool.Get(accountID)
	if !ok {
		return SessionCheckResult{}, provider.NewError(providerName, provider.ErrInvalidInput, "account not found", nil)
	}

	res, err := d.validator.ValidateAndRenew(ctx, acc.Cookies, true)
	if err != nil {
		d.pool.RecordOutcome(acc.ID, err)
		return SessionCheckResult{}, err
	}

	for k, v := range res.Cookies {
		acc.Cookies[k] = v
	}
	for k, exp := range res.CookieExpires {
		acc.CookieExpires[k] = exp
	}
	if acc.Meta == nil {
		acc.Meta = make(map[string]any)
	}
	for k, v := range res.Meta {
		acc.Meta[k] = v
	}
	acc.Status = StatusActive
	acc.LastError = ""

	if err := d.pool.Update(acc); err != nil {
		return SessionCheckResult{}, err
	}

	return res, nil
}

func (d *BrowserDriver) renewAllActive(ctx context.Context) {
	for _, acc := range d.pool.All() {
		if !acc.Enabled || acc.Status == StatusInvalid {
			continue
		}

		renewCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err := d.RenewAccount(renewCtx, acc.ID)
		cancel()
		if err != nil {
			d.logger.Warn("muse session keepalive failed", "account_id", acc.ID, "error", err)
		}
	}
}

func (d *BrowserDriver) runJob(jobID string, req provider.GenerationRequest) {
	select {
	case <-d.baseCtx.Done():
		d.failJob(jobID, errors.New("server shutting down"))
		return
	case d.sem <- struct{}{}:
		defer func() { <-d.sem }()
	}

	timeout := imageExecTimeout
	kind := "image"
	if req.Type == provider.MediaTextToVideo || req.Type == provider.MediaImageToVideo {
		timeout = videoExecTimeout
		kind = "video"
	}

	ctx, cancel := context.WithTimeout(d.baseCtx, timeout)
	defer cancel()

	d.markRunning(jobID)

	acc, err := d.pool.AcquireActive(time.Now().UTC())
	if err != nil {
		d.failJob(jobID, err)
		return
	}

	stagedName, mime, genErr := d.executeBrowserGeneration(ctx, acc, jobID, kind, req, timeout)
	d.pool.RecordOutcome(acc.ID, genErr)
	if genErr != nil {
		d.failJob(jobID, genErr)
		return
	}

	now := time.Now().UTC()
	d.mu.Lock()
	rec := d.jobs[jobID]
	rec.Status = "completed"
	rec.StagedFile = stagedName
	rec.MIME = mime
	rec.CompletedAt = &now
	d.mu.Unlock()

	_ = d.saveJob(rec)
}

func (d *BrowserDriver) jobByClientRequest(clientReqID string) (persistedMuseJob, bool) {
	if clientReqID == "" {
		return persistedMuseJob{}, false
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	jobID, ok := d.byClientReq[clientReqID]
	if !ok {
		return persistedMuseJob{}, false
	}

	job, exists := d.jobs[jobID]
	return job, exists
}
