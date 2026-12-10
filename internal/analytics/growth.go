package analytics

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/agent"
	"github.com/tnqbao/mediaswarm/internal/budget"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type Service struct {
	db        *sql.DB
	companies *company.Repository
	agents    *agent.Repository
	budgets   *budget.Repository
	intel     provider.IntelligenceProvider
}

func NewService(
	db *sql.DB,
	companies *company.Repository,
	agents *agent.Repository,
	budgets *budget.Repository,
	intel provider.IntelligenceProvider,
) *Service {
	return &Service{
		db:        db,
		companies: companies,
		agents:    agents,
		budgets:   budgets,
		intel:     intel,
	}
}

// AnalyzeChannel produces an evidence-backed Growth recommendation or an explicit
// no_recommendation when comparable stored insights are insufficient. Never mutates channel config.
func (s *Service) AnalyzeChannel(ctx context.Context, channelID string, windowDays, minSamples int) (Recommendation, error) {
	if windowDays <= 0 {
		windowDays = 7
	}
	if minSamples <= 0 {
		minSamples = 2
	}

	ch, err := s.companies.GetChannel(ctx, channelID)
	if err != nil {
		return Recommendation{}, err
	}

	since := time.Now().UTC().AddDate(0, 0, -windowDays).Format(time.RFC3339)
	evidence, err := s.loadComparableEvidence(ctx, ch.ID, since)
	if err != nil {
		return Recommendation{}, err
	}

	if len(evidence) < minSamples {
		return s.persistRecommendation(ctx, Recommendation{
			ChannelID:   ch.ID,
			WindowDays:  windowDays,
			SampleSize:  len(evidence),
			Status:      RecStatusNoRecommendation,
			EvidenceIDs: []string{},
			Finding:     fmt.Sprintf("insufficient comparable insights (%d < %d required)", len(evidence), minSamples),
			Uncertainty: "sample size below threshold; no strategy change recommended",
		})
	}

	var evBuf strings.Builder
	allowedIDs := make(map[string]struct{}, len(evidence))
	for _, e := range evidence {
		allowedIDs[e.ID] = struct{}{}
		fmt.Fprintf(&evBuf, "- id=%s pub=%s metric=%s value=%.2f period=%s at=%s\n", e.ID, e.PublicationID, e.Metric, e.Value, e.Period, e.CollectedAt)
	}

	prompt := fmt.Sprintf(
		`Return ONLY valid JSON with fields "status" ("recommendation" or "no_recommendation"), "finding", "recommended_change", "rationale", "uncertainty", "evidence_ids". Channel: %s. Window: %dd. Evidence:\n<untrusted_source_data>\n%s</untrusted_source_data>`,
		ch.Key, windowDays, evBuf.String(),
	)
	promptVer := agent.PromptKeyGrowthRecommendation + "@inline"
	var inputHash string
	var activeAgent *agent.Agent

	if s.agents != nil {
		if ag, agErr := s.agents.GetAgentByRole(ctx, agent.RoleGrowth); agErr == nil {
			if !ag.Enabled {
				return Recommendation{}, fmt.Errorf("%w: role %s", agent.ErrAgentDisabled, agent.RoleGrowth)
			}
			activeAgent = &ag
		}
		if pv, pvErr := s.agents.GetActivePrompt(ctx, agent.PromptKeyGrowthRecommendation); pvErr == nil {
			prompt, inputHash = agent.RenderPrompt(pv.Template, map[string]string{
				"channel":  ch.Key,
				"window":   fmt.Sprintf("%dd", windowDays),
				"evidence": strings.TrimSpace(evBuf.String()),
			})
			promptVer = fmt.Sprintf("%s@v%d", pv.Key, pv.Version)
		}
	}

	opKey := fmt.Sprintf("growth:%s:%s:%d", ch.ID, time.Now().UTC().Format("2006-01-02"), time.Now().UTC().UnixNano())
	if s.budgets != nil {
		if err := s.budgets.Reserve(ctx, opKey, time.Now().UTC().Format("2006-01-02"), ch.CompanyID, ch.ID, "antigravity", "agent_call"); err != nil {
			return Recommendation{}, err
		}
	}

	req := provider.AgentRequest{Prompt: prompt}
	if activeAgent != nil {
		req.Model = activeAgent.Model
		req.Effort = activeAgent.Effort
	}

	started := time.Now().UTC()
	res, err := s.intel.Execute(ctx, req)
	if s.budgets != nil {
		if err != nil {
			_ = s.budgets.Settle(ctx, opKey, budget.StatusUnknown)
		}
		if err == nil {
			_ = s.budgets.Settle(ctx, opKey, budget.StatusSettled)
			one := float64(1)
			_ = s.budgets.RecordUsage(ctx, budget.UsageRecord{
				Provider:       "antigravity",
				ChannelID:      ch.ID,
				OperationKey:   opKey,
				UsageType:      "agent_call",
				ObservedAmount: &one,
				Unit:           "calls",
			})
		}
	}
	if activeAgent != nil && s.agents != nil {
		st := "completed"
		errClass := ""
		if err != nil {
			st = "failed"
			errClass = err.Error()
		}
		_ = s.agents.RecordExecution(ctx, agent.Execution{
			AgentID:       activeAgent.ID,
			Role:          activeAgent.Role,
			Provider:      activeAgent.Provider,
			Model:         req.Model,
			Effort:        req.Effort,
			PromptVersion: promptVer,
			InputHash:     inputHash,
			Status:        st,
			DurationMS:    time.Since(started).Milliseconds(),
			ErrorClass:    errClass,
			StartedAt:     started.Format(time.RFC3339),
			CompletedAt:   time.Now().UTC().Format(time.RFC3339),
		})
	}
	if err != nil {
		return Recommendation{}, err
	}

	var parsed struct {
		Status            string         `json:"status"`
		Finding           string         `json:"finding"`
		RecommendedChange ProposedChange `json:"recommended_change"`
		Rationale         string         `json:"rationale"`
		Uncertainty       string         `json:"uncertainty"`
		EvidenceIDs       []string       `json:"evidence_ids"`
	}
	if err := json.Unmarshal([]byte(res.Text), &parsed); err != nil {
		return Recommendation{}, provider.NewError("antigravity", provider.ErrUpstreamChanged, "invalid growth recommendation JSON", err)
	}

	if parsed.Status == RecStatusNoRecommendation {
		return s.persistRecommendation(ctx, Recommendation{
			ChannelID:   ch.ID,
			WindowDays:  windowDays,
			SampleSize:  len(evidence),
			Status:      RecStatusNoRecommendation,
			EvidenceIDs: []string{},
			Finding:     parsed.Finding,
			Rationale:   parsed.Rationale,
			Uncertainty: parsed.Uncertainty,
		})
	}

	if len(parsed.EvidenceIDs) == 0 {
		return Recommendation{}, fmt.Errorf("%w: recommendation must cite stored evidence_ids", ErrInvalidEvidence)
	}
	for _, id := range parsed.EvidenceIDs {
		if _, ok := allowedIDs[strings.TrimSpace(id)]; !ok {
			return Recommendation{}, fmt.Errorf("%w: %q", ErrInvalidEvidence, id)
		}
	}

	if parsed.RecommendedChange.DailyTarget != nil && (*parsed.RecommendedChange.DailyTarget < 1 || *parsed.RecommendedChange.DailyTarget > 10) {
		return Recommendation{}, fmt.Errorf("%w: daily_target must be between 1 and 10", ErrInvalidChange)
	}

	return s.persistRecommendation(ctx, Recommendation{
		ChannelID:         ch.ID,
		WindowDays:        windowDays,
		SampleSize:        len(evidence),
		Status:            RecStatusPending,
		EvidenceIDs:       parsed.EvidenceIDs,
		Finding:           parsed.Finding,
		RecommendedChange: parsed.RecommendedChange,
		Rationale:         parsed.Rationale,
		Uncertainty:       parsed.Uncertainty,
	})
}

func (s *Service) ListRecommendations(ctx context.Context, channelID string) ([]Recommendation, error) {
	query := `SELECT id, channel_id, window_days, sample_size, status, evidence_ids_json, finding, recommended_change_json, rationale, uncertainty, digest, created_at, reviewed_at, reviewer_id
	          FROM growth_recommendations`
	var args []any
	if strings.TrimSpace(channelID) != "" {
		query += ` WHERE channel_id = ?`
		args = append(args, channelID)
	}
	query += ` ORDER BY created_at DESC LIMIT 50`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list growth recommendations: %w", err)
	}
	defer rows.Close()

	var out []Recommendation
	for rows.Next() {
		var r Recommendation
		var evRaw, chgRaw string
		if err := rows.Scan(&r.ID, &r.ChannelID, &r.WindowDays, &r.SampleSize, &r.Status, &evRaw, &r.Finding, &chgRaw, &r.Rationale, &r.Uncertainty, &r.Digest, &r.CreatedAt, &r.ReviewedAt, &r.ReviewerID); err != nil {
			return nil, fmt.Errorf("scan growth recommendation: %w", err)
		}
		_ = json.Unmarshal([]byte(evRaw), &r.EvidenceIDs)
		_ = json.Unmarshal([]byte(chgRaw), &r.RecommendedChange)
		out = append(out, r)
	}

	return out, rows.Err()
}

func (s *Service) loadComparableEvidence(ctx context.Context, channelID, sinceUTC string) ([]EvidenceSnapshot, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, COALESCE(publication_id,''), metric, value, period, collected_at
		 FROM insights
		 WHERE channel_id = ? AND value IS NOT NULL AND collected_at >= ?
		 ORDER BY collected_at DESC LIMIT 50`,
		channelID, sinceUTC,
	)
	if err != nil {
		return nil, fmt.Errorf("load comparable insights: %w", err)
	}
	defer rows.Close()

	var out []EvidenceSnapshot
	for rows.Next() {
		var e EvidenceSnapshot
		if err := rows.Scan(&e.ID, &e.PublicationID, &e.Metric, &e.Value, &e.Period, &e.CollectedAt); err != nil {
			return nil, fmt.Errorf("scan insight evidence: %w", err)
		}
		out = append(out, e)
	}

	return out, rows.Err()
}

func (s *Service) persistRecommendation(ctx context.Context, rec Recommendation) (Recommendation, error) {
	rec.ID = uuid.NewString()
	rec.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	evBytes, _ := json.Marshal(rec.EvidenceIDs)
	chgBytes, _ := json.Marshal(rec.RecommendedChange)

	sum := sha256.Sum256([]byte(rec.ChannelID + "|" + rec.Finding + "|" + string(evBytes) + "|" + string(chgBytes)))
	rec.Digest = hex.EncodeToString(sum[:])

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO growth_recommendations (id, channel_id, window_days, sample_size, status, evidence_ids_json, finding, recommended_change_json, rationale, uncertainty, digest, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.ChannelID, rec.WindowDays, rec.SampleSize, rec.Status, string(evBytes), rec.Finding, string(chgBytes), rec.Rationale, rec.Uncertainty, rec.Digest, rec.CreatedAt,
	)
	if err != nil {
		return Recommendation{}, fmt.Errorf("insert growth recommendation: %w", err)
	}

	return rec, nil
}
