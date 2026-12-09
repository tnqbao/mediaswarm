package facebook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	if err != nil || !caps.CanPublishPhoto || !caps.CanPublishReel || !caps.CanReadInsights {
		t.Fatalf("expected all capabilities true, got %+v err=%v", caps, err)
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

func TestPublishReelThreeStepReconcileAndInsights(t *testing.T) {
	var uploadedBytes []byte
	var srvURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v27.0/12345/video_reels":
			ct := r.Header.Get("Content-Type")
			if strings.Contains(ct, "application/json") {
				var payload map[string]string
				_ = json.NewDecoder(r.Body).Decode(&payload)
				if payload["upload_phase"] != "start" {
					t.Fatalf("expected start phase, got %+v", payload)
				}
				_, _ = w.Write([]byte(`{"video_id":"vid-777","upload_url":"` + srvURL + `/rupload/vid-777"}`))
				return
			}

			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse finish form: %v", err)
			}
			if r.Form.Get("upload_phase") != "finish" || r.Form.Get("video_id") != "vid-777" || r.Form.Get("video_state") != "PUBLISHED" {
				t.Fatalf("unexpected finish form: %+v", r.Form)
			}
			_, _ = w.Write([]byte(`{"success":true,"post_id":"post-777"}`))

		case r.Method == http.MethodPost && r.URL.Path == "/rupload/vid-777":
			if r.Header.Get("Authorization") != "OAuth page-token" || r.Header.Get("offset") != "0" {
				t.Fatalf("unexpected rupload headers: %+v", r.Header)
			}
			var err error
			uploadedBytes, err = io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read rupload body: %v", err)
			}
			_, _ = w.Write([]byte(`{"success":true}`))

		case r.Method == http.MethodGet && r.URL.Path == "/v27.0/vid-777":
			_, _ = w.Write([]byte(`{"id":"vid-777","status":{"video_status":"ready","processing_phase":{"status":"complete"},"publishing_phase":{"status":"complete","publish_status":"published"}},"permalink_url":"/reel/vid-777/"}`))

		case r.Method == http.MethodGet && r.URL.Path == "/v27.0/12345_post-777/insights":
			if r.URL.Query().Get("metric") != "post_media_view" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"(#100) The value must be a valid insights metric","code":100}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"name":"post_media_view","values":[{"value":42}]}]}`))

		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	client := New("v27.0").WithBaseURL(srv.URL)
	ch := provider.Channel{ID: "ch-1", ExternalPageID: "12345", AccessToken: "page-token"}

	reelPath := filepath.Join(t.TempDir(), "reel.mp4")
	payload := []byte("fake-mp4-reel-stream")
	if err := os.WriteFile(reelPath, payload, 0o640); err != nil {
		t.Fatalf("write temp reel: %v", err)
	}

	receipt, err := client.Publish(context.Background(), provider.PublicationRequest{
		Channel:   ch,
		AttemptID: "att-reel-1",
		Caption:   "MediaSwarm Reel",
		MediaPath: reelPath,
		IsReel:    true,
	})
	if err != nil {
		t.Fatalf("publish reel failed: %v", err)
	}

	if receipt.RemoteID != "vid-777" || receipt.Status != "processing" {
		t.Fatalf("expected processing receipt for vid-777, got %+v", receipt)
	}

	if string(uploadedBytes) != string(payload) {
		t.Fatalf("uploaded bytes mismatch: got %q", string(uploadedBytes))
	}

	reconciled, err := client.Reconcile(context.Background(), ch, receipt.RemoteID)
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	if reconciled.Status != "published" || reconciled.Permalink != "https://www.facebook.com/reel/vid-777/" {
		t.Fatalf("unexpected reconciled receipt: %+v", reconciled)
	}

	insights, err := client.Insights(context.Background(), provider.InsightsRequest{
		Channel:  ch,
		RemoteID: "12345_post-777",
		Period:   "lifetime",
	})
	if err != nil {
		t.Fatalf("insights failed: %v", err)
	}

	val := insights.Metrics["post_media_view"]
	if val == nil || *val != 42 {
		t.Fatalf("expected post_media_view=42, got %+v", insights.Metrics)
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
