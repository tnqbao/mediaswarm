package news

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

func TestSearchRSS_DeduplicatesAndParsesCitations(t *testing.T) {
	const feedXML = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>World Tech Wire</title>
    <item>
      <title>Go 1.25 Released</title>
      <link>https://example.com/go-1-25</link>
      <description>Performance improvements</description>
      <pubDate>Tue, 09 Dec 2026 08:00:00 +0000</pubDate>
    </item>
    <item>
      <title>Duplicate Entry</title>
      <link>https://example.com/go-1-25</link>
      <description>Duplicate</description>
    </item>
  </channel>
</rss>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(feedXML))
	}))
	defer srv.Close()

	client := New()
	records, err := client.Search(context.Background(), provider.ResearchRequest{
		FeedURLs: []string{srv.URL},
		MaxItems: 10,
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}

	if len(records) != 1 {
		t.Fatalf("expected 1 deduplicated record, got %d", len(records))
	}

	if records[0].Publisher != "World Tech Wire" || records[0].PublishedAt == nil {
		t.Fatalf("unexpected record metadata: %+v", records[0])
	}
}
