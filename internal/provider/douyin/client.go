package douyin

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const providerName = "douyin"

type Client struct {
	authorizedEndpoint string
}

func New(authorizedEndpoint string) *Client {
	return &Client{authorizedEndpoint: strings.TrimSpace(authorizedEndpoint)}
}

// Search enforces authorized access only; if no permitted automated source is configured,
// it surfaces a clear AUTH_REQUIRED blocker rather than bypassing anti-bot or regional gates.
func (c *Client) Search(_ context.Context, _ provider.ResearchRequest) ([]provider.SourceRecord, error) {
	if c.authorizedEndpoint == "" {
		return nil, provider.NewError(providerName, provider.ErrAuthRequired, "authorized Douyin research source not configured; use operator-supplied links until configured", nil)
	}

	return nil, provider.NewError(providerName, provider.ErrUnsupported, "live Douyin adapter requires M1 authorized endpoint verification", nil)
}

// FromOperatorURL normalizes an operator-supplied Douyin URL into a tracked SourceRecord.
func FromOperatorURL(rawURL, title string) (provider.SourceRecord, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || !strings.Contains(strings.ToLower(parsed.Hostname()), "douyin.com") {
		return provider.SourceRecord{}, provider.NewError(providerName, provider.ErrInvalidInput, "invalid douyin.com URL", err)
	}

	return provider.SourceRecord{
		CanonicalURL: parsed.String(),
		Title:        strings.TrimSpace(title),
		Publisher:    "douyin",
		ObservedAt:   time.Now().UTC(),
	}, nil
}
