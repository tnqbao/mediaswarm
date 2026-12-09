package antigravity

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

func TestExecute_Success(t *testing.T) {
	client := New("agy", 5*time.Second).WithRunner(func(_ context.Context, _ string, args []string, _ string) ([]byte, []byte, error) {
		if len(args) != 4 || args[0] != "-p" || args[2] != "--output-format" || args[3] != "json" {
			t.Fatalf("unexpected args: %v", args)
		}

		return []byte(`{"result":"ok"}`), nil, nil
	})

	res, err := client.Execute(context.Background(), provider.AgentRequest{Prompt: "hello"})
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}

	if res.Text != "ok" {
		t.Fatalf("expected text 'ok', got %q", res.Text)
	}
}

func TestExecute_AuthRequiredAndTimeout(t *testing.T) {
	authClient := New("agy", 5*time.Second).WithRunner(func(_ context.Context, _ string, _ []string, _ string) ([]byte, []byte, error) {
		return nil, []byte("Please login first: unauthorized"), errors.New("exit status 1")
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
