package muse

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const masterKeyBytes = 32

type EncryptedStore struct {
	path string
	aead cipher.AEAD
	mu   sync.Mutex
}

func NewEncryptedStore(path string, masterKey []byte) (*EncryptedStore, error) {
	if len(masterKey) != masterKeyBytes {
		return nil, fmt.Errorf("muse session store requires a %d-byte master key, got %d", masterKeyBytes, len(masterKey))
	}

	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("init aes cipher: %w", err)
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init aes-gcm: %w", err)
	}

	return &EncryptedStore{
		path: path,
		aead: aead,
	}, nil
}

// LoadOrCreateMasterKey reads a 32-byte key from keyFilePath (or <dataDir>/master.key when empty).
// When the file does not exist yet, a new 32-byte random key is generated with 0600 permissions.
func LoadOrCreateMasterKey(keyFilePath, dataDir string) ([]byte, error) {
	target := strings.TrimSpace(keyFilePath)
	if target == "" {
		target = filepath.Join(dataDir, "master.key")
	}

	raw, err := os.ReadFile(target)
	if err == nil {
		return decodeMasterKey(raw)
	}

	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read master key file: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return nil, fmt.Errorf("create master key directory: %w", err)
	}

	key := make([]byte, masterKeyBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}

	encoded := hex.EncodeToString(key) + "\n"
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(encoded), 0o600); err != nil {
		return nil, fmt.Errorf("write temporary master key: %w", err)
	}

	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("commit master key file: %w", err)
	}

	return key, nil
}

func decodeMasterKey(raw []byte) ([]byte, error) {
	if len(raw) == masterKeyBytes {
		out := make([]byte, masterKeyBytes)
		copy(out, raw)
		return out, nil
	}

	trimmed := strings.TrimSpace(string(raw))
	if decodedHex, err := hex.DecodeString(trimmed); err == nil && len(decodedHex) == masterKeyBytes {
		return decodedHex, nil
	}

	if decodedB64, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(decodedB64) == masterKeyBytes {
		return decodedB64, nil
	}

	return nil, fmt.Errorf("invalid master key format: expected %d raw bytes, 64 hex chars, or base64", masterKeyBytes)
}

func (s *EncryptedStore) Load() ([]Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ciphertext, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) || len(ciphertext) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read encrypted muse sessions: %w", err)
	}

	nonceSize := s.aead.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, fmt.Errorf("corrupted muse session store: ciphertext too short")
	}

	plaintext, err := s.aead.Open(nil, ciphertext[:nonceSize], ciphertext[nonceSize:], nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt muse session store: %w", err)
	}

	var accounts []Account
	if err := json.Unmarshal(plaintext, &accounts); err != nil {
		return nil, fmt.Errorf("unmarshal muse session store: %w", err)
	}

	return accounts, nil
}

func (s *EncryptedStore) Save(accounts []Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	plaintext, err := json.Marshal(accounts)
	if err != nil {
		return fmt.Errorf("marshal muse accounts: %w", err)
	}

	nonce := make([]byte, s.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return fmt.Errorf("generate aes-gcm nonce: %w", err)
	}

	sealed := s.aead.Seal(nonce, nonce, plaintext, nil)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create muse session directory: %w", err)
	}

	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return fmt.Errorf("write encrypted muse sessions: %w", err)
	}

	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit encrypted muse sessions: %w", err)
	}

	return nil
}

// AccountPool manages persisted Muse accounts for single-owner usage with reconnection support.
type AccountPool struct {
	store    *EncryptedStore
	mu       sync.RWMutex
	accounts map[string]Account
	onRotate func(Account)
}

func NewAccountPool(store *EncryptedStore) (*AccountPool, error) {
	p := &AccountPool{
		store:    store,
		accounts: make(map[string]Account),
	}

	if store != nil {
		loaded, err := store.Load()
		if err != nil {
			return nil, err
		}

		for _, acc := range loaded {
			if acc.Meta == nil {
				acc.Meta = make(map[string]any)
			}
			p.accounts[acc.ID] = acc
		}
	}

	return p, nil
}

func (p *AccountPool) SetOnRotate(fn func(Account)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onRotate = fn
}

// UpsertImported creates or reconnects an account matching label (or the sole unlabeled account).
func (p *AccountPool) UpsertImported(label string, cookies map[string]string, expires map[string]int64, enabled bool, meta map[string]any) (Account, error) {
	p.mu.Lock()
	trimmedLabel := strings.TrimSpace(label)
	var target Account
	found := false

	for _, existing := range p.accounts {
		if existing.Label == trimmedLabel {
			target = existing
			found = true
			break
		}
	}

	if !found {
		target = NewAccount(trimmedLabel, cookies, expires, enabled)
	} else {
		fresh := NewAccount(trimmedLabel, cookies, expires, enabled)
		target.Cookies = fresh.Cookies
		target.CookieExpires = fresh.CookieExpires
		target.Enabled = enabled
		target.Status = StatusActive
		target.CooldownUntil = 0
		target.LastError = ""
	}

	if target.Meta == nil {
		target.Meta = make(map[string]any)
	}
	for k, v := range meta {
		target.Meta[k] = v
	}

	p.accounts[target.ID] = target
	snapshot := p.sortedLocked()
	rotateHook := p.onRotate
	p.mu.Unlock()

	if err := p.persistSnapshot(snapshot); err != nil {
		return Account{}, err
	}

	if rotateHook != nil {
		rotateHook(target)
	}

	return target, nil
}

func (p *AccountPool) Update(acc Account) error {
	p.mu.Lock()
	p.accounts[acc.ID] = acc
	snapshot := p.sortedLocked()
	p.mu.Unlock()

	return p.persistSnapshot(snapshot)
}

func (p *AccountPool) Get(id string) (Account, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	acc, ok := p.accounts[id]
	return acc, ok
}

func (p *AccountPool) All() []Account {
	p.mu.RLock()
	defer p.mu.RUnlock()

	return p.sortedLocked()
}

func (p *AccountPool) ListPublic() []PublicAccount {
	all := p.All()
	out := make([]PublicAccount, 0, len(all))
	for _, acc := range all {
		out = append(out, acc.Public())
	}

	return out
}

func (p *AccountPool) Delete(id string) (bool, error) {
	p.mu.Lock()
	_, exists := p.accounts[id]
	if !exists {
		p.mu.Unlock()
		return false, nil
	}

	delete(p.accounts, id)
	snapshot := p.sortedLocked()
	p.mu.Unlock()

	if err := p.persistSnapshot(snapshot); err != nil {
		return false, err
	}

	return true, nil
}

func (p *AccountPool) AcquireActive(now time.Time) (Account, error) {
	p.mu.Lock()
	var best *Account
	hasInvalid := false
	hasExpired := false
	hasCooling := false

	for _, acc := range p.accounts {
		if !acc.Enabled {
			continue
		}

		if acc.Status == StatusInvalid {
			hasInvalid = true
			continue
		}

		if len(acc.ExpiredEssentialCookies(now.Unix())) > 0 {
			hasExpired = true
			continue
		}

		if !acc.IsAvailable(now) {
			hasCooling = true
			continue
		}

		candidate := acc
		if best == nil || candidate.LastUsedAt < best.LastUsedAt {
			best = &candidate
		}
	}

	if best == nil {
		p.mu.Unlock()
		if hasInvalid || hasExpired {
			return Account{}, provider.NewError(providerName, provider.ErrAuthRequired, "muse session expired or invalid; reconnect via Chrome extension", nil)
		}
		if hasCooling {
			return Account{}, provider.NewError(providerName, provider.ErrQuotaExhausted, "muse account is cooling down after quota or transient error", nil)
		}
		return Account{}, provider.NewError(providerName, provider.ErrAuthRequired, "no muse account connected; import session via Chrome extension", nil)
	}

	best.LastUsedAt = now.Unix()
	p.accounts[best.ID] = *best
	snapshot := p.sortedLocked()
	p.mu.Unlock()

	_ = p.persistSnapshot(snapshot)
	return *best, nil
}

func (p *AccountPool) RecordOutcome(accountID string, opErr error) {
	p.mu.Lock()
	acc, ok := p.accounts[accountID]
	if !ok {
		p.mu.Unlock()
		return
	}

	now := time.Now().Unix()
	if opErr == nil {
		acc.SuccessCount++
		acc.LastError = ""
		if acc.Status == StatusCooling {
			acc.Status = StatusActive
			acc.CooldownUntil = 0
		}
	} else {
		acc.FailCount++
		acc.LastError = truncateString(opErr.Error(), 300)
		var pErr *provider.ProviderError
		if errors.As(opErr, &pErr) {
			switch pErr.Class {
			case provider.ErrAuthRequired:
				acc.Status = StatusInvalid
			case provider.ErrQuotaExhausted, provider.ErrRateLimited:
				acc.Status = StatusCooling
				acc.CooldownUntil = now + 1800
			}
		}
	}

	p.accounts[accountID] = acc
	snapshot := p.sortedLocked()
	p.mu.Unlock()

	_ = p.persistSnapshot(snapshot)
}

func (p *AccountPool) Stats(now time.Time) map[string]int {
	p.mu.RLock()
	defer p.mu.RUnlock()

	available := 0
	invalid := 0
	for _, acc := range p.accounts {
		if acc.Status == StatusInvalid || len(acc.ExpiredEssentialCookies(now.Unix())) > 0 {
			invalid++
			continue
		}
		if acc.IsAvailable(now) {
			available++
		}
	}

	return map[string]int{
		"total":     len(p.accounts),
		"available": available,
		"invalid":   invalid,
	}
}

func (p *AccountPool) sortedLocked() []Account {
	out := make([]Account, 0, len(p.accounts))
	for _, acc := range p.accounts {
		out = append(out, acc)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})

	return out
}

func (p *AccountPool) persistSnapshot(snapshot []Account) error {
	if p.store == nil {
		return nil
	}

	return p.store.Save(snapshot)
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}

	return s[:maxLen]
}
