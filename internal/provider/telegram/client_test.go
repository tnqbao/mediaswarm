package telegram

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

func TestHealthSendMessageAndCallbackAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1}}`))
	}))
	defer srv.Close()

	client := New("bot-token", 1001, 1001).WithBaseURL(srv.URL)

	health, err := client.Health(context.Background())
	if err != nil || health.Readiness != provider.ReadinessReady {
		t.Fatalf("expected ready health, got %+v err=%v", health, err)
	}

	err = client.SendMessage(context.Background(), "Proposal ready", [][]InlineButton{
		{{Text: "Approve", CallbackData: "appr:1"}},
	})
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	if err := client.ValidateCallback(&CallbackQuery{ID: "1", From: User{ID: 1001}}); err != nil {
		t.Fatalf("expected owner callback to pass: %v", err)
	}

	err = client.ValidateCallback(&CallbackQuery{ID: "2", From: User{ID: 9999}})
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrPermissionDenied {
		t.Fatalf("expected ErrPermissionDenied for non-owner, got %v", err)
	}
}

func TestSendPhotoVideoAndValidateMessage(t *testing.T) {
	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42}}`))
	}))
	defer srv.Close()

	client := New("bot-token", 1001, 2002).WithBaseURL(srv.URL)
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "preview.png")
	vidPath := filepath.Join(tmp, "reel.mp4")
	_ = os.WriteFile(imgPath, []byte("png-bytes"), 0o600)
	_ = os.WriteFile(vidPath, []byte("mp4-bytes"), 0o600)

	if err := client.SendPhoto(context.Background(), imgPath, "Final photo", [][]InlineButton{{{Text: "Approve", CallbackData: "cb-1"}}}); err != nil {
		t.Fatalf("SendPhoto failed: %v", err)
	}

	if err := client.SendVideo(context.Background(), vidPath, "Final reel", nil); err != nil {
		t.Fatalf("SendVideo failed: %v", err)
	}

	if len(seenPaths) != 2 || !strings.HasSuffix(seenPaths[0], "/sendPhoto") || !strings.HasSuffix(seenPaths[1], "/sendVideo") {
		t.Fatalf("unexpected telegram paths: %v", seenPaths)
	}

	if err := client.ValidateMessage(&Message{From: User{ID: 1001}, Chat: Chat{ID: 2002}, Text: "/status"}); err != nil {
		t.Fatalf("expected owner message in allowed chat to pass: %v", err)
	}

	if err := client.ValidateMessage(&Message{From: User{ID: 1001}, Chat: Chat{ID: 9999}, Text: "/status"}); err == nil {
		t.Fatal("expected wrong chat ID to be rejected")
	}
}
