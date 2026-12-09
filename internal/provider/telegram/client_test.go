package telegram

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
