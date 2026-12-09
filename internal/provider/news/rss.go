package news

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	providerName = "news"
	maxFeedBytes = 2 << 20
)

type RSSClient struct {
	httpClient *http.Client
}

func New() *RSSClient {
	return &RSSClient{
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *RSSClient) Search(ctx context.Context, req provider.ResearchRequest) ([]provider.SourceRecord, error) {
	if len(req.FeedURLs) == 0 {
		return nil, provider.NewError(providerName, provider.ErrInvalidInput, "at least one feed URL is required", nil)
	}

	seen := make(map[string]bool)
	var results []provider.SourceRecord

	for _, feedURL := range req.FeedURLs {
		records, err := c.fetchFeed(ctx, feedURL)
		if err != nil {
			return nil, err
		}

		for _, rec := range records {
			if seen[rec.CanonicalURL] {
				continue
			}

			seen[rec.CanonicalURL] = true
			results = append(results, rec)

			if req.MaxItems > 0 && len(results) >= req.MaxItems {
				return results, nil
			}
		}
	}

	return results, nil
}

func (c *RSSClient) fetchFeed(ctx context.Context, feedURL string) ([]provider.SourceRecord, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, provider.NewError(providerName, provider.ErrInvalidInput, "invalid feed URL", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, provider.NewError(providerName, provider.ErrTemporary, "feed request failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, provider.NewError(providerName, provider.ErrTemporary, "unexpected feed HTTP status", nil)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes))
	if err != nil {
		return nil, provider.NewError(providerName, provider.ErrTemporary, "failed reading feed body", err)
	}

	var rss struct {
		Channel struct {
			Title string `xml:"title"`
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
				PubDate     string `xml:"pubDate"`
			} `xml:"item"`
		} `xml:"channel"`
	}

	if err := xml.Unmarshal(raw, &rss); err != nil {
		return nil, provider.NewError(providerName, provider.ErrUpstreamChanged, "invalid RSS XML", err)
	}

	now := time.Now().UTC()
	out := make([]provider.SourceRecord, 0, len(rss.Channel.Items))

	for _, item := range rss.Channel.Items {
		link := strings.TrimSpace(item.Link)
		if link == "" {
			continue
		}

		out = append(out, provider.SourceRecord{
			CanonicalURL: link,
			Title:        strings.TrimSpace(item.Title),
			Publisher:    strings.TrimSpace(rss.Channel.Title),
			ObservedAt:   now,
			PublishedAt:  parsePubDate(item.PubDate),
			Summary:      strings.TrimSpace(item.Description),
		})
	}

	return out, nil
}

func parsePubDate(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			utc := parsed.UTC()
			return &utc
		}
	}

	return nil
}
