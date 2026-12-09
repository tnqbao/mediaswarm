// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	defaultSiteURL     = "https://muse.ai"
	browserUserAgent   = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"
	maxSessionRespSize = 1 << 20
)

type SessionCheckResult struct {
	OK            bool
	Cookies       map[string]string
	CookieExpires map[string]int64
	Meta          map[string]any
	Warning       string
}

type SessionValidator struct {
	siteURL            string
	httpClient         *http.Client
	wakeConfirmTimeout time.Duration
	wakePollInterval   time.Duration
}

func NewSessionValidator(siteURL string) *SessionValidator {
	trimmed := strings.TrimRight(strings.TrimSpace(siteURL), "/")
	if trimmed == "" {
		trimmed = defaultSiteURL
	}

	return &SessionValidator{
		siteURL:            trimmed,
		httpClient:         &http.Client{Timeout: 15 * time.Second},
		wakeConfirmTimeout: 16 * time.Second,
		wakePollInterval:   2 * time.Second,
	}
}

func (v *SessionValidator) SiteURL() string {
	return v.siteURL
}

func (v *SessionValidator) WithWakeTiming(confirmTimeout, pollInterval time.Duration) *SessionValidator {
	v.wakeConfirmTimeout = confirmTimeout
	v.wakePollInterval = pollInterval
	return v
}

// ValidateAndRenew checks the session against GET {siteURL}/api/session, merges any rotated
// Set-Cookie values, and optionally wakes the Muse cloud workspace VM.
func (v *SessionValidator) ValidateAndRenew(ctx context.Context, cookies map[string]string, wakeVM bool) (SessionCheckResult, error) {
	if missing := MissingSessionCookies(cookies); len(missing) > 0 {
		return SessionCheckResult{}, provider.NewError(
			providerName,
			provider.ErrAuthRequired,
			"missing required muse.ai session cookies: "+strings.Join(missing, ", "),
			nil,
		)
	}

	jar := make(map[string]string, len(cookies))
	for k, val := range cookies {
		if val != "" {
			jar[k] = val
		}
	}
	expires := make(map[string]int64)

	body, err := v.fetchSession(ctx, jar, expires)
	if err != nil {
		return SessionCheckResult{}, err
	}

	sessionStatus := sanitizeMetaField(body["status"])
	vmID := sanitizeMetaField(body["vm_id"])
	vmState := sanitizeMetaField(body["vm_state"])

	lowerStatus := strings.ToLower(sessionStatus)
	if lowerStatus == "unauthenticated" || lowerStatus == "logged_out" || lowerStatus == "anonymous" || lowerStatus == "invalid" {
		return SessionCheckResult{}, provider.NewError(providerName, provider.ErrAuthRequired, "muse.ai reported unauthenticated session status: "+sessionStatus, nil)
	}

	meta := map[string]any{
		"session_status": sessionStatus,
		"vm_id":          vmID,
		"vm_state":       vmState,
		"checked_at":     time.Now().UTC().Format(time.RFC3339),
	}

	var warning string
	if wakeVM && vmID != "" && vmState != "DISABLED" && vmState != "RUNNING" {
		stateAfter, wakeHTTP := v.wakeWorkspaceVM(ctx, jar, expires, vmID)
		meta["vm_wake_http"] = wakeHTTP
		meta["vm_state_after"] = stateAfter
		meta["vm_wake_ok"] = stateAfter == "RUNNING"
		if stateAfter != "" && stateAfter != "RUNNING" {
			warning = "Muse workspace VM is waking up (state: " + stateAfter + "); first generation may take 20-30s"
		}
	}

	return SessionCheckResult{
		OK:            sessionStatus == "assigned" || sessionStatus != "",
		Cookies:       jar,
		CookieExpires: expires,
		Meta:          meta,
		Warning:       warning,
	}, nil
}

func (v *SessionValidator) fetchSession(ctx context.Context, jar map[string]string, expires map[string]int64) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.siteURL+"/api/session", nil)
	if err != nil {
		return nil, err
	}

	v.setBrowserHeaders(req, jar)
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, provider.NewError(providerName, provider.ErrTemporary, "failed to reach muse.ai session endpoint", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, provider.NewError(providerName, provider.ErrAuthRequired, fmt.Sprintf("muse.ai rejected session (HTTP %d)", resp.StatusCode), nil)
	}

	if resp.StatusCode >= 400 {
		return nil, provider.NewError(providerName, provider.ErrTemporary, fmt.Sprintf("muse.ai session endpoint returned HTTP %d", resp.StatusCode), nil)
	}

	mergeResponseCookies(resp, jar, expires)

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSessionRespSize))
	if err != nil {
		return nil, provider.NewError(providerName, provider.ErrTemporary, "failed reading muse.ai session response", err)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "application/json") {
		if strings.Contains(strings.ToLower(string(raw)), "log in") || strings.Contains(strings.ToLower(string(raw)), "sign in") {
			return nil, provider.NewError(providerName, provider.ErrAuthRequired, "muse.ai redirected session check to login page", nil)
		}
		return map[string]any{}, nil
	}

	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return map[string]any{}, nil
	}

	return parsed, nil
}

func (v *SessionValidator) wakeWorkspaceVM(ctx context.Context, jar map[string]string, expires map[string]int64, vmID string) (string, string) {
	payload, _ := json.Marshal(map[string]any{
		"vm_id":              vmID,
		"retry_count":        0,
		"connect_attempt_id": uuid.NewString(),
	})

	wakeHTTP := "error"
	wakeReq, err := http.NewRequestWithContext(ctx, http.MethodPost, v.siteURL+"/api/hatch/vm/wake", bytes.NewReader(payload))
	if err == nil {
		v.setBrowserHeaders(wakeReq, jar)
		wakeReq.Header.Set("Content-Type", "application/json")
		if resp, doErr := v.httpClient.Do(wakeReq); doErr == nil {
			mergeResponseCookies(resp, jar, expires)
			wakeHTTP = fmt.Sprintf("%d", resp.StatusCode)
			_ = resp.Body.Close()
		}
	}

	if v.wakeConfirmTimeout <= 0 {
		return "", wakeHTTP
	}

	deadline := time.Now().Add(v.wakeConfirmTimeout)
	var lastState string
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return lastState, wakeHTTP
		case <-time.After(v.wakePollInterval):
		}

		body, err := v.fetchSession(ctx, jar, expires)
		if err != nil {
			continue
		}

		if seen := sanitizeMetaField(body["vm_state"]); seen != "" {
			lastState = seen
			if seen == "RUNNING" {
				return seen, wakeHTTP
			}
		}
	}

	return lastState, wakeHTTP
}

func (v *SessionValidator) setBrowserHeaders(req *http.Request, jar map[string]string) {
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Origin", v.siteURL)
	req.Header.Set("Referer", v.siteURL+"/thread/new")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", formatCookieHeader(jar))
}

func formatCookieHeader(jar map[string]string) string {
	parts := make([]string, 0, len(jar))
	for k, v := range jar {
		if k != "" && v != "" {
			parts = append(parts, k+"="+v)
		}
	}

	return strings.Join(parts, "; ")
}

func mergeResponseCookies(resp *http.Response, jar map[string]string, expires map[string]int64) {
	for _, c := range resp.Cookies() {
		if c.Name == "" || c.Value == "" {
			continue
		}

		jar[c.Name] = c.Value
		if !c.Expires.IsZero() && c.Expires.Unix() > 0 {
			expires[c.Name] = c.Expires.Unix()
		}
	}
}

func sanitizeMetaField(val any) string {
	if val == nil {
		return ""
	}

	return truncateString(fmt.Sprintf("%v", val), 128)
}
