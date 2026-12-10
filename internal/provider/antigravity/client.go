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
	model   string
	effort  string
	timeout time.Duration
	runner  RunnerFunc
}

type agyEnvelope struct {
	ConversationID  string               `json:"conversation_id"`
	Status          string               `json:"status"`
	Response        string               `json:"response"`
	DurationSeconds float64              `json:"duration_seconds"`
	NumTurns        int                  `json:"num_turns"`
	Usage           *provider.AgentUsage `json:"usage"`
	Error           string               `json:"error"`
	Result          string               `json:"result"`
	Content         string               `json:"content"`
	Text            string               `json:"text"`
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

func (c *Client) WithModel(model string) *Client {
	c.model = strings.TrimSpace(model)
	return c
}

func (c *Client) WithEffort(effort string) *Client {
	c.effort = strings.TrimSpace(effort)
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

	health.Capabilities["headless_exec"] = true
	health.Readiness = provider.ReadinessReady
	health.Message = "agy binary available in PATH; headless execution requires active Google AI Pro session"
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

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.model
	}
	if model != "" {
		args = append(args, "--model", model)
	}

	effort := strings.TrimSpace(req.Effort)
	if effort == "" {
		effort = c.effort
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}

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

	return parseEnvelope(trimmed, duration)
}

type QuotaBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window"`
	RemainingFraction float64 `json:"remaining_fraction"`
	ResetTime         string  `json:"reset_time,omitempty"`
}

type QuotaGroup struct {
	Name    string        `json:"name"`
	Buckets []QuotaBucket `json:"buckets"`
}

type QuotaSnapshot struct {
	Groups    []QuotaGroup
	FetchedAt time.Time
}

// Quota queries the Antigravity CLI (`agy usage --json`) for the account's live quota buckets.
func (c *Client) Quota(ctx context.Context) (QuotaSnapshot, error) {
	execCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	stdout, stderr, err := c.runner(execCtx, c.bin, []string{"usage", "--json"}, "")
	if err != nil {
		return QuotaSnapshot{}, classifyError(execCtx, err, stdout, stderr)
	}

	trimmed := bytes.TrimSpace(stdout)
	var env struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Command struct {
			Data struct {
				Groups []QuotaGroup `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return QuotaSnapshot{}, provider.NewError(providerName, provider.ErrUpstreamChanged, "invalid agy usage JSON", err)
	}

	if env.Status != "" && !strings.EqualFold(env.Status, "SUCCESS") {
		return QuotaSnapshot{}, classifyTextFailure(firstNonEmpty(env.Error, "agy usage returned "+env.Status))
	}

	return QuotaSnapshot{
		Groups:    env.Command.Data.Groups,
		FetchedAt: time.Now().UTC(),
	}, nil
}

func parseEnvelope(raw []byte, measuredDuration time.Duration) (provider.AgentResult, error) {
	var env agyEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return provider.AgentResult{
			RawJSON:  raw,
			Text:     string(raw),
			Duration: measuredDuration,
		}, nil
	}

	if env.Status != "" && !strings.EqualFold(env.Status, "SUCCESS") {
		msg := firstNonEmpty(env.Error, env.Response, "agy returned non-success status: "+env.Status)
		return provider.AgentResult{}, classifyTextFailure(msg)
	}

	text := firstNonEmpty(env.Response, env.Result, env.Content, env.Text)
	if text == "" {
		text = string(raw)
	}

	duration := measuredDuration
	if env.DurationSeconds > 0 {
		duration = time.Duration(env.DurationSeconds * float64(time.Second))
	}

	return provider.AgentResult{
		ConversationID: env.ConversationID,
		Status:         env.Status,
		NumTurns:       env.NumTurns,
		Usage:          env.Usage,
		RawJSON:        raw,
		Text:           stripCodeFences(text),
		Duration:       duration,
	}, nil
}

func classifyTextFailure(msg string) error {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "authentication required") || strings.Contains(lower, "login") || strings.Contains(lower, "unauthorized") {
		return provider.NewError(providerName, provider.ErrAuthRequired, msg, nil)
	}

	if strings.Contains(lower, "quota") || strings.Contains(lower, "limit") {
		return provider.NewError(providerName, provider.ErrQuotaExhausted, msg, nil)
	}

	return provider.NewError(providerName, provider.ErrTemporary, msg, nil)
}

func stripCodeFences(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") || !strings.HasSuffix(trimmed, "```") {
		return trimmed
	}

	newlineIdx := strings.IndexByte(trimmed, '\n')
	if newlineIdx == -1 {
		return trimmed
	}

	inner := trimmed[newlineIdx+1 : len(trimmed)-3]
	return strings.TrimSpace(inner)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}

	return ""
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
