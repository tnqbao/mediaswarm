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

// Search is temporarily disabled by owner decision for Phase 1.
func (c *Client) Search(_ context.Context, _ provider.ResearchRequest) ([]provider.SourceRecord, error) {
	return nil, provider.NewError(providerName, provider.ErrUnsupported, "Douyin research is temporarily disabled in Phase 1", nil)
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
