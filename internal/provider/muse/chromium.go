// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var chromiumCandidates = []string{
	"chromium",
	"chromium-browser",
	"google-chrome",
	"google-chrome-stable",
	"/usr/bin/chromium",
	"/snap/bin/chromium",
}

func FindChromium(configured string) (string, error) {
	var list []string
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		list = append(list, trimmed)
	}
	list = append(list, chromiumCandidates...)

	for _, cand := range list {
		if filepath.IsAbs(cand) {
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand, nil
			}
			continue
		}

		if resolved, err := exec.LookPath(cand); err == nil {
			return resolved, nil
		}
	}

	return "", errors.New("chromium binary not found; install chromium or set MEDIASWARM_CHROME_BIN")
}

type ChromiumRunner struct {
	configuredBin string
	port          int
	profileDir    string
	noSandbox     bool
	httpClient    *http.Client

	mu      sync.Mutex
	cmd     *exec.Cmd
	logFile *os.File
	exited  chan struct{}
}

func NewChromiumRunner(configuredBin string, port int, profileDir string, noSandbox bool) *ChromiumRunner {
	if port <= 0 {
		port = 19210
	}

	transport := &http.Transport{Proxy: nil}
	return &ChromiumRunner{
		configuredBin: configuredBin,
		port:          port,
		profileDir:    profileDir,
		noSandbox:     noSandbox,
		httpClient:    &http.Client{Timeout: 2 * time.Second, Transport: transport},
	}
}

func (r *ChromiumRunner) Port() int {
	return r.port
}

func (r *ChromiumRunner) EnsureStarted(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if wsURL := r.queryBrowserWS(ctx); wsURL != "" {
		return wsURL, nil
	}

	r.stopLocked()

	exe, err := FindChromium(r.configuredBin)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(r.profileDir, 0o700); err != nil {
		return "", fmt.Errorf("create chromium profile directory: %w", err)
	}

	for _, lockName := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		_ = os.Remove(filepath.Join(r.profileDir, lockName))
	}

	if portOccupied(r.port) {
		return "", fmt.Errorf("chromium local cdp port %d is already in use", r.port)
	}

	logPath := filepath.Join(filepath.Dir(r.profileDir), "chromium-output.log")
	logHandle, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", fmt.Errorf("open chromium log: %w", err)
	}

	args := r.buildArgs()
	cmd := exec.Command(exe, args...)
	cmd.Stdout = logHandle
	cmd.Stderr = logHandle

	if err := cmd.Start(); err != nil {
		_ = logHandle.Close()
		return "", fmt.Errorf("start headless chromium: %w", err)
	}

	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()

	r.cmd = cmd
	r.logFile = logHandle
	r.exited = exited

	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if wsURL := r.queryBrowserWS(ctx); wsURL != "" {
			return wsURL, nil
		}

		select {
		case <-exited:
			r.stopLocked()
			return "", fmt.Errorf("headless chromium exited before exposing CDP endpoint (see %s)", logPath)
		case <-ctx.Done():
			r.stopLocked()
			return "", ctx.Err()
		case <-time.After(350 * time.Millisecond):
		}
	}

	r.stopLocked()
	return "", fmt.Errorf("timed out waiting for headless chromium CDP endpoint on 127.0.0.1:%d", r.port)
}

func (r *ChromiumRunner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopLocked()
}

func (r *ChromiumRunner) stopLocked() {
	if r.cmd != nil && r.cmd.Process != nil {
		_ = r.cmd.Process.Signal(os.Interrupt)
		if r.exited != nil {
			select {
			case <-r.exited:
			case <-time.After(5 * time.Second):
				_ = r.cmd.Process.Kill()
				<-r.exited
			}
		}
	}

	r.cmd = nil
	r.exited = nil
	if r.logFile != nil {
		_ = r.logFile.Close()
		r.logFile = nil
	}
}

func (r *ChromiumRunner) buildArgs() []string {
	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--remote-debugging-address=127.0.0.1",
		fmt.Sprintf("--remote-debugging-port=%d", r.port),
		"--remote-allow-origins=*",
		fmt.Sprintf("--user-data-dir=%s", r.profileDir),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-dev-shm-usage",
		"--disable-background-networking",
		"--autoplay-policy=no-user-gesture-required",
		"--window-size=1440,2200",
	}

	if r.noSandbox || os.Geteuid() == 0 {
		args = append(args, "--no-sandbox")
	}

	args = append(args, "about:blank")
	return args
}

func (r *ChromiumRunner) queryBrowserWS(ctx context.Context) string {
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/json/version", r.port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ""
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return ""
	}

	var parsed struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return ""
	}

	return strings.TrimSpace(parsed.WebSocketDebuggerURL)
}

func portOccupied(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}

	_ = ln.Close()
	return false
}
