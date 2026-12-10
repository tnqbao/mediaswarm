package facebook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	providerName    = "facebook"
	defaultBaseURL  = "https://graph.facebook.com"
	facebookWebRoot = "https://www.facebook.com"
	maxRespBytes    = 2 << 20
)

type Client struct {
	apiVersion string
	baseURL    string
	httpClient *http.Client
}

func New(apiVersion string) *Client {
	if strings.TrimSpace(apiVersion) == "" {
		apiVersion = "v27.0"
	}

	return &Client{
		apiVersion: apiVersion,
		baseURL:    defaultBaseURL,
		httpClient: &http.Client{Timeout: 2 * time.Minute},
	}
}

func (c *Client) WithBaseURL(baseURL string) *Client {
	c.baseURL = strings.TrimRight(baseURL, "/")
	return c
}

func (c *Client) VerifyConnection(ctx context.Context, channel provider.Channel) (provider.Capabilities, error) {
	if channel.ExternalPageID == "" || channel.AccessToken == "" {
		return provider.Capabilities{}, provider.NewError(providerName, provider.ErrAuthRequired, "page ID and access token are required", nil)
	}

	// Graph API v27.0 Page nodes expose id/name; tasks is only exposed on /me/accounts.
	endpoint := fmt.Sprintf("%s/%s/%s?fields=id,name", c.baseURL, c.apiVersion, channel.ExternalPageID)
	var pageResp struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}

	if err := c.doJSON(ctx, http.MethodGet, endpoint, channel.AccessToken, nil, &pageResp); err != nil {
		return provider.Capabilities{}, err
	}

	valid := pageResp.ID != ""
	return provider.Capabilities{
		CanPublishPhoto: valid,
		CanPublishReel:  valid,
		CanReadInsights: valid,
	}, nil
}

type ManagedPage struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	AccessToken string `json:"access_token"`
}

// ListManagedPages queries Meta Graph API /me/accounts using a User Access Token to discover
// Facebook Pages the owner manages along with their Page Access Tokens.
func (c *Client) ListManagedPages(ctx context.Context, userAccessToken string) ([]ManagedPage, error) {
	token := strings.TrimSpace(userAccessToken)
	if token == "" {
		return nil, provider.NewError(providerName, provider.ErrAuthRequired, "user access token is required", nil)
	}

	endpoint := fmt.Sprintf("%s/%s/me/accounts?fields=id,name,access_token&limit=50", c.baseURL, c.apiVersion)
	var resp struct {
		Data []ManagedPage `json:"data"`
	}

	if err := c.doJSON(ctx, http.MethodGet, endpoint, token, nil, &resp); err != nil {
		return nil, err
	}

	return resp.Data, nil
}

func (c *Client) Publish(ctx context.Context, req provider.PublicationRequest) (provider.PublicationReceipt, error) {
	if req.Channel.ExternalPageID == "" || req.Channel.AccessToken == "" {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrAuthRequired, "page credentials required", nil)
	}

	if req.IsReel {
		return c.publishReel(ctx, req)
	}

	return c.publishPhoto(ctx, req)
}

func (c *Client) Reconcile(ctx context.Context, channel provider.Channel, remoteID string) (provider.PublicationReceipt, error) {
	if channel.AccessToken == "" || strings.TrimSpace(remoteID) == "" {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrInvalidInput, "remote ID and access token are required", nil)
	}

	endpoint := fmt.Sprintf("%s/%s/%s?fields=id,status,permalink_url", c.baseURL, c.apiVersion, url.PathEscape(remoteID))
	rawResp, err := c.doRaw(ctx, http.MethodGet, endpoint, "Bearer "+channel.AccessToken, "", nil)
	if err != nil {
		return provider.PublicationReceipt{}, err
	}

	var node struct {
		ID           string `json:"id"`
		PermalinkURL string `json:"permalink_url"`
		Status       *struct {
			VideoStatus     string `json:"video_status"`
			ProcessingPhase struct {
				Status string `json:"status"`
			} `json:"processing_phase"`
			PublishingPhase struct {
				Status        string `json:"status"`
				PublishStatus string `json:"publish_status"`
			} `json:"publishing_phase"`
		} `json:"status"`
	}

	if err := json.Unmarshal(rawResp, &node); err != nil {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrUpstreamChanged, "invalid reconcile response", err)
	}

	status := resolveNodeStatus(node.ID, node.Status)
	return provider.PublicationReceipt{
		PageID:      channel.ExternalPageID,
		RemoteID:    remoteID,
		Status:      status,
		Permalink:   normalizePermalink(node.PermalinkURL),
		PublishedAt: time.Now().UTC(),
		RawResponse: string(rawResp),
	}, nil
}

func (c *Client) Insights(ctx context.Context, req provider.InsightsRequest) (provider.InsightsSnapshot, error) {
	if req.Channel.AccessToken == "" || req.RemoteID == "" {
		return provider.InsightsSnapshot{}, provider.NewError(providerName, provider.ErrInvalidInput, "remote ID and access token are required", nil)
	}

	// Graph API v27.0 deprecated post_impressions in favor of post_media_view.
	endpoint := fmt.Sprintf("%s/%s/%s/insights?metric=post_media_view", c.baseURL, c.apiVersion, url.PathEscape(req.RemoteID))
	var raw struct {
		Data []struct {
			Name   string `json:"name"`
			Values []struct {
				Value float64 `json:"value"`
			} `json:"values"`
		} `json:"data"`
	}

	if err := c.doJSON(ctx, http.MethodGet, endpoint, req.Channel.AccessToken, nil, &raw); err != nil {
		return provider.InsightsSnapshot{}, err
	}

	metrics := make(map[string]*float64, len(raw.Data))
	for _, item := range raw.Data {
		if len(item.Values) == 0 {
			metrics[item.Name] = nil
			continue
		}

		v := item.Values[0].Value
		metrics[item.Name] = &v
	}

	return provider.InsightsSnapshot{
		RemoteID:    req.RemoteID,
		Period:      req.Period,
		Metrics:     metrics,
		CollectedAt: time.Now().UTC(),
	}, nil
}

func (c *Client) publishPhoto(ctx context.Context, req provider.PublicationRequest) (provider.PublicationReceipt, error) {
	file, err := os.Open(req.MediaPath)
	if err != nil {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrInvalidInput, "cannot open media file", err)
	}
	defer file.Close()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	_ = writer.WriteField("caption", req.Caption)
	part, err := writer.CreateFormFile("source", filepath.Base(req.MediaPath))
	if err != nil {
		return provider.PublicationReceipt{}, err
	}

	if _, err := io.Copy(part, file); err != nil {
		return provider.PublicationReceipt{}, err
	}

	if err := writer.Close(); err != nil {
		return provider.PublicationReceipt{}, err
	}

	endpoint := fmt.Sprintf("%s/%s/%s/photos", c.baseURL, c.apiVersion, req.Channel.ExternalPageID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return provider.PublicationReceipt{}, err
	}

	httpReq.Header.Set("Authorization", "Bearer "+req.Channel.AccessToken)
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrOutcomeUnknown, "photo publish request outcome unknown", err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrOutcomeUnknown, "failed reading photo publish response", err)
	}

	if resp.StatusCode >= 400 {
		return provider.PublicationReceipt{}, classifyGraphError(resp.StatusCode, rawResp)
	}

	var parsed struct {
		ID     string `json:"id"`
		PostID string `json:"post_id"`
	}

	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrUpstreamChanged, "invalid Graph API response", err)
	}

	remoteID := parsed.PostID
	if remoteID == "" {
		remoteID = parsed.ID
	}

	return provider.PublicationReceipt{
		PageID:      req.Channel.ExternalPageID,
		AttemptID:   req.AttemptID,
		RemoteID:    remoteID,
		Status:      "published",
		PublishedAt: time.Now().UTC(),
		RawResponse: string(rawResp),
	}, nil
}

func (c *Client) publishReel(ctx context.Context, req provider.PublicationRequest) (provider.PublicationReceipt, error) {
	info, err := os.Stat(req.MediaPath)
	if err != nil || info.Size() <= 0 {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrInvalidInput, "valid non-empty reel video file is required", err)
	}

	reelsEndpoint := fmt.Sprintf("%s/%s/%s/video_reels", c.baseURL, c.apiVersion, req.Channel.ExternalPageID)
	var startResp struct {
		VideoID   string `json:"video_id"`
		UploadURL string `json:"upload_url"`
	}

	startBody := map[string]string{"upload_phase": "start"}
	if err := c.doJSON(ctx, http.MethodPost, reelsEndpoint, req.Channel.AccessToken, startBody, &startResp); err != nil {
		return provider.PublicationReceipt{}, err
	}

	if startResp.VideoID == "" || startResp.UploadURL == "" {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrUpstreamChanged, "missing video_id or upload_url in reel start phase", nil)
	}

	if err := c.uploadReelBinary(ctx, startResp.UploadURL, req.Channel.AccessToken, req.MediaPath, info.Size()); err != nil {
		return provider.PublicationReceipt{}, err
	}

	form := url.Values{}
	form.Set("video_id", startResp.VideoID)
	form.Set("upload_phase", "finish")
	form.Set("video_state", "PUBLISHED")
	form.Set("description", req.Caption)

	finishReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reelsEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return provider.PublicationReceipt{}, err
	}

	finishReq.Header.Set("Authorization", "Bearer "+req.Channel.AccessToken)
	finishReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(finishReq)
	if err != nil {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrOutcomeUnknown, "reel finish outcome unknown for video_id="+startResp.VideoID, err)
	}
	defer resp.Body.Close()

	rawFinish, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrOutcomeUnknown, "failed reading reel finish response for video_id="+startResp.VideoID, err)
	}

	if resp.StatusCode >= 400 {
		return provider.PublicationReceipt{}, classifyGraphError(resp.StatusCode, rawFinish)
	}

	return provider.PublicationReceipt{
		PageID:      req.Channel.ExternalPageID,
		AttemptID:   req.AttemptID,
		RemoteID:    startResp.VideoID,
		Status:      "processing",
		Permalink:   fmt.Sprintf("%s/reel/%s/", facebookWebRoot, startResp.VideoID),
		PublishedAt: time.Now().UTC(),
		RawResponse: string(rawFinish),
	}, nil
}

func (c *Client) uploadReelBinary(ctx context.Context, uploadURL, token, mediaPath string, fileSize int64) error {
	file, err := os.Open(mediaPath)
	if err != nil {
		return provider.NewError(providerName, provider.ErrInvalidInput, "cannot open reel video file", err)
	}
	defer file.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, file)
	if err != nil {
		return err
	}

	req.ContentLength = fileSize
	req.Header.Set("Authorization", "OAuth "+token)
	req.Header.Set("offset", "0")
	req.Header.Set("file_size", strconv.FormatInt(fileSize, 10))
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "reel binary upload failed", err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "read reel binary upload response failed", err)
	}

	if resp.StatusCode >= 400 {
		return classifyGraphError(resp.StatusCode, rawResp)
	}

	return nil
}

func (c *Client) doJSON(ctx context.Context, method, endpoint, token string, reqBody any, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}

	rawResp, err := c.doRaw(ctx, method, endpoint, "Bearer "+token, "application/json", bodyReader)
	if err != nil {
		return err
	}

	if out != nil {
		return json.Unmarshal(rawResp, out)
	}

	return nil
}

func (c *Client) doRaw(ctx context.Context, method, endpoint, authHeader, contentType string, bodyReader io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", authHeader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, provider.NewError(providerName, provider.ErrTemporary, "graph api request failed", err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return nil, provider.NewError(providerName, provider.ErrTemporary, "read graph api response failed", err)
	}

	if resp.StatusCode >= 400 {
		return nil, classifyGraphError(resp.StatusCode, rawResp)
	}

	return rawResp, nil
}

func resolveNodeStatus(id string, status *struct {
	VideoStatus     string `json:"video_status"`
	ProcessingPhase struct {
		Status string `json:"status"`
	} `json:"processing_phase"`
	PublishingPhase struct {
		Status        string `json:"status"`
		PublishStatus string `json:"publish_status"`
	} `json:"publishing_phase"`
}) string {
	if status == nil {
		if id != "" {
			return "published"
		}
		return "unknown"
	}

	if status.PublishingPhase.Status == "complete" || status.PublishingPhase.PublishStatus == "published" {
		return "published"
	}

	if status.VideoStatus == "error" || status.ProcessingPhase.Status == "error" || status.PublishingPhase.Status == "error" {
		return "failed"
	}

	return "processing"
}

func normalizePermalink(permalink string) string {
	if strings.HasPrefix(permalink, "/") {
		return facebookWebRoot + permalink
	}

	return permalink
}

func classifyGraphError(status int, raw []byte) error {
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &envelope)

	msg := envelope.Error.Message
	if msg == "" {
		msg = fmt.Sprintf("graph api status %d", status)
	}

	if envelope.Error.Code == 190 || status == http.StatusUnauthorized {
		return provider.NewError(providerName, provider.ErrAuthRequired, msg, nil)
	}

	if status == http.StatusForbidden || envelope.Error.Code == 200 || envelope.Error.Code == 10 {
		return provider.NewError(providerName, provider.ErrPermissionDenied, msg, nil)
	}

	if status == http.StatusTooManyRequests || envelope.Error.Code == 4 || envelope.Error.Code == 17 {
		return provider.NewError(providerName, provider.ErrRateLimited, msg, nil)
	}

	return provider.NewError(providerName, provider.ErrTemporary, msg, nil)
}

const defaultOAuthScopes = "pages_show_list,pages_read_engagement,pages_manage_posts,read_insights"

// BuildOAuthURL constructs the Facebook Login dialog URL for the configured Meta App.
func (c *Client) BuildOAuthURL(appID, redirectURI, state string) string {
	params := url.Values{}
	params.Set("client_id", strings.TrimSpace(appID))
	params.Set("redirect_uri", strings.TrimSpace(redirectURI))
	params.Set("state", strings.TrimSpace(state))
	params.Set("scope", defaultOAuthScopes)
	params.Set("response_type", "code")
	return fmt.Sprintf("%s/%s/dialog/oauth?%s", facebookWebRoot, c.apiVersion, params.Encode())
}

// ExchangeOAuthCode exchanges a Facebook OAuth authorization code for a user access token.
func (c *Client) ExchangeOAuthCode(ctx context.Context, appID, appSecret, redirectURI, code string) (string, error) {
	params := url.Values{}
	params.Set("client_id", strings.TrimSpace(appID))
	params.Set("client_secret", strings.TrimSpace(appSecret))
	params.Set("redirect_uri", strings.TrimSpace(redirectURI))
	params.Set("code", strings.TrimSpace(code))

	endpoint := fmt.Sprintf("%s/%s/oauth/access_token?%s", c.baseURL, c.apiVersion, params.Encode())
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return "", provider.NewError(providerName, provider.ErrTemporary, "oauth token exchange failed", err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return "", provider.NewError(providerName, provider.ErrTemporary, "failed reading oauth token response", err)
	}

	if resp.StatusCode >= 400 {
		return "", classifyGraphError(resp.StatusCode, rawResp)
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rawResp, &parsed); err != nil || strings.TrimSpace(parsed.AccessToken) == "" {
		return "", provider.NewError(providerName, provider.ErrUpstreamChanged, "missing access_token in oauth response", err)
	}

	return strings.TrimSpace(parsed.AccessToken), nil
}
