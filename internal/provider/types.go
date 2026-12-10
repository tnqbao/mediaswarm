package provider

import (
	"context"
	"fmt"
	"time"
)

type ErrorClass string

const (
	ErrAuthRequired     ErrorClass = "AUTH_REQUIRED"
	ErrPermissionDenied ErrorClass = "PERMISSION_DENIED"
	ErrQuotaExhausted   ErrorClass = "QUOTA_EXHAUSTED"
	ErrRateLimited      ErrorClass = "RATE_LIMITED"
	ErrTemporary        ErrorClass = "TEMPORARY"
	ErrInvalidInput     ErrorClass = "INVALID_INPUT"
	ErrUnsupported      ErrorClass = "UNSUPPORTED"
	ErrPolicyBlocked    ErrorClass = "POLICY_BLOCKED"
	ErrUpstreamChanged  ErrorClass = "UPSTREAM_CHANGED"
	ErrOutcomeUnknown   ErrorClass = "OUTCOME_UNKNOWN"
)

type ProviderError struct {
	Provider string
	Class    ErrorClass
	Message  string
	Cause    error
}

func (e *ProviderError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s [%s]: %s: %v", e.Provider, e.Class, e.Message, e.Cause)
	}

	return fmt.Sprintf("%s [%s]: %s", e.Provider, e.Class, e.Message)
}

func (e *ProviderError) Unwrap() error {
	return e.Cause
}

func NewError(provider string, class ErrorClass, message string, cause error) error {
	return &ProviderError{
		Provider: provider,
		Class:    class,
		Message:  message,
		Cause:    cause,
	}
}

type Readiness string

const (
	ReadinessNotConfigured Readiness = "not_configured"
	ReadinessAuthRequired  Readiness = "auth_required"
	ReadinessReady         Readiness = "ready"
	ReadinessDegraded      Readiness = "degraded"
	ReadinessBlocked       Readiness = "blocked"
)

type ProviderHealth struct {
	Provider     string          `json:"provider"`
	Readiness    Readiness       `json:"readiness"`
	Capabilities map[string]bool `json:"capabilities"`
	Message      string          `json:"message,omitempty"`
	CheckedAt    time.Time       `json:"checked_at"`
}

type AgentRequest struct {
	Prompt  string
	Model   string
	Effort  string
	WorkDir string
	Timeout time.Duration
}

type AgentUsage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	ThinkingTokens  int `json:"thinking_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
	TotalTokens     int `json:"total_tokens"`
}

type AgentResult struct {
	ConversationID string
	Status         string
	NumTurns       int
	Usage          *AgentUsage
	RawJSON        []byte
	Text           string
	Duration       time.Duration
}

type IntelligenceProvider interface {
	Health(ctx context.Context) (ProviderHealth, error)
	Execute(ctx context.Context, req AgentRequest) (AgentResult, error)
}

type MediaType string

const (
	MediaImage        MediaType = "image"
	MediaTextToVideo  MediaType = "text_to_video"
	MediaImageToVideo MediaType = "image_to_video"
)

type GenerationRequest struct {
	WorkflowID      string
	RevisionID      string
	ClientRequestID string
	Type            MediaType
	Prompt          string
	ReferencePath   string
	AspectRatio     string
	DurationSeconds int
	Locale          string
}

type GenerationJob struct {
	ProviderJobID string
	Status        string
	MediaURL      string
	Error         string
	SubmittedAt   time.Time
	CompletedAt   *time.Time
}

type Artifact struct {
	Path      string
	SHA256    string
	MIME      string
	SizeBytes int64
}

type MediaProvider interface {
	Health(ctx context.Context) (ProviderHealth, error)
	Submit(ctx context.Context, req GenerationRequest) (GenerationJob, error)
	Status(ctx context.Context, providerJobID string) (GenerationJob, error)
	Download(ctx context.Context, job GenerationJob, dest string) (Artifact, error)
}

type ResearchRequest struct {
	Query    string
	FeedURLs []string
	MaxItems int
}

type SourceRecord struct {
	CanonicalURL string
	Title        string
	Publisher    string
	ObservedAt   time.Time
	PublishedAt  *time.Time
	Summary      string
	Metrics      map[string]any
}

type ResearchProvider interface {
	Search(ctx context.Context, req ResearchRequest) ([]SourceRecord, error)
}

type Channel struct {
	ID             string
	ExternalPageID string
	AccessToken    string
}

type Capabilities struct {
	CanPublishPhoto bool `json:"can_publish_photo"`
	CanPublishReel  bool `json:"can_publish_reel"`
	CanReadInsights bool `json:"can_read_insights"`
}

type PublicationRequest struct {
	Channel   Channel
	AttemptID string
	Caption   string
	MediaPath string
	IsReel    bool
}

type PublicationReceipt struct {
	PageID      string
	AttemptID   string
	RemoteID    string
	Status      string
	Permalink   string
	PublishedAt time.Time
	RawResponse string
}

type InsightsRequest struct {
	Channel  Channel
	RemoteID string
	Period   string
}

type InsightsSnapshot struct {
	RemoteID    string
	Period      string
	Metrics     map[string]*float64
	CollectedAt time.Time
}

type PublishingProvider interface {
	VerifyConnection(ctx context.Context, channel Channel) (Capabilities, error)
	Publish(ctx context.Context, req PublicationRequest) (PublicationReceipt, error)
	Reconcile(ctx context.Context, channel Channel, remoteID string) (PublicationReceipt, error)
	Insights(ctx context.Context, req InsightsRequest) (InsightsSnapshot, error)
}
