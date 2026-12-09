// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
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

type persistedMuseJob struct {
	ProviderJobID   string             `json:"provider_job_id"`
	ClientRequestID string             `json:"client_request_id,omitempty"`
	WorkflowID      string             `json:"workflow_id,omitempty"`
	RevisionID      string             `json:"revision_id,omitempty"`
	Type            provider.MediaType `json:"type"`
	Status          string             `json:"status"`
	StagedFile      string             `json:"staged_file,omitempty"`
	MIME            string             `json:"mime,omitempty"`
	Error           string             `json:"error,omitempty"`
	SubmittedAt     time.Time          `json:"submitted_at"`
	CompletedAt     *time.Time         `json:"completed_at,omitempty"`
}

func (j persistedMuseJob) toGenerationJob() provider.GenerationJob {
	var mediaURL string
	if j.StagedFile != "" {
		mediaURL = stagedScheme + j.ProviderJobID
	}

	return provider.GenerationJob{
		ProviderJobID: j.ProviderJobID,
		Status:        j.Status,
		MediaURL:      mediaURL,
		Error:         j.Error,
		SubmittedAt:   j.SubmittedAt,
		CompletedAt:   j.CompletedAt,
	}
}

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
	clientReqID := strings.TrimSpace(req.ClientRequestID)

	d.mu.RLock()
	if clientReqID != "" {
		if existingID, ok := d.byClientReq[clientReqID]; ok {
			if existing, exists := d.jobs[existingID]; exists {
				d.mu.RUnlock()
				return existing.toGenerationJob(), nil
			}
		}
	}
	d.mu.RUnlock()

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

func (d *BrowserDriver) executeBrowserGeneration(
	ctx context.Context,
	acc Account,
	jobID string,
	kind string,
	req provider.GenerationRequest,
	timeout time.Duration,
) (string, string, error) {
	wsURL, err := d.chromium.EnsureStarted(ctx)
	if err != nil {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "start headless chromium failed", err)
	}

	browserSess, err := dialCDP(ctx, wsURL)
	if err != nil {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "connect browser CDP failed", err)
	}
	defer func() { _ = browserSess.Close() }()

	ctxRaw, err := browserSess.Send(ctx, "Target.createBrowserContext", map[string]any{"disposeOnDetach": true})
	if err != nil {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "create browser context failed", err)
	}

	var ctxResp struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := json.Unmarshal(ctxRaw, &ctxResp); err != nil || ctxResp.BrowserContextID == "" {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "invalid browserContextId response", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = browserSess.Send(cleanupCtx, "Target.disposeBrowserContext", map[string]any{"browserContextId": ctxResp.BrowserContextID})
	}()

	targetRaw, err := browserSess.Send(ctx, "Target.createTarget", map[string]any{
		"url":              "about:blank",
		"browserContextId": ctxResp.BrowserContextID,
		"newWindow":        true,
	})
	if err != nil {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "create browser target failed", err)
	}

	var targetResp struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(targetRaw, &targetResp); err != nil || targetResp.TargetID == "" {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "invalid targetId response", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = browserSess.Send(cleanupCtx, "Target.closeTarget", map[string]any{"targetId": targetResp.TargetID})
	}()

	pageWS := fmt.Sprintf("ws://127.0.0.1:%d/devtools/page/%s", d.chromium.Port(), targetResp.TargetID)
	pageSess, err := dialCDP(ctx, pageWS)
	if err != nil {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "connect page CDP failed", err)
	}
	defer func() { _ = pageSess.Close() }()

	for _, domain := range []string{"Page", "Runtime", "Network"} {
		if _, err := pageSess.Send(ctx, domain+".enable", nil); err != nil {
			return "", "", provider.NewError(providerName, provider.ErrTemporary, "enable CDP domain "+domain+" failed", err)
		}
	}

	_, _ = pageSess.Send(ctx, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	_, _ = pageSess.Send(ctx, "Page.setWebLifecycleState", map[string]any{"state": "active"})

	if err := injectAccountCookies(ctx, pageSess, d.siteURL, acc); err != nil {
		return "", "", err
	}

	if err := navigateNewThread(ctx, pageSess, d.siteURL); err != nil {
		return "", "", err
	}

	var baseState domChatState
	_ = pageSess.Evaluate(ctx, domChatStateExpr, false, &baseState)

	if strings.TrimSpace(req.ReferencePath) != "" {
		if err := attachReferenceImage(ctx, pageSess, req.ReferencePath); err != nil {
			return "", "", err
		}
	}

	formattedPrompt := formatMediaPrompt(req.Prompt, kind, req.AspectRatio, req.DurationSeconds)
	if err := sendChatPrompt(ctx, pageSess, formattedPrompt); err != nil {
		return "", "", err
	}

	mediaSrc, err := waitForGeneratedMedia(ctx, pageSess, baseState, kind, timeout)
	if err != nil {
		return "", "", err
	}

	data, mime, err := downloadInPageMedia(ctx, pageSess, mediaSrc, kind)
	if err != nil {
		return "", "", err
	}

	stagedName := jobID + ".bin"
	stagedPath := filepath.Join(d.stagingDir, stagedName)
	tmpPath := stagedPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "write staged media failed", err)
	}
	if err := os.Rename(tmpPath, stagedPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", provider.NewError(providerName, provider.ErrTemporary, "commit staged media failed", err)
	}

	return stagedName, mime, nil
}

func injectAccountCookies(ctx context.Context, pageSess *cdpSession, siteURL string, acc Account) error {
	floor := time.Now().Add(time.Hour).Unix()
	fallbackExp := float64(time.Now().Add(7 * 24 * time.Hour).Unix())

	for name, val := range acc.Cookies {
		if val == "" {
			continue
		}

		exp := fallbackExp
		if recorded, ok := acc.CookieExpires[name]; ok && recorded > floor {
			exp = float64(recorded)
		}

		params := map[string]any{
			"name":    name,
			"value":   val,
			"domain":  ".muse.ai",
			"path":    "/",
			"secure":  true,
			"expires": exp,
		}

		if strings.HasPrefix(name, "__Host-") {
			delete(params, "domain")
			params["url"] = siteURL + "/"
		}

		if _, err := pageSess.Send(ctx, "Network.setCookie", params); err != nil {
			return provider.NewError(providerName, provider.ErrTemporary, "set browser cookie failed", err)
		}
	}

	return nil
}

func navigateNewThread(ctx context.Context, pageSess *cdpSession, siteURL string) error {
	if _, err := pageSess.Send(ctx, "Page.navigate", map[string]any{"url": siteURL + "/thread/new"}); err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "navigate to muse.ai/thread/new failed", err)
	}

	deadline := time.Now().Add(pageReadyTimeout)
	var lastState domPageState
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}

		evalCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := pageSess.Evaluate(evalCtx, domPageStateExpr, false, &lastState)
		cancel()
		if err != nil {
			continue
		}

		if lastState.Ready && lastState.Path == "/thread/new" {
			return nil
		}
	}

	lowerHead := strings.ToLower(lastState.Head)
	for _, hint := range domLoginHints {
		if strings.Contains(lowerHead, hint) {
			return provider.NewError(providerName, provider.ErrAuthRequired, "muse.ai redirected to login; cookies are invalid or expired", nil)
		}
	}

	return provider.NewError(providerName, provider.ErrTemporary, "muse.ai workspace composer did not become ready in time", nil)
}

func attachReferenceImage(ctx context.Context, pageSess *cdpSession, refPath string) error {
	raw, err := os.ReadFile(refPath)
	if err != nil || len(raw) == 0 {
		return provider.NewError(providerName, provider.ErrInvalidInput, "cannot read reference image", err)
	}

	mime := http.DetectContentType(raw)
	ext := "png"
	if strings.Contains(mime, "jpeg") {
		ext = "jpg"
	}

	var res domFillResult
	expr := domAttachFileExpr(base64.StdEncoding.EncodeToString(raw), mime, "reference."+ext)
	if err := pageSess.Evaluate(ctx, expr, false, &res); err != nil || !res.OK {
		return provider.NewError(providerName, provider.ErrTemporary, "failed to attach reference image: "+res.Err, err)
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
		return nil
	}
}

func sendChatPrompt(ctx context.Context, pageSess *cdpSession, prompt string) error {
	var fillRes domFillResult
	if err := pageSess.Evaluate(ctx, domFillInputExpr(prompt), false, &fillRes); err != nil || !fillRes.OK {
		return provider.NewError(providerName, provider.ErrTemporary, "failed to fill muse.ai prompt composer: "+fillRes.Err, err)
	}

	clickDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(clickDeadline) {
		var clicked string
		if err := pageSess.Evaluate(ctx, domClickSendExpr, false, &clicked); err == nil && clicked == "clicked" {
			return nil
		}
		time.Sleep(120 * time.Millisecond)
	}

	for _, evType := range []string{"keyDown", "keyUp"} {
		params := map[string]any{
			"type":                  evType,
			"key":                   "Enter",
			"code":                  "Enter",
			"windowsVirtualKeyCode": 13,
		}
		if evType == "keyDown" {
			params["text"] = "\r"
		}
		_, _ = pageSess.Send(ctx, "Input.dispatchKeyEvent", params)
	}

	time.Sleep(500 * time.Millisecond)
	var empty bool
	if err := pageSess.Evaluate(ctx, domInputEmptyExpr, false, &empty); err != nil || !empty {
		return provider.NewError(providerName, provider.ErrTemporary, "muse.ai send button not found and Enter did not submit", nil)
	}

	return nil
}

func waitForGeneratedMedia(ctx context.Context, pageSess *cdpSession, base domChatState, kind string, timeout time.Duration) (string, error) {
	baseAtts := len(base.Attachments)
	baseCount := base.AgentCount
	grace := 8 * time.Second
	if kind == "video" {
		grace = 90 * time.Second
	}

	denied := false
	asked := false
	var textDoneAt time.Time
	started := time.Now()

	for {
		if time.Since(started) >= timeout {
			return "", provider.NewError(providerName, provider.ErrTemporary, kind+" generation timed out on muse.ai", nil)
		}

		select {
		case <-ctx.Done():
			return "", provider.NewError(providerName, provider.ErrTemporary, kind+" generation cancelled or timed out", ctx.Err())
		case <-time.After(600 * time.Millisecond):
		}

		var st domChatState
		if err := pageSess.Evaluate(ctx, domChatStateExpr, false, &st); err != nil {
			continue
		}

		if st.Approval {
			var deniedItems []string
			_ = pageSess.Evaluate(ctx, domDenyApprovalsExpr, false, &deniedItems)
			denied = true
			textDoneAt = time.Time{}
			continue
		}

		if err := checkQuotaError(st); err != nil {
			return "", err
		}

		var newAtts []domAttachment
		if len(st.Attachments) > baseAtts {
			newAtts = st.Attachments[baseAtts:]
		}

		for _, att := range newAtts {
			if att.Src != "" && att.Kind == kind {
				return att.Src, nil
			}
		}

		if hasPendingAttachment(newAtts, kind) {
			textDoneAt = time.Time{}
			continue
		}

		if st.AgentCount <= baseCount || strings.TrimSpace(st.LastText) == "" || st.Generating {
			textDoneAt = time.Time{}
			continue
		}

		if textDoneAt.IsZero() {
			textDoneAt = time.Now()
		}
		if time.Since(textDoneAt) < grace {
			continue
		}

		if !asked {
			followUp := fmt.Sprintf("Please attach the final %s file here in the chat, as a single attachment.", kind)
			if denied {
				followUp = fmt.Sprintf("Please attach the final %s file here in the chat instead of uploading it.", kind)
			}
			if err := sendChatPrompt(ctx, pageSess, followUp); err != nil {
				return "", err
			}
			asked = true
			textDoneAt = time.Time{}
			baseCount = st.AgentCount
			continue
		}

		var bubble domBubbleMedia
		_ = pageSess.Evaluate(ctx, domLastBubbleMediaExpr, false, &bubble)
		if picked := pickMediaURL(bubble.Links, kind); picked != "" {
			return picked, nil
		}

		return "", provider.NewError(providerName, provider.ErrPolicyBlocked, "muse.ai replied with text only: "+truncateString(st.LastText, 200), nil)
	}
}

func downloadInPageMedia(ctx context.Context, pageSess *cdpSession, src, kind string) ([]byte, string, error) {
	dlCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	var fetched domFetchResult
	if err := pageSess.Evaluate(dlCtx, domFetchAsBase64Expr(src), true, &fetched); err != nil {
		return nil, "", provider.NewError(providerName, provider.ErrTemporary, "in-page media download failed", err)
	}

	if !fetched.OK || fetched.B64 == "" {
		return nil, "", provider.NewError(providerName, provider.ErrTemporary, "in-page media fetch error: "+fetched.Err, nil)
	}

	raw, err := base64.StdEncoding.DecodeString(fetched.B64)
	if err != nil || len(raw) == 0 {
		return nil, "", provider.NewError(providerName, provider.ErrTemporary, "decode generated media base64 failed", err)
	}

	mime := strings.TrimSpace(fetched.MIME)
	if mime == "" {
		if kind == "video" {
			mime = "video/mp4"
		} else {
			mime = "image/png"
		}
	}

	return raw, mime, nil
}

func checkQuotaError(st domChatState) error {
	if st.Generating {
		return nil
	}

	replyLower := strings.ToLower(st.LastText)
	for _, hint := range domQuotaHints {
		if strings.Contains(replyLower, hint) {
			return provider.NewError(providerName, provider.ErrQuotaExhausted, "muse.ai reported quota exhausted: "+truncateString(st.LastText, 180), nil)
		}
	}

	return nil
}

func hasPendingAttachment(atts []domAttachment, kind string) bool {
	for _, a := range atts {
		if strings.Contains(a.TID, kind) {
			return true
		}
	}

	return false
}

func pickMediaURL(links []string, kind string) string {
	exts := []string{".png", ".jpg", ".jpeg", ".webp"}
	if kind == "video" {
		exts = []string{".mp4", ".webm", ".mov", ".m4v"}
	}

	mediaHosts := []string{
		"videodelivery.net", "cloudflarestream.com", "cloudflarestorage.com",
		"amazonaws.com", "storage.googleapis.com", "blob.core.windows.net",
		"musecdn", "cdn.muse", "muse-cdn",
	}
	mediaPaths := []string{"/media/", "/download", "/dl/", "/video", "/attachment", "/files/"}

	score := func(u string) int {
		if strings.HasPrefix(u, "blob:") {
			return 3
		}
		low := strings.ToLower(u)
		pathOnly := strings.SplitN(strings.SplitN(low, "?", 2)[0], "#", 2)[0]
		for _, ext := range exts {
			if strings.HasSuffix(pathOnly, ext) {
				return 3
			}
		}
		for _, h := range mediaHosts {
			if strings.Contains(low, h) {
				return 2
			}
		}
		for _, seg := range mediaPaths {
			if strings.Contains(low, seg) {
				return 1
			}
		}
		return 0
	}

	var cands []string
	for _, u := range links {
		if u != "" && !strings.HasPrefix(u, "mailto:") && !strings.HasPrefix(u, "javascript:") {
			cands = append(cands, u)
		}
	}

	sort.SliceStable(cands, func(i, j int) bool {
		return score(cands[i]) > score(cands[j])
	})

	if len(cands) > 0 && score(cands[0]) > 0 {
		return cands[0]
	}

	return ""
}

func formatMediaPrompt(prompt, kind, aspectRatio string, durationSeconds int) string {
	var hints []string
	if trimmedRatio := strings.TrimSpace(aspectRatio); trimmedRatio != "" {
		hints = append(hints, "aspect ratio "+trimmedRatio)
	}
	if kind == "video" && durationSeconds > 0 {
		hints = append(hints, fmt.Sprintf("%d seconds long", durationSeconds))
	}

	verb := "Generate an image"
	if kind == "video" {
		verb = "Generate a video"
	}

	if len(hints) == 0 {
		return verb + ": " + strings.TrimSpace(prompt)
	}

	return fmt.Sprintf("%s (%s): %s", verb, strings.Join(hints, ", "), strings.TrimSpace(prompt))
}

func (d *BrowserDriver) loadAndReconcileJobs() error {
	entries, err := os.ReadDir(d.jobsDir)
	if err != nil {
		return fmt.Errorf("read muse jobs dir: %w", err)
	}

	now := time.Now().UTC()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		raw, readErr := os.ReadFile(filepath.Join(d.jobsDir, entry.Name()))
		if readErr != nil {
			continue
		}

		var rec persistedMuseJob
		if jsonErr := json.Unmarshal(raw, &rec); jsonErr != nil || rec.ProviderJobID == "" {
			continue
		}

		if rec.Status == "queued" || rec.Status == "running" {
			rec.Status = "failed"
			rec.Error = "OUTCOME_UNKNOWN: interrupted by server restart; reconcile manually before retrying"
			rec.CompletedAt = &now
			_ = d.writeJobFile(rec)
		}

		d.jobs[rec.ProviderJobID] = rec
		if rec.ClientRequestID != "" {
			d.byClientReq[rec.ClientRequestID] = rec.ProviderJobID
		}
	}

	return nil
}

func (d *BrowserDriver) markRunning(jobID string) {
	d.mu.Lock()
	rec, ok := d.jobs[jobID]
	if ok {
		rec.Status = "running"
		d.jobs[jobID] = rec
	}
	d.mu.Unlock()

	if ok {
		_ = d.writeJobFile(rec)
	}
}

func (d *BrowserDriver) failJob(jobID string, err error) {
	now := time.Now().UTC()
	d.mu.Lock()
	rec, ok := d.jobs[jobID]
	if ok {
		rec.Status = "failed"
		rec.Error = err.Error()
		rec.CompletedAt = &now
		d.jobs[jobID] = rec
	}
	d.mu.Unlock()

	if ok {
		_ = d.writeJobFile(rec)
	}
}

func (d *BrowserDriver) saveJob(rec persistedMuseJob) error {
	d.mu.Lock()
	d.jobs[rec.ProviderJobID] = rec
	if rec.ClientRequestID != "" {
		d.byClientReq[rec.ClientRequestID] = rec.ProviderJobID
	}
	d.mu.Unlock()

	return d.writeJobFile(rec)
}

func (d *BrowserDriver) writeJobFile(rec persistedMuseJob) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}

	target := filepath.Join(d.jobsDir, rec.ProviderJobID+".json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}

	return os.Rename(tmp, target)
}
