package muse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	providerName     = "muse"
	maxDownloadBytes = 200 << 20 // 200 MB
)

// Driver abstracts the Muse browser/HTTP session transport ported from muse2api.
type Driver interface {
	Health(ctx context.Context) (provider.ProviderHealth, error)
	Submit(ctx context.Context, req provider.GenerationRequest) (provider.GenerationJob, error)
	Status(ctx context.Context, providerJobID string) (provider.GenerationJob, error)
}

// StagedArtifactReader is implemented by drivers that stage downloaded browser blob artifacts locally.
type StagedArtifactReader interface {
	OpenStaged(ctx context.Context, job provider.GenerationJob) (io.ReadCloser, string, error)
}

type Client struct {
	driver         Driver
	httpClient     *http.Client
	allowedOrigins map[string]bool
}

func New(driver Driver, allowedHosts []string) *Client {
	hosts := make(map[string]bool, len(allowedHosts))
	for _, h := range allowedHosts {
		if trimmed := strings.ToLower(strings.TrimSpace(h)); trimmed != "" {
			hosts[trimmed] = true
		}
	}

	return &Client{
		driver:         driver,
		httpClient:     &http.Client{Timeout: 60 * time.Second},
		allowedOrigins: hosts,
	}
}

func (c *Client) Health(ctx context.Context) (provider.ProviderHealth, error) {
	if c.driver == nil {
		return provider.ProviderHealth{
			Provider:  providerName,
			Readiness: provider.ReadinessNotConfigured,
			Message:   "muse driver is not configured",
			CheckedAt: time.Now().UTC(),
		}, nil
	}

	return c.driver.Health(ctx)
}

func (c *Client) Submit(ctx context.Context, req provider.GenerationRequest) (provider.GenerationJob, error) {
	if c.driver == nil {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrAuthRequired, "muse driver is not configured", nil)
	}

	if strings.TrimSpace(req.Prompt) == "" {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrInvalidInput, "prompt is required", nil)
	}

	if req.Type == provider.MediaImageToVideo && strings.TrimSpace(req.ReferencePath) == "" {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrInvalidInput, "reference path is required for image_to_video", nil)
	}

	return c.driver.Submit(ctx, req)
}

func (c *Client) Status(ctx context.Context, providerJobID string) (provider.GenerationJob, error) {
	if c.driver == nil {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrAuthRequired, "muse driver is not configured", nil)
	}

	if strings.TrimSpace(providerJobID) == "" {
		return provider.GenerationJob{}, provider.NewError(providerName, provider.ErrInvalidInput, "provider_job_id is required", nil)
	}

	return c.driver.Status(ctx, providerJobID)
}

func (c *Client) Download(ctx context.Context, job provider.GenerationJob, dest string) (provider.Artifact, error) {
	if strings.HasPrefix(job.MediaURL, stagedScheme) {
		reader, ok := c.driver.(StagedArtifactReader)
		if !ok {
			return provider.Artifact{}, provider.NewError(providerName, provider.ErrInvalidInput, "driver does not support staged artifacts", nil)
		}

		rc, mime, err := reader.OpenStaged(ctx, job)
		if err != nil {
			return provider.Artifact{}, err
		}
		defer rc.Close()

		return writeVerifiedArtifact(rc, mime, dest)
	}

	if err := c.validateDownloadURL(job.MediaURL); err != nil {
		return provider.Artifact{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, job.MediaURL, nil)
	if err != nil {
		return provider.Artifact{}, provider.NewError(providerName, provider.ErrInvalidInput, "invalid media URL", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return provider.Artifact{}, provider.NewError(providerName, provider.ErrTemporary, "download failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return provider.Artifact{}, provider.NewError(providerName, provider.ErrTemporary, fmt.Sprintf("unexpected status %d", resp.StatusCode), nil)
	}

	return writeVerifiedArtifact(resp.Body, resp.Header.Get("Content-Type"), dest)
}

func (c *Client) validateDownloadURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return provider.NewError(providerName, provider.ErrInvalidInput, "invalid media download URL", err)
	}

	if len(c.allowedOrigins) > 0 && !c.allowedOrigins[strings.ToLower(parsed.Hostname())] {
		return provider.NewError(providerName, provider.ErrPolicyBlocked, "download host is not in allowed origins", nil)
	}

	return nil
}

func writeVerifiedArtifact(r io.Reader, contentType, dest string) (provider.Artifact, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return provider.Artifact{}, err
	}

	tmpPath := dest + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return provider.Artifact{}, err
	}

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(r, maxDownloadBytes+1))
	closeErr := f.Close()

	if copyErr != nil || closeErr != nil || written == 0 || written > maxDownloadBytes {
		_ = os.Remove(tmpPath)
		return provider.Artifact{}, provider.NewError(providerName, provider.ErrTemporary, "failed to store valid media artifact", copyErr)
	}

	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return provider.Artifact{}, err
	}

	return provider.Artifact{
		Path:      dest,
		SHA256:    hex.EncodeToString(hasher.Sum(nil)),
		MIME:      contentType,
		SizeBytes: written,
	}, nil
}
