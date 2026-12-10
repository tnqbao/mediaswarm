package analytics

import "errors"

const (
	RecStatusPending          = "pending"
	RecStatusNoRecommendation = "no_recommendation"
	RecStatusApproved         = "approved"
	RecStatusRejected         = "rejected"

	PlanStatusPending  = "pending"
	PlanStatusApproved = "approved"
	PlanStatusRejected = "rejected"
	PlanStatusApplied  = "applied"
)

var (
	ErrInvalidEvidence = errors.New("recommendation cited invalid or unstored evidence ID")
	ErrInvalidChange   = errors.New("proposed change is outside allowed channel strategy fields")
	ErrNotFound        = errors.New("analytics record not found")
	ErrDigestMismatch  = errors.New("decision digest mismatch")
)

type EvidenceSnapshot struct {
	ID            string  `json:"id"`
	PublicationID string  `json:"publication_id"`
	Metric        string  `json:"metric"`
	Value         float64 `json:"value"`
	Period        string  `json:"period"`
	CollectedAt   string  `json:"collected_at"`
}

// ProposedChange is strictly allowlisted to owner-reviewable channel strategy fields.
type ProposedChange struct {
	Topic           *string  `json:"topic,omitempty"`
	Tone            *string  `json:"tone,omitempty"`
	EditorialPrompt *string  `json:"editorial_prompt,omitempty"`
	PostingTimes    []string `json:"posting_times,omitempty"`
	DailyTarget     *int     `json:"daily_target,omitempty"`
}

type Recommendation struct {
	ID                string         `json:"id"`
	ChannelID         string         `json:"channel_id"`
	WindowDays        int            `json:"window_days"`
	SampleSize        int            `json:"sample_size"`
	Status            string         `json:"status"`
	EvidenceIDs       []string       `json:"evidence_ids"`
	Finding           string         `json:"finding"`
	RecommendedChange ProposedChange `json:"recommended_change"`
	Rationale         string         `json:"rationale"`
	Uncertainty       string         `json:"uncertainty"`
	Digest            string         `json:"digest"`
	CreatedAt         string         `json:"created_at"`
	ReviewedAt        *string        `json:"reviewed_at,omitempty"`
	ReviewerID        *string        `json:"reviewer_id,omitempty"`
}
