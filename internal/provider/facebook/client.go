package facebook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	providerName   = "facebook"
	defaultBaseURL = "https://graph.facebook.com"
	maxRespBytes   = 2 << 20
)

type Client struct {
	apiVersion string
	baseURL    string
	httpClient *http.Client
}

func New(apiVersion string) *Client {
	if strings.TrimSpace(apiVersion) == "" {
		apiVersion = "v21.0"
	}

	return &Client{
		apiVersion: apiVersion,
		baseURL:    defaultBaseURL,
		httpClient: &http.Client{Timeout: 60 * time.Second},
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

	endpoint := fmt.Sprintf("%s/%s/%s?fields=id,name,tasks", c.baseURL, c.apiVersion, channel.ExternalPageID)
	var pageResp struct {
		ID    string   `json:"id"`
		Tasks []string `json:"tasks"`
	}

	if err := c.doJSON(ctx, http.MethodGet, endpoint, channel.AccessToken, nil, &pageResp); err != nil {
		return provider.Capabilities{}, err
	}

	canManage := contains(pageResp.Tasks, "CREATE_CONTENT") || len(pageResp.Tasks) == 0
	return provider.Capabilities{
		CanPublishPhoto: canManage,
		CanPublishReel:  canManage,
		CanReadInsights: true,
	}, nil
}

func (c *Client) Publish(ctx context.Context, req provider.PublicationRequest) (provider.PublicationReceipt, error) {
	if req.Channel.ExternalPageID == "" || req.Channel.AccessToken == "" {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrAuthRequired, "page credentials required", nil)
	}

	if req.IsReel {
		return provider.PublicationReceipt{}, provider.NewError(providerName, provider.ErrUnsupported, "Reels upload requires live M1 verification against pinned Graph API version", nil)
	}

	return c.publishPhoto(ctx, req)
}

func (c *Client) Insights(ctx context.Context, req provider.InsightsRequest) (provider.InsightsSnapshot, error) {
	if req.Channel.AccessToken == "" || req.RemoteID == "" {
		return provider.InsightsSnapshot{}, provider.NewError(providerName, provider.ErrInvalidInput, "remote ID and access token are required", nil)
	}

	endpoint := fmt.Sprintf("%s/%s/%s/insights?metric=post_impressions", c.baseURL, c.apiVersion, req.RemoteID)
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

func (c *Client) doJSON(ctx context.Context, method, endpoint, token string, reqBody any, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "graph api request failed", err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "read graph api response failed", err)
	}

	if resp.StatusCode >= 400 {
		return classifyGraphError(resp.StatusCode, rawResp)
	}

	if out != nil {
		return json.Unmarshal(rawResp, out)
	}

	return nil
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

func contains(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}

	return false
}
