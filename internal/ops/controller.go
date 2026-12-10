package ops

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type HealthChecker interface {
	Health(ctx context.Context) (provider.ProviderHealth, error)
}

type PublicationSummary struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflow_id"`
	ChannelID  string `json:"channel_id"`
	State      string `json:"state"`
}

type EventSummary struct {
	Sequence      int64  `json:"sequence"`
	AggregateType string `json:"aggregate_type"`
	AggregateID   string `json:"aggregate_id"`
	EventType     string `json:"event_type"`
	CreatedAt     string `json:"created_at"`
}

type Overview struct {
	Company            company.Company      `json:"company"`
	Channels           []company.Channel    `json:"channels"`
	WorkflowCounts     map[string]int       `json:"workflow_counts"`
	TaskCounts         map[string]int       `json:"task_counts"`
	RecentPublications []PublicationSummary `json:"recent_publications"`
	RecentEvents       []EventSummary       `json:"recent_events"`
}

type Controller struct {
	repo      *Repository
	companies *company.Repository
	checkers  []HealthChecker
}

func NewController(db *sql.DB, companies *company.Repository, checkers ...HealthChecker) *Controller {
	return &Controller{
		repo:      NewRepository(db),
		companies: companies,
		checkers:  checkers,
	}
}

func (ctrl *Controller) RegisterRoutes(api *gin.RouterGroup) {
	api.GET("/health/providers", ctrl.providerHealth)
	api.GET("/ops/overview", ctrl.overview)
}

func (ctrl *Controller) providerHealth(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	results := make([]provider.ProviderHealth, 0, len(ctrl.checkers)+2)
	for _, chk := range ctrl.checkers {
		if chk == nil {
			continue
		}

		h, err := chk.Health(ctx)
		if err != nil {
			h.Readiness = provider.ReadinessDegraded
			h.Message = err.Error()
			h.CheckedAt = time.Now().UTC()
		}
		results = append(results, h)
	}

	fbTotal, fbVerified, err := ctrl.repo.CountFacebookConnections(ctx)
	fbHealth := provider.ProviderHealth{
		Provider:     "facebook",
		Readiness:    provider.ReadinessNotConfigured,
		Capabilities: map[string]bool{"configured": false, "publish_photo": false, "publish_reel": false, "insights": false},
		Message:      "no Facebook Page connected yet",
		CheckedAt:    time.Now().UTC(),
	}
	if err != nil {
		fbHealth.Readiness = provider.ReadinessDegraded
		fbHealth.Message = "failed to query Facebook Page connections"
	}
	if err == nil && fbTotal > 0 && fbVerified == 0 {
		fbHealth.Readiness = provider.ReadinessAuthRequired
		fbHealth.Capabilities["configured"] = true
		fbHealth.Message = "Facebook Page configured but capability probe has not verified publish permissions"
	}
	if err == nil && fbVerified > 0 {
		fbHealth.Readiness = provider.ReadinessReady
		fbHealth.Capabilities = map[string]bool{"configured": true, "publish_photo": true, "publish_reel": true, "insights": true}
		fbHealth.Message = "Facebook Page connection(s) verified via capability probe (live publish requires Gate 2 approval)"
	}
	results = append(results, fbHealth)

	results = append(results, provider.ProviderHealth{
		Provider:     "douyin",
		Readiness:    provider.ReadinessBlocked,
		Capabilities: map[string]bool{"research": false},
		Message:      "temporarily disabled (UNSUPPORTED) until an authorized research source is configured",
		CheckedAt:    time.Now().UTC(),
	})

	c.JSON(http.StatusOK, gin.H{"providers": results})
}

func (ctrl *Controller) overview(c *gin.Context) {
	ctx := c.Request.Context()

	comp, err := ctrl.companies.GetCompany(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load company"})
		return
	}

	channels, err := ctrl.companies.ListChannels(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load channels"})
		return
	}

	wfCounts, err := ctrl.repo.WorkflowCounts(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load workflow counts"})
		return
	}

	taskCounts, err := ctrl.repo.TaskCounts(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load task counts"})
		return
	}

	pubs, err := ctrl.repo.RecentPublications(ctx, 10)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load recent publications"})
		return
	}

	events, err := ctrl.repo.RecentEvents(ctx, 20)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load recent events"})
		return
	}

	c.JSON(http.StatusOK, Overview{
		Company:            comp,
		Channels:           channels,
		WorkflowCounts:     wfCounts,
		TaskCounts:         taskCounts,
		RecentPublications: pubs,
		RecentEvents:       events,
	})
}
