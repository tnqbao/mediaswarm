package budget

import "errors"

const (
	ScopeCompany = "company"
	ScopeChannel = "channel"

	StatusReserved = "reserved"
	StatusSettled  = "settled"
	StatusReleased = "released"
	StatusUnknown  = "unknown"
)

var (
	ErrBudgetExceeded = errors.New("daily budget limit exceeded")
	ErrInvalidLimit   = errors.New("invalid budget limit configuration")
)

type Limit struct {
	ID         string `json:"id"`
	ScopeType  string `json:"scope_type"`
	ScopeID    string `json:"scope_id"`
	Provider   string `json:"provider"`
	Operation  string `json:"operation"`
	DailyLimit int    `json:"daily_limit"`
	UpdatedAt  string `json:"updated_at"`
}

type UpsertLimitInput struct {
	ScopeType  string `json:"scope_type"`
	ScopeID    string `json:"scope_id"`
	Provider   string `json:"provider"`
	Operation  string `json:"operation"`
	DailyLimit int    `json:"daily_limit"`
}

type UsageRecord struct {
	ID             string   `json:"id"`
	Provider       string   `json:"provider"`
	TaskID         *string  `json:"task_id,omitempty"`
	ChannelID      string   `json:"channel_id,omitempty"`
	OperationKey   string   `json:"operation_key,omitempty"`
	UsageType      string   `json:"usage_type"`
	ObservedAmount *float64 `json:"observed_amount"`
	Unit           string   `json:"unit"`
	RecordedAt     string   `json:"recorded_at"`
}
