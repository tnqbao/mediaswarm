package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	providerName   = "antigravity"
	maxOutputBytes = 2 << 20 // 2 MB
	defaultTimeout = 2 * time.Minute
)

type RunnerFunc func(ctx context.Context, bin string, args []string, workDir string) (stdout, stderr []byte, err error)

type Client struct {
	bin     string
	timeout time.Duration
	runner  RunnerFunc
}

func New(bin string, timeout time.Duration) *Client {
	if bin == "" {
		bin = "agy"
	}

	if timeout <= 0 {
		timeout = defaultTimeout
	}

	return &Client{
		bin:     bin,
		timeout: timeout,
		runner:  defaultRunner,
	}
}

func (c *Client) WithRunner(runner RunnerFunc) *Client {
	c.runner = runner
	return c
}

func (c *Client) Health(ctx context.Context) (provider.ProviderHealth, error) {
	health := provider.ProviderHealth{
		Provider:     providerName,
		Capabilities: map[string]bool{"headless_exec": false},
		CheckedAt:    time.Now().UTC(),
	}

	if _, err := exec.LookPath(c.bin); err != nil {
		health.Readiness = provider.ReadinessNotConfigured
		health.Message = "agy binary not found in PATH"
		return health, nil
	}

	health.Readiness = provider.ReadinessAuthRequired
	health.Message = "binary installed; run live smoke test to verify Google AI Pro session"
	return health, nil
}

func (c *Client) Execute(ctx context.Context, req provider.AgentRequest) (provider.AgentResult, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return provider.AgentResult{}, provider.NewError(providerName, provider.ErrInvalidInput, "prompt is required", nil)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = c.timeout
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	started := time.Now()
	args := []string{"-p", req.Prompt, "--output-format", "json"}

	stdout, stderr, err := c.runner(execCtx, c.bin, args, req.WorkDir)
	duration := time.Since(started)

	if err != nil {
		return provider.AgentResult{}, classifyError(execCtx, err, stdout, stderr)
	}

	trimmed := bytes.TrimSpace(stdout)
	if strings.Contains(strings.ToLower(string(trimmed)), "authentication required") {
		return provider.AgentResult{}, provider.NewError(providerName, provider.ErrAuthRequired, "agy authentication required", nil)
	}
	if !json.Valid(trimmed) {
		return provider.AgentResult{}, provider.NewError(providerName, provider.ErrUpstreamChanged, "agy returned non-JSON output", nil)
	}

	return provider.AgentResult{
		RawJSON:  trimmed,
		Text:     extractText(trimmed),
		Duration: duration,
	}, nil
}

func defaultRunner(ctx context.Context, bin string, args []string, workDir string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}

	var stdout, stderr limitedBuffer
	stdout.limit = maxOutputBytes
	stderr.limit = maxOutputBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}

func classifyError(ctx context.Context, err error, stdout, stderr []byte) error {
	combined := strings.ToLower(string(stdout) + "\n" + string(stderr))
	if strings.Contains(combined, "authentication required") || strings.Contains(combined, "login") || strings.Contains(combined, "unauthorized") {
		return provider.NewError(providerName, provider.ErrAuthRequired, "agy authentication required", err)
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.Canceled) {
		return provider.NewError(providerName, provider.ErrTemporary, "agy execution timed out or cancelled", ctx.Err())
	}

	if strings.Contains(combined, "quota") || strings.Contains(combined, "limit") {
		return provider.NewError(providerName, provider.ErrQuotaExhausted, "agy quota or rate limit reached", err)
	}

	return provider.NewError(providerName, provider.ErrTemporary, "agy execution failed", err)
}

func extractText(raw []byte) string {
	var envelope struct {
		Result  string `json:"result"`
		Content string `json:"content"`
		Text    string `json:"text"`
	}

	if err := json.Unmarshal(raw, &envelope); err != nil {
		return string(raw)
	}

	if envelope.Result != "" {
		return envelope.Result
	}

	if envelope.Content != "" {
		return envelope.Content
	}

	if envelope.Text != "" {
		return envelope.Text
	}

	return string(raw)
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len() >= l.limit {
		return len(p), nil
	}

	remaining := l.limit - l.buf.Len()
	if len(p) > remaining {
		p = p[:remaining]
	}

	_, err := l.buf.Write(p)
	return len(p), err
}
