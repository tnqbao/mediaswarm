// Portions adapted from https://github.com/www222fff/muse2api (MIT License, commit e316a463756422d078cd30e493306ed86247e3a9).
package muse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type AccountStatus string

const (
	StatusActive  AccountStatus = "active"
	StatusCooling AccountStatus = "cooling"
	StatusInvalid AccountStatus = "invalid"
)

var (
	essentialSessionCookies = []string{"hatch_sess", "hatch_native_auth_device"}
	expiryPriorityCookies   = []string{"hatch_vml", "hatch_sess", "hatch_native_auth_device"}
)

type Account struct {
	ID            string            `json:"id"`
	Label         string            `json:"label"`
	Enabled       bool              `json:"enabled"`
	Status        AccountStatus     `json:"status"`
	Cookies       map[string]string `json:"cookies"`
	CookieExpires map[string]int64  `json:"cookie_expires"`
	CreatedAt     int64             `json:"created_at"`
	LastUsedAt    int64             `json:"last_used_at"`
	CooldownUntil int64             `json:"cooldown_until"`
	LastError     string            `json:"last_error,omitempty"`
	SuccessCount  int               `json:"success_count"`
	FailCount     int               `json:"fail_count"`
	Meta          map[string]any    `json:"meta,omitempty"`
}

// PublicAccount is the sanitized view returned by administrative APIs and the Chrome extension.
// Raw cookie values are always masked and never serialized in plaintext.
type PublicAccount struct {
	ID            string            `json:"id"`
	Label         string            `json:"label"`
	Enabled       bool              `json:"enabled"`
	Status        AccountStatus     `json:"status"`
	Cookies       map[string]string `json:"cookies"`
	CookieExpires map[string]int64  `json:"cookie_expires"`
	CookieCount   int               `json:"cookie_count"`
	ExpiresAt     *int64            `json:"expires_at,omitempty"`
	CreatedAt     int64             `json:"created_at"`
	LastUsedAt    int64             `json:"last_used_at"`
	CooldownUntil int64             `json:"cooldown_until"`
	LastError     string            `json:"last_error,omitempty"`
	SuccessCount  int               `json:"success_count"`
	FailCount     int               `json:"fail_count"`
	Meta          map[string]any    `json:"meta,omitempty"`
}

func NewAccount(label string, cookies map[string]string, expires map[string]int64, enabled bool) Account {
	rawID := strings.ReplaceAll(uuid.NewString(), "-", "")
	cleanCookies := make(map[string]string, len(cookies))
	for k, v := range cookies {
		if trimmedKey, trimmedVal := strings.TrimSpace(k), strings.TrimSpace(v); trimmedKey != "" && trimmedVal != "" {
			cleanCookies[trimmedKey] = trimmedVal
		}
	}

	cleanExpires := make(map[string]int64, len(expires))
	for k, exp := range expires {
		if _, ok := cleanCookies[k]; ok && exp > 0 {
			cleanExpires[k] = exp
		}
	}

	return Account{
		ID:            "acc_" + rawID[:10],
		Label:         strings.TrimSpace(label),
		Enabled:       enabled,
		Status:        StatusActive,
		Cookies:       cleanCookies,
		CookieExpires: cleanExpires,
		CreatedAt:     time.Now().Unix(),
		Meta:          make(map[string]any),
	}
}

func (a Account) IsAvailable(now time.Time) bool {
	if !a.Enabled || a.Status == StatusInvalid {
		return false
	}

	if len(a.ExpiredEssentialCookies(now.Unix())) > 0 {
		return false
	}

	if a.Status == StatusCooling {
		return now.Unix() >= a.CooldownUntil
	}

	return true
}

func (a Account) EarliestExpiry() *int64 {
	var earliest int64 = math.MaxInt64
	found := false

	for _, name := range expiryPriorityCookies {
		exp, ok := a.CookieExpires[name]
		if ok && exp > 0 && exp < earliest {
			earliest = exp
			found = true
		}
	}

	if !found {
		for _, exp := range a.CookieExpires {
			if exp > 0 && exp < earliest {
				earliest = exp
				found = true
			}
		}
	}

	if !found {
		return nil
	}

	return &earliest
}

func (a Account) ExpiredEssentialCookies(nowUnix int64) []string {
	var expired []string
	checkList := []string{"hatch_sess", "hatch_native_auth_device", "hatch_vml"}
	for _, name := range checkList {
		if a.Cookies[name] == "" {
			continue
		}

		exp, ok := a.CookieExpires[name]
		if ok && exp > 0 && exp <= nowUnix {
			expired = append(expired, name)
		}
	}

	return expired
}

func (a Account) Public() PublicAccount {
	masked := make(map[string]string, len(a.Cookies))
	for k, v := range a.Cookies {
		masked[k] = maskSecret(v)
	}

	expiresCopy := make(map[string]int64, len(a.CookieExpires))
	for k, v := range a.CookieExpires {
		expiresCopy[k] = v
	}

	metaCopy := make(map[string]any, len(a.Meta))
	for k, v := range a.Meta {
		metaCopy[k] = v
	}

	return PublicAccount{
		ID:            a.ID,
		Label:         a.Label,
		Enabled:       a.Enabled,
		Status:        a.Status,
		Cookies:       masked,
		CookieExpires: expiresCopy,
		CookieCount:   len(a.Cookies),
		ExpiresAt:     a.EarliestExpiry(),
		CreatedAt:     a.CreatedAt,
		LastUsedAt:    a.LastUsedAt,
		CooldownUntil: a.CooldownUntil,
		LastError:     a.LastError,
		SuccessCount:  a.SuccessCount,
		FailCount:     a.FailCount,
		Meta:          metaCopy,
	}
}

func MissingSessionCookies(cookies map[string]string) []string {
	var missing []string
	for _, name := range essentialSessionCookies {
		if strings.TrimSpace(cookies[name]) == "" {
			missing = append(missing, name)
		}
	}

	return missing
}

// ParseCookiesInput normalizes the three cookie payload formats supported by muse2api:
// 1. JSON object {"name": "value"} (sent by the muse2api Chrome extension)
// 2. Raw "Cookie" header string "a=1; b=2"
// 3. Cookie-export JSON array [{"name": "...", "value": "...", "expirationDate": 1700000000}]
func ParseCookiesInput(raw json.RawMessage) (map[string]string, map[string]int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil, provider.NewError(providerName, provider.ErrInvalidInput, "cookies payload is required", nil)
	}

	switch trimmed[0] {
	case '{':
		var dict map[string]string
		if err := json.Unmarshal(trimmed, &dict); err != nil {
			return nil, nil, provider.NewError(providerName, provider.ErrInvalidInput, "invalid cookies object", nil)
		}
		return cleanCookieMap(dict), map[string]int64{}, nil

	case '"':
		var header string
		if err := json.Unmarshal(trimmed, &header); err != nil {
			return nil, nil, provider.NewError(providerName, provider.ErrInvalidInput, "invalid cookies header string", nil)
		}
		return parseCookieHeaderString(header), map[string]int64{}, nil

	case '[':
		return parseCookieExportList(trimmed)

	default:
		return nil, nil, provider.NewError(providerName, provider.ErrInvalidInput, "cookies must be an object, Cookie header string, or cookie-export list", nil)
	}
}

func cleanCookieMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		name := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if name != "" && val != "" {
			out[name] = val
		}
	}

	return out
}

func parseCookieHeaderString(header string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(header, ";") {
		trimmed := strings.TrimSpace(part)
		name, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}

		name = strings.TrimSpace(name)
		val = strings.TrimSpace(val)
		if name != "" && val != "" {
			out[name] = val
		}
	}

	return out
}

func parseCookieExportList(raw []byte) (map[string]string, map[string]int64, error) {
	var entries []struct {
		Name           string   `json:"name"`
		Value          string   `json:"value"`
		ExpirationDate *float64 `json:"expirationDate"`
	}

	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, nil, provider.NewError(providerName, provider.ErrInvalidInput, "invalid cookie-export list", nil)
	}

	cookies := make(map[string]string, len(entries))
	expires := make(map[string]int64, len(entries))
	for i, e := range entries {
		name := strings.TrimSpace(e.Name)
		if name == "" {
			return nil, nil, provider.NewError(providerName, provider.ErrInvalidInput, fmt.Sprintf("cookies[%d] is missing name", i), nil)
		}

		val := strings.TrimSpace(e.Value)
		if val == "" {
			continue
		}

		cookies[name] = val
		if e.ExpirationDate != nil && *e.ExpirationDate > 0 {
			expires[name] = int64(*e.ExpirationDate)
		}
	}

	return cookies, expires, nil
}

func maskSecret(value string) string {
	if len(value) <= 8 {
		return "***"
	}

	return value[:4] + "..." + value[len(value)-4:]
}
