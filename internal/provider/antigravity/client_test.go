package antigravity

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

func TestExecute_RealAgyEnvelopeWithCodeFence(t *testing.T) {
	realFixture := `{
  "conversation_id": "06ab58a7-71a6-4972-8649-7623d6b38ec3",
  "status": "SUCCESS",
  "response": "` + "```json\\n{\\\"status\\\": \\\"ok\\\"}\\n```\\n" + `",
  "duration_seconds": 4.981557723,
  "num_turns": 1,
  "usage": {
    "input_tokens": 9889,
    "output_tokens": 65,
    "thinking_tokens": 53,
    "cache_read_tokens": 0,
    "total_tokens": 9954
  }
}`

	client := New("agy", 5*time.Second).WithRunner(func(_ context.Context, _ string, args []string, _ string) ([]byte, []byte, error) {
		if len(args) != 4 || args[0] != "-p" || args[2] != "--output-format" || args[3] != "json" {
			t.Fatalf("unexpected args: %v", args)
		}

		return []byte(realFixture), nil, nil
	})

	res, err := client.Execute(context.Background(), provider.AgentRequest{Prompt: "Return a JSON object"})
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}

	if res.ConversationID != "06ab58a7-71a6-4972-8649-7623d6b38ec3" {
		t.Fatalf("unexpected conversation ID: %q", res.ConversationID)
	}

	if res.Status != "SUCCESS" || res.NumTurns != 1 {
		t.Fatalf("unexpected status=%q turns=%d", res.Status, res.NumTurns)
	}

	if res.Text != `{"status": "ok"}` {
		t.Fatalf("expected unwrapped JSON response, got %q", res.Text)
	}

	if res.Usage == nil || res.Usage.TotalTokens != 9954 || res.Usage.ThinkingTokens != 53 {
		t.Fatalf("unexpected usage parsed: %+v", res.Usage)
	}
}

func TestExecute_FailedEnvelopeStatus(t *testing.T) {
	client := New("agy", 5*time.Second).WithRunner(func(_ context.Context, _ string, _ []string, _ string) ([]byte, []byte, error) {
		return []byte(`{"conversation_id":"c1","status":"ERROR","error":"quota limit reached"}`), nil, nil
	})

	_, err := client.Execute(context.Background(), provider.AgentRequest{Prompt: "hello"})
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrQuotaExhausted {
		t.Fatalf("expected ErrQuotaExhausted, got %v", err)
	}
}

func TestExecute_AuthRequiredAndTimeout(t *testing.T) {
	authClient := New("agy", 5*time.Second).WithRunner(func(_ context.Context, _ string, _ []string, _ string) ([]byte, []byte, error) {
		return []byte("Authentication required. Please visit the URL to log in:\nhttps://accounts.google.com/..."), nil, nil
	})

	_, err := authClient.Execute(context.Background(), provider.AgentRequest{Prompt: "hello"})
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrAuthRequired {
		t.Fatalf("expected ErrAuthRequired, got %v", err)
	}

	timeoutClient := New("agy", 10*time.Millisecond).WithRunner(func(ctx context.Context, _ string, _ []string, _ string) ([]byte, []byte, error) {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	})

	_, err = timeoutClient.Execute(context.Background(), provider.AgentRequest{Prompt: "hello"})
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrTemporary {
		t.Fatalf("expected ErrTemporary on timeout, got %v", err)
	}
}

func TestExecute_InvalidJSON(t *testing.T) {
	client := New("agy", 5*time.Second).WithRunner(func(_ context.Context, _ string, _ []string, _ string) ([]byte, []byte, error) {
		return []byte("not-json"), nil, nil
	})

	_, err := client.Execute(context.Background(), provider.AgentRequest{Prompt: "hello"})
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrUpstreamChanged {
		t.Fatalf("expected ErrUpstreamChanged, got %v", err)
	}
}

func TestExecute_PassesModelAndEffortFlags(t *testing.T) {
	var captured []string
	client := New("agy", 5*time.Second).
		WithModel("gemini-4-hydrogen-low").
		WithEffort("low").
		WithRunner(func(_ context.Context, _ string, args []string, _ string) ([]byte, []byte, error) {
			captured = append([]string(nil), args...)
			return []byte(`{"status":"SUCCESS","response":"ok"}`), nil, nil
		})

	if _, err := client.Execute(context.Background(), provider.AgentRequest{Prompt: "ping"}); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	joined := ""
	for _, a := range captured {
		joined += a + " "
	}

	if joined != "-p ping --output-format json --model gemini-4-hydrogen-low --effort low " {
		t.Fatalf("unexpected agy args: %q", joined)
	}
}

func TestQuota_ParsesUsageEnvelope(t *testing.T) {
	client := New("agy", 5*time.Second).WithRunner(func(_ context.Context, _ string, args []string, _ string) ([]byte, []byte, error) {
		if len(args) != 2 || args[0] != "usage" || args[1] != "--json" {
			t.Fatalf("unexpected args: %v", args)
		}
		return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.73,"reset_time":"2026-12-16T04:00:13Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.92,"reset_time":"2026-12-10T12:28:00Z"}]}]}}}`), nil, nil
	})

	snap, err := client.Quota(context.Background())
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if len(snap.Groups) != 1 || len(snap.Groups[0].Buckets) != 2 {
		t.Fatalf("unexpected quota snapshot: %+v", snap)
	}
	if snap.Groups[0].Buckets[0].RemainingFraction != 0.73 {
		t.Fatalf("expected 0.73 remaining fraction, got %v", snap.Groups[0].Buckets[0].RemainingFraction)
	}
}
