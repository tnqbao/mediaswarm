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
	db        *sql.DB
	companies *company.Repository
	checkers  []HealthChecker
}

func NewController(db *sql.DB, companies *company.Repository, checkers ...HealthChecker) *Controller {
	return &Controller{
		db:        db,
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

	results := make([]provider.ProviderHealth, 0, len(ctrl.checkers)+1)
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

	var fbPages int
	_ = ctrl.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM channel_connections WHERE platform = 'facebook'`).Scan(&fbPages)
	fbHealth := provider.ProviderHealth{
		Provider:     "facebook",
		Readiness:    provider.ReadinessNotConfigured,
		Capabilities: map[string]bool{"publish_photo": fbPages > 0, "publish_reel": fbPages > 0, "insights": fbPages > 0},
		Message:      "no Facebook Page connected yet",
		CheckedAt:    time.Now().UTC(),
	}
	if fbPages > 0 {
		fbHealth.Readiness = provider.ReadinessReady
		fbHealth.Message = "Facebook Page connection(s) configured"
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

	wfCounts := queryGroupCounts(ctx, ctrl.db, `SELECT state, COUNT(1) FROM workflows GROUP BY state`)
	taskCounts := queryGroupCounts(ctx, ctrl.db, `SELECT status, COUNT(1) FROM tasks GROUP BY status`)
	pubs := queryRecentPublications(ctx, ctrl.db)
	events := queryRecentEvents(ctx, ctrl.db)

	c.JSON(http.StatusOK, Overview{
		Company:            comp,
		Channels:           channels,
		WorkflowCounts:     wfCounts,
		TaskCounts:         taskCounts,
		RecentPublications: pubs,
		RecentEvents:       events,
	})
}

func queryGroupCounts(ctx context.Context, db *sql.DB, query string) map[string]int {
	counts := make(map[string]int)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return counts
	}
	defer rows.Close()

	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err == nil {
			counts[key] = n
		}
	}

	return counts
}

func queryRecentPublications(ctx context.Context, db *sql.DB) []PublicationSummary {
	rows, err := db.QueryContext(ctx, `SELECT id, workflow_id, channel_id, state FROM publications ORDER BY rowid DESC LIMIT 10`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []PublicationSummary
	for rows.Next() {
		var p PublicationSummary
		if err := rows.Scan(&p.ID, &p.WorkflowID, &p.ChannelID, &p.State); err == nil {
			out = append(out, p)
		}
	}

	return out
}

func queryRecentEvents(ctx context.Context, db *sql.DB) []EventSummary {
	rows, err := db.QueryContext(ctx, `SELECT sequence, aggregate_type, aggregate_id, event_type, created_at FROM events ORDER BY sequence DESC LIMIT 20`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []EventSummary
	for rows.Next() {
		var ev EventSummary
		if err := rows.Scan(&ev.Sequence, &ev.AggregateType, &ev.AggregateID, &ev.EventType, &ev.CreatedAt); err == nil {
			out = append(out, ev)
		}
	}

	return out
}
