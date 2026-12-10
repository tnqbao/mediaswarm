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
	"strings"
	"sync"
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
