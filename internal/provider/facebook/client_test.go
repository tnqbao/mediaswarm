package facebook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

func TestVerifyConnectionAndPublishPhoto(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("fields") != "id,name" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"(#100) Tried accessing nonexisting field (tasks)","code":100}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"12345","name":"Test Page"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"999","post_id":"12345_999"}`))
	}))
	defer srv.Close()

	client := New("v27.0").WithBaseURL(srv.URL)
	ch := provider.Channel{ID: "ch-1", ExternalPageID: "12345", AccessToken: "page-token"}

	caps, err := client.VerifyConnection(context.Background(), ch)
	if err != nil || !caps.CanPublishPhoto {
		t.Fatalf("expected CanPublishPhoto=true, got %+v err=%v", caps, err)
	}

	mediaPath := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(mediaPath, []byte("jpeg-data"), 0o640); err != nil {
		t.Fatalf("write temp media: %v", err)
	}

	receipt, err := client.Publish(context.Background(), provider.PublicationRequest{
		Channel:   ch,
		AttemptID: "att-1",
		Caption:   "Hello MediaSwarm",
		MediaPath: mediaPath,
	})
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}

	if receipt.RemoteID != "12345_999" {
		t.Fatalf("expected remote ID 12345_999, got %q", receipt.RemoteID)
	}
}

func TestGraphAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid OAuth access token","code":190}}`))
	}))
	defer srv.Close()

	client := New("v27.0").WithBaseURL(srv.URL)
	_, err := client.VerifyConnection(context.Background(), provider.Channel{ExternalPageID: "123", AccessToken: "bad"})

	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrAuthRequired {
		t.Fatalf("expected ErrAuthRequired, got %v", err)
	}
}
