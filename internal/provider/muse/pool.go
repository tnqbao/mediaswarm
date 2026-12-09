package muse

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const quotaCooldownSeconds = 1800

// AccountPool manages persisted Muse accounts for single-owner usage with reconnection support.
type AccountPool struct {
	store    *EncryptedStore
	mu       sync.RWMutex
	accounts map[string]Account
}

func NewAccountPool(store *EncryptedStore) (*AccountPool, error) {
	pool := &AccountPool{
		store:    store,
		accounts: make(map[string]Account),
	}

	if store == nil {
		return pool, nil
	}

	loaded, err := store.Load()
	if err != nil {
		return nil, err
	}

	for _, acc := range loaded {
		if acc.Meta == nil {
			acc.Meta = make(map[string]any)
		}
		pool.accounts[acc.ID] = acc
	}

	return pool, nil
}

// UpsertImported creates an account, or reconnects the existing account with the same label.
func (p *AccountPool) UpsertImported(label string, cookies map[string]string, expires map[string]int64, enabled bool, meta map[string]any) (Account, error) {
	p.mu.Lock()
	target := p.reconnectOrCreateLocked(strings.TrimSpace(label), cookies, expires, enabled)
	for k, v := range meta {
		target.Meta[k] = v
	}

	p.accounts[target.ID] = target
	snapshot := p.sortedLocked()
	p.mu.Unlock()

	if err := p.persistSnapshot(snapshot); err != nil {
		return Account{}, err
	}

	return target, nil
}

func (p *AccountPool) reconnectOrCreateLocked(label string, cookies map[string]string, expires map[string]int64, enabled bool) Account {
	fresh := NewAccount(label, cookies, expires, enabled)

	existing, found := p.findByLabelLocked(label)
	if !found {
		return fresh
	}

	existing.Cookies = fresh.Cookies
	existing.CookieExpires = fresh.CookieExpires
	existing.Enabled = enabled
	existing.Status = StatusActive
	existing.CooldownUntil = 0
	existing.LastError = ""
	if existing.Meta == nil {
		existing.Meta = make(map[string]any)
	}

	return existing
}

func (p *AccountPool) findByLabelLocked(label string) (Account, bool) {
	for _, acc := range p.accounts {
		if acc.Label == label {
			return acc, true
		}
	}

	return Account{}, false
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
	if _, exists := p.accounts[id]; !exists {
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

// AcquireActive returns the least recently used usable account, or a classified error
// explaining why none is usable (reconnect required, cooling down, or not connected).
func (p *AccountPool) AcquireActive(now time.Time) (Account, error) {
	p.mu.Lock()
	best, blocked := p.pickLeastRecentlyUsedLocked(now)
	if best == nil {
		p.mu.Unlock()
		return Account{}, blockedError(blocked)
	}

	best.LastUsedAt = now.Unix()
	p.accounts[best.ID] = *best
	snapshot := p.sortedLocked()
	p.mu.Unlock()

	_ = p.persistSnapshot(snapshot)
	return *best, nil
}

type blockReason int

const (
	blockNone blockReason = iota
	blockCooling
	blockReconnect
)

func (p *AccountPool) pickLeastRecentlyUsedLocked(now time.Time) (*Account, blockReason) {
	var best *Account
	reason := blockNone

	for _, acc := range p.accounts {
		if !acc.Enabled {
			continue
		}

		if acc.Status == StatusInvalid || len(acc.ExpiredEssentialCookies(now.Unix())) > 0 {
			reason = blockReconnect
			continue
		}

		if !acc.IsAvailable(now) {
			if reason == blockNone {
				reason = blockCooling
			}
			continue
		}

		candidate := acc
		if best == nil || candidate.LastUsedAt < best.LastUsedAt {
			best = &candidate
		}
	}

	return best, reason
}

func blockedError(reason blockReason) error {
	switch reason {
	case blockReconnect:
		return provider.NewError(providerName, provider.ErrAuthRequired, "muse session expired or invalid; reconnect via Chrome extension", nil)
	case blockCooling:
		return provider.NewError(providerName, provider.ErrQuotaExhausted, "muse account is cooling down after quota or transient error", nil)
	default:
		return provider.NewError(providerName, provider.ErrAuthRequired, "no muse account connected; import session via Chrome extension", nil)
	}
}

func (p *AccountPool) RecordOutcome(accountID string, opErr error) {
	p.mu.Lock()
	acc, ok := p.accounts[accountID]
	if !ok {
		p.mu.Unlock()
		return
	}

	applyOutcome(&acc, opErr, time.Now().Unix())
	p.accounts[accountID] = acc
	snapshot := p.sortedLocked()
	p.mu.Unlock()

	_ = p.persistSnapshot(snapshot)
}

func applyOutcome(acc *Account, opErr error, nowUnix int64) {
	if opErr == nil {
		acc.SuccessCount++
		acc.LastError = ""
		if acc.Status == StatusCooling {
			acc.Status = StatusActive
			acc.CooldownUntil = 0
		}
		return
	}

	acc.FailCount++
	acc.LastError = truncateString(opErr.Error(), 300)

	var pErr *provider.ProviderError
	if !errors.As(opErr, &pErr) {
		return
	}

	switch pErr.Class {
	case provider.ErrAuthRequired:
		acc.Status = StatusInvalid
	case provider.ErrQuotaExhausted, provider.ErrRateLimited:
		acc.Status = StatusCooling
		acc.CooldownUntil = nowUnix + quotaCooldownSeconds
	}
}

func (p *AccountPool) Stats(now time.Time) map[string]int {
	p.mu.RLock()
	defer p.mu.RUnlock()

	available, invalid := 0, 0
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
