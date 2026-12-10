package muse

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

type stubDriver struct {
	job provider.GenerationJob
}

func (s stubDriver) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "muse", Readiness: provider.ReadinessReady, CheckedAt: time.Now().UTC()}, nil
}

func (s stubDriver) Submit(_ context.Context, _ provider.GenerationRequest) (provider.GenerationJob, error) {
	return s.job, nil
}

func (s stubDriver) Status(_ context.Context, _ string) (provider.GenerationJob, error) {
	return s.job, nil
}

func TestSubmitAndDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("fake-png-bytes"))
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	client := New(stubDriver{
		job: provider.GenerationJob{
			ProviderJobID: "job-123",
			Status:        "completed",
			MediaURL:      srv.URL + "/out.png",
		},
	}, []string{u.Hostname()})

	job, err := client.Submit(context.Background(), provider.GenerationRequest{
		Type:   provider.MediaImage,
		Prompt: "cyberpunk skyline",
	})
	if err != nil {
		t.Fatalf("submit failed: %v", err)
	}

	dest := filepath.Join(t.TempDir(), "out.png")
	artifact, err := client.Download(context.Background(), job, dest)
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}

	if artifact.SizeBytes != 14 || artifact.SHA256 == "" {
		t.Fatalf("unexpected artifact: %+v", artifact)
	}

	// Reject disallowed origin
	_, err = client.Download(context.Background(), provider.GenerationJob{MediaURL: "https://evil.example.com/a.png"}, dest)
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrPolicyBlocked {
		t.Fatalf("expected ErrPolicyBlocked for disallowed host, got %v", err)
	}
}
