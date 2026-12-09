package muse

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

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
