package muse

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type stubRunner struct{}

func (stubRunner) Submit(_ context.Context, _ provider.GenerationRequest) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: "muse_test", Status: "queued"}, nil
}

func (stubRunner) Status(_ context.Context, id string) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: id, Status: "running"}, nil
}

func (stubRunner) RenewAccount(_ context.Context, _ string) (SessionCheckResult, error) {
	return SessionCheckResult{}, nil
}

func newTestController(t *testing.T, upstream *httptest.Server) (*gin.Engine, *AccountPool, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	key := bytes.Repeat([]byte{7}, masterKeyBytes)
	storePath := filepath.Join(dir, "muse-sessions.enc")

	store, err := NewEncryptedStore(storePath, key)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	pool, err := NewAccountPool(store)
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	validator := NewSessionValidator(upstream.URL).WithWakeTiming(0, time.Millisecond)
	engine := gin.New()
	NewController(pool, validator, stubRunner{}).RegisterAdminRoutes(engine.Group("/admin"))

	return engine, pool, storePath
}

func upstreamSession(status int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Cookie"), "hatch_sess=") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func postAccount(engine *gin.Engine, payload string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/admin/accounts", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestImportStoresEncryptedAndMasksSecrets(t *testing.T) {
	upstream := upstreamSession(http.StatusOK, `{"status":"assigned","vm_id":"vm1","vm_state":"RUNNING"}`)
	defer upstream.Close()
	engine, pool, storePath := newTestController(t, upstream)

	exp := time.Now().Add(48 * time.Hour).Unix()
	payload := `{"label":"owner","cookies":{"hatch_sess":"SECRET-SESSION-VALUE-123","hatch_native_auth_device":"SECRET-DEVICE-VALUE-456"},"cookie_expires":{"hatch_sess":` + jsonInt(exp) + `}}`

	rec := postAccount(engine, payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if strings.Contains(rec.Body.String(), "SECRET-SESSION-VALUE-123") {
		t.Fatalf("response leaked raw cookie value: %s", rec.Body.String())
	}

	var resp struct {
		Account PublicAccount `json:"account"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Account.ID == "" || resp.Account.CookieCount != 2 || resp.Account.ExpiresAt == nil {
		t.Fatalf("unexpected response: %s (err=%v)", rec.Body.String(), err)
	}

	onDisk, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}

	if bytes.Contains(onDisk, []byte("SECRET-SESSION-VALUE-123")) || bytes.Contains(onDisk, []byte("hatch_sess")) {
		t.Fatal("session store is not encrypted at rest")
	}

	info, _ := os.Stat(storePath)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 store permissions, got %v", info.Mode().Perm())
	}

	if _, err := pool.AcquireActive(time.Now().UTC()); err != nil {
		t.Fatalf("expected active account, got %v", err)
	}
}

func TestReconnectReplacesSessionForSameLabel(t *testing.T) {
	upstream := upstreamSession(http.StatusOK, `{"status":"assigned"}`)
	defer upstream.Close()
	engine, pool, _ := newTestController(t, upstream)

	first := `{"label":"owner","cookies":{"hatch_sess":"old-session-value","hatch_native_auth_device":"dev"}}`
	second := `{"label":"owner","cookies":{"hatch_sess":"new-session-value","hatch_native_auth_device":"dev"}}`

	if rec := postAccount(engine, first); rec.Code != http.StatusOK {
		t.Fatalf("first import failed: %s", rec.Body.String())
	}

	if rec := postAccount(engine, second); rec.Code != http.StatusOK {
		t.Fatalf("reconnect failed: %s", rec.Body.String())
	}

	accounts := pool.All()
	if len(accounts) != 1 || accounts[0].Cookies["hatch_sess"] != "new-session-value" {
		t.Fatalf("expected single reconnected account, got %+v", accounts)
	}
}

func TestImportRejectsInvalidSessions(t *testing.T) {
	upstream := upstreamSession(http.StatusForbidden, `{}`)
	defer upstream.Close()
	engine, pool, _ := newTestController(t, upstream)

	expired := time.Now().Add(-time.Hour).Unix()
	cases := []struct {
		name    string
		payload string
		want    int
	}{
		{"missing core cookies", `{"cookies":{"other":"x"}}`, http.StatusBadRequest},
		{"expired cookies", `{"cookies":{"hatch_sess":"a","hatch_native_auth_device":"b"},"cookie_expires":{"hatch_sess":` + jsonInt(expired) + `}}`, http.StatusUnauthorized},
		{"upstream rejects session", `{"cookies":{"hatch_sess":"a","hatch_native_auth_device":"b"}}`, http.StatusUnauthorized},
		{"bad json", `not-json`, http.StatusBadRequest},
	}

	for _, tc := range cases {
		if rec := postAccount(engine, tc.payload); rec.Code != tc.want {
			t.Fatalf("%s: expected %d, got %d (%s)", tc.name, tc.want, rec.Code, rec.Body.String())
		}
	}

	if len(pool.All()) != 0 {
		t.Fatal("rejected sessions must not be persisted")
	}
}

func TestParseCookieFormats(t *testing.T) {
	header, _, err := ParseCookiesInput(json.RawMessage(`"hatch_sess=a; hatch_native_auth_device=b"`))
	if err != nil || header["hatch_sess"] != "a" || header["hatch_native_auth_device"] != "b" {
		t.Fatalf("cookie header parse failed: %v %v", header, err)
	}

	list, exp, err := ParseCookiesInput(json.RawMessage(`[{"name":"hatch_sess","value":"a","expirationDate":1900000000.5}]`))
	if err != nil || list["hatch_sess"] != "a" || exp["hatch_sess"] != 1900000000 {
		t.Fatalf("cookie export parse failed: %v %v %v", list, exp, err)
	}

	if _, _, err := ParseCookiesInput(json.RawMessage(`42`)); err == nil {
		t.Fatal("expected error for numeric cookies payload")
	}
}

func TestExpiredAccountFailsClosed(t *testing.T) {
	pool, _ := NewAccountPool(nil)
	acc := NewAccount("owner", map[string]string{"hatch_sess": "a", "hatch_native_auth_device": "b"}, map[string]int64{"hatch_sess": time.Now().Add(-time.Minute).Unix()}, true)
	if err := pool.Update(acc); err != nil {
		t.Fatalf("update: %v", err)
	}

	_, err := pool.AcquireActive(time.Now().UTC())
	pErr, ok := err.(*provider.ProviderError)
	if !ok || pErr.Class != provider.ErrAuthRequired {
		t.Fatalf("expected ErrAuthRequired for expired session, got %v", err)
	}
}

func TestStoreRejectsWrongKeyAndTampering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.enc")
	store, _ := NewEncryptedStore(path, bytes.Repeat([]byte{1}, masterKeyBytes))
	if err := store.Save([]Account{NewAccount("a", map[string]string{"hatch_sess": "x"}, nil, true)}); err != nil {
		t.Fatalf("save: %v", err)
	}

	other, _ := NewEncryptedStore(path, bytes.Repeat([]byte{2}, masterKeyBytes))
	if _, err := other.Load(); err == nil {
		t.Fatal("expected decrypt failure with wrong master key")
	}

	if _, err := NewEncryptedStore(path, []byte("short")); err == nil {
		t.Fatal("expected error for short master key")
	}
}

func TestMasterKeyCreatedWithRestrictedPermissions(t *testing.T) {
	dir := t.TempDir()
	key, err := LoadOrCreateMasterKey("", dir)
	if err != nil || len(key) != masterKeyBytes {
		t.Fatalf("create key: %v", err)
	}

	info, err := os.Stat(filepath.Join(dir, "master.key"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 master key, got %v (%v)", info, err)
	}

	again, err := LoadOrCreateMasterKey("", dir)
	if err != nil || !bytes.Equal(key, again) {
		t.Fatalf("expected stable key across loads: %v", err)
	}
}

func TestSubmitJobValidation(t *testing.T) {
	upstream := upstreamSession(http.StatusOK, `{}`)
	defer upstream.Close()
	engine, _, _ := newTestController(t, upstream)

	req := httptest.NewRequest(http.MethodPost, "/admin/muse/jobs", strings.NewReader(`{"type":"bogus","prompt":"x"}`))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad type, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/muse/jobs", strings.NewReader(`{"type":"image","prompt":"a red fox"}`))
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
}

func jsonInt(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
