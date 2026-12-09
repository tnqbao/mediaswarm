package muse

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

const maxImportBodyBytes = 1 << 20

// JobRunner is the generation surface the controller exposes for owner-driven verification.
type JobRunner interface {
	Submit(ctx context.Context, req provider.GenerationRequest) (provider.GenerationJob, error)
	Status(ctx context.Context, providerJobID string) (provider.GenerationJob, error)
	RenewAccount(ctx context.Context, accountID string) (SessionCheckResult, error)
}

// Controller exposes the muse2api-compatible session connection endpoints used by the
// muse2api Cookie Import Chrome extension. Routes are mounted under /admin and are
// protected by the single-owner Bearer token.
type Controller struct {
	pool      *AccountPool
	validator *SessionValidator
	runner    JobRunner
}

func NewController(pool *AccountPool, validator *SessionValidator, runner JobRunner) *Controller {
	return &Controller{pool: pool, validator: validator, runner: runner}
}

type importRequest struct {
	Label         string           `json:"label"`
	Cookies       json.RawMessage  `json:"cookies"`
	CookieExpires map[string]int64 `json:"cookie_expires"`
	Enabled       *bool            `json:"enabled"`
}

type jobRequest struct {
	Type            provider.MediaType `json:"type"`
	Prompt          string             `json:"prompt"`
	ReferencePath   string             `json:"reference_path"`
	AspectRatio     string             `json:"aspect_ratio"`
	DurationSeconds int                `json:"duration_seconds"`
	ClientRequestID string             `json:"client_request_id"`
}

func (ctl *Controller) RegisterAdminRoutes(admin *gin.RouterGroup) {
	admin.GET("/status", ctl.status)
	admin.GET("/accounts", ctl.listAccounts)
	admin.POST("/accounts", ctl.importAccount)
	admin.DELETE("/accounts/:id", ctl.deleteAccount)
	admin.POST("/accounts/:id/renew", ctl.renewAccount)
	admin.POST("/muse/jobs", ctl.submitJob)
	admin.GET("/muse/jobs/:id", ctl.jobStatus)
}

func (ctl *Controller) status(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"driver":   "browser",
		"site_url": ctl.validator.SiteURL(),
		"accounts": ctl.pool.Stats(time.Now().UTC()),
	})
}

func (ctl *Controller) listAccounts(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": ctl.pool.ListPublic()})
}

func (ctl *Controller) importAccount(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxImportBodyBytes)

	var req importRequest
	if err := json.NewDecoder(c.Request.Body).Decode(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
		return
	}

	cookies, expires, err := ParseCookiesInput(req.Cookies)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": publicMessage(err)})
		return
	}

	for name, exp := range req.CookieExpires {
		expires[name] = exp
	}

	missing := MissingSessionCookies(cookies)
	if len(missing) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing core muse.ai cookies", "missing_cookies": missing})
		return
	}

	candidate := Account{Cookies: cookies, CookieExpires: expires}
	if expired := candidate.ExpiredEssentialCookies(time.Now().Unix()); len(expired) > 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "muse.ai session cookies are already expired", "expired_cookies": expired})
		return
	}

	checked, err := ctl.validator.ValidateAndRenew(c.Request.Context(), cookies, false)
	if err != nil {
		c.JSON(statusForProviderError(err), gin.H{"error": publicMessage(err)})
		return
	}

	enabled := req.Enabled == nil || *req.Enabled
	acc, err := ctl.pool.UpsertImported(req.Label, checked.Cookies, mergeExpiry(expires, checked.CookieExpires), enabled, checked.Meta)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist muse session"})
		return
	}

	resp := gin.H{"account": acc.Public(), "missing_cookies": MissingSessionCookies(acc.Cookies)}
	if checked.Warning != "" {
		resp["warning"] = checked.Warning
	}

	c.JSON(http.StatusOK, resp)
}

func (ctl *Controller) deleteAccount(c *gin.Context) {
	deleted, err := ctl.pool.Delete(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist account removal"})
		return
	}

	if !deleted {
		c.JSON(http.StatusNotFound, gin.H{"error": "account not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"deleted": c.Param("id")})
}

func (ctl *Controller) renewAccount(c *gin.Context) {
	if _, err := ctl.runner.RenewAccount(c.Request.Context(), c.Param("id")); err != nil {
		c.JSON(statusForProviderError(err), gin.H{"error": publicMessage(err)})
		return
	}

	acc, _ := ctl.pool.Get(c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"account": acc.Public()})
}

func (ctl *Controller) submitJob(c *gin.Context) {
	var req jobRequest
	if err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxImportBodyBytes)).Decode(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
		return
	}

	if !validMediaType(req.Type) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "type must be image, text_to_video or image_to_video"})
		return
	}

	if strings.TrimSpace(req.Prompt) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "prompt is required"})
		return
	}

	job, err := ctl.runner.Submit(c.Request.Context(), provider.GenerationRequest{
		ClientRequestID: req.ClientRequestID,
		Type:            req.Type,
		Prompt:          req.Prompt,
		ReferencePath:   req.ReferencePath,
		AspectRatio:     req.AspectRatio,
		DurationSeconds: req.DurationSeconds,
	})
	if err != nil {
		c.JSON(statusForProviderError(err), gin.H{"error": publicMessage(err)})
		return
	}

	c.JSON(http.StatusAccepted, job)
}

func (ctl *Controller) jobStatus(c *gin.Context) {
	job, err := ctl.runner.Status(c.Request.Context(), c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": publicMessage(err)})
		return
	}

	c.JSON(http.StatusOK, job)
}

func validMediaType(t provider.MediaType) bool {
	switch t {
	case provider.MediaImage, provider.MediaTextToVideo, provider.MediaImageToVideo:
		return true
	default:
		return false
	}
}

func mergeExpiry(declared, observed map[string]int64) map[string]int64 {
	merged := make(map[string]int64, len(declared)+len(observed))
	for k, v := range declared {
		merged[k] = v
	}

	for k, v := range observed {
		merged[k] = v
	}

	return merged
}

func statusForProviderError(err error) int {
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) {
		return http.StatusInternalServerError
	}

	switch pErr.Class {
	case provider.ErrAuthRequired:
		return http.StatusUnauthorized
	case provider.ErrInvalidInput:
		return http.StatusBadRequest
	case provider.ErrQuotaExhausted, provider.ErrRateLimited:
		return http.StatusTooManyRequests
	case provider.ErrPolicyBlocked:
		return http.StatusForbidden
	default:
		return http.StatusBadGateway
	}
}

// publicMessage returns the sanitized provider message without wrapped causes.
func publicMessage(err error) string {
	var pErr *provider.ProviderError
	if errors.As(err, &pErr) {
		return strings.TrimSpace(pErr.Message)
	}

	return "request failed"
}
