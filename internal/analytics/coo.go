package analytics

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/agent"
	"github.com/tnqbao/mediaswarm/internal/budget"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type WorkOrder struct {
	ChannelID string `json:"channel_id"`
	Topic     string `json:"topic"`
	Format    string `json:"format"`
	Rationale string `json:"rationale"`
}

type COOPlan struct {
	ID                string                    `json:"id"`
	CompanyID         string                    `json:"company_id"`
	LocalDate         string                    `json:"local_date"`
	Timezone          string                    `json:"timezone"`
	Status            string                    `json:"status"`
	RecommendationIDs []string                  `json:"recommendation_ids"`
	Summary           string                    `json:"summary"`
	WorkOrders        []WorkOrder               `json:"work_orders"`
	ConfigPatch       map[string]ProposedChange `json:"config_patch"`
	Digest            string                    `json:"digest"`
	CreatedAt         string                    `json:"created_at"`
	ReviewedAt        *string                   `json:"reviewed_at,omitempty"`
	AppliedAt         *string                   `json:"applied_at,omitempty"`
	ReviewerID        *string                   `json:"reviewer_id,omitempty"`
}

// ProposeCOOPlan generates a reviewable daily plan informed by enabled channels and selected
// Growth recommendations. It never mutates channel configuration or workflow state directly.
func (s *Service) ProposeCOOPlan(ctx context.Context, localDate, tz string, recommendationIDs []string) (COOPlan, error) {
	comp, err := s.companies.GetCompany(ctx)
	if err != nil {
		return COOPlan{}, err
	}

	if strings.TrimSpace(tz) == "" {
		tz = comp.Timezone
	}
	if strings.TrimSpace(tz) == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return COOPlan{}, fmt.Errorf("invalid timezone %q: %w", tz, err)
	}
	if strings.TrimSpace(localDate) == "" {
		localDate = time.Now().In(loc).Format("2006-01-02")
	}

	channels, err := s.companies.ListChannels(ctx)
	if err != nil {
		return COOPlan{}, err
	}

	enabledChannels := make(map[string]company.Channel)
	var ctxBuf strings.Builder
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		enabledChannels[ch.ID] = ch
		fmt.Fprintf(&ctxBuf, "- channel_id=%s key=%s mode=%s topic=%s target=%d\n", ch.ID, ch.Key, ch.Config.ContentMode, ch.Topic, ch.DailyTarget)
	}

	configPatch := make(map[string]ProposedChange)
	validRecIDs := make([]string, 0, len(recommendationIDs))
	for _, recID := range recommendationIDs {
		rec, recErr := s.getRecommendation(ctx, recID)
		if recErr != nil {
			return COOPlan{}, recErr
		}
		if rec.Status != RecStatusPending && rec.Status != RecStatusApproved {
			continue
		}
		validRecIDs = append(validRecIDs, rec.ID)
		configPatch[rec.ChannelID] = rec.RecommendedChange
		fmt.Fprintf(&ctxBuf, "- recommendation=%s channel=%s finding=%s\n", rec.ID, rec.ChannelID, rec.Finding)
	}

	prompt := fmt.Sprintf(
		`Return ONLY valid JSON with fields "summary", "work_orders" (array of {"channel_id","topic","format","rationale"}). Date: %s (%s). Channels & recommendations:\n<untrusted_source_data>\n%s</untrusted_source_data>`,
		localDate, tz, ctxBuf.String(),
	)
	promptVer := agent.PromptKeyCOODailyPlan + "@inline"
	var inputHash string
	var activeAgent *agent.Agent

	if s.agents != nil {
		if ag, agErr := s.agents.GetAgentByRole(ctx, agent.RoleCOO); agErr == nil {
			if !ag.Enabled {
				return COOPlan{}, fmt.Errorf("%w: role %s", agent.ErrAgentDisabled, agent.RoleCOO)
			}
			activeAgent = &ag
		}
		if pv, pvErr := s.agents.GetActivePrompt(ctx, agent.PromptKeyCOODailyPlan); pvErr == nil {
			prompt, inputHash = agent.RenderPrompt(pv.Template, map[string]string{
				"date":     localDate,
				"timezone": tz,
				"context":  strings.TrimSpace(ctxBuf.String()),
			})
			promptVer = fmt.Sprintf("%s@v%d", pv.Key, pv.Version)
		}
	}

	opKey := fmt.Sprintf("coo:%s:%s:%d", comp.ID, localDate, time.Now().UTC().UnixNano())
	if s.budgets != nil {
		if err := s.budgets.Reserve(ctx, opKey, localDate, comp.ID, "", "antigravity", "agent_call"); err != nil {
			return COOPlan{}, err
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
		return COOPlan{}, err
	}

	var parsed struct {
		Summary    string      `json:"summary"`
		WorkOrders []WorkOrder `json:"work_orders"`
	}
	if err := json.Unmarshal([]byte(res.Text), &parsed); err != nil {
		return COOPlan{}, provider.NewError("antigravity", provider.ErrUpstreamChanged, "invalid COO plan JSON", err)
	}

	for _, wo := range parsed.WorkOrders {
		if _, ok := enabledChannels[wo.ChannelID]; !ok {
			return COOPlan{}, fmt.Errorf("%w: work order references unknown or disabled channel %q", ErrInvalidChange, wo.ChannelID)
		}
	}

	plan := COOPlan{
		ID:                uuid.NewString(),
		CompanyID:         comp.ID,
		LocalDate:         localDate,
		Timezone:          tz,
		Status:            PlanStatusPending,
		RecommendationIDs: validRecIDs,
		Summary:           parsed.Summary,
		WorkOrders:        parsed.WorkOrders,
		ConfigPatch:       configPatch,
		CreatedAt:         time.Now().UTC().Format(time.RFC3339),
	}

	recBytes, _ := json.Marshal(plan.RecommendationIDs)
	woBytes, _ := json.Marshal(plan.WorkOrders)
	patchBytes, _ := json.Marshal(plan.ConfigPatch)
	sum := sha256.Sum256([]byte(plan.LocalDate + "|" + plan.Summary + "|" + string(woBytes) + "|" + string(patchBytes)))
	plan.Digest = hex.EncodeToString(sum[:])

	_, err = s.db.ExecContext(
		ctx,
		`INSERT INTO coo_plans (id, company_id, local_date, timezone, status, recommendation_ids_json, summary, work_orders_json, config_patch_json, digest, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		plan.ID, plan.CompanyID, plan.LocalDate, plan.Timezone, plan.Status, string(recBytes), plan.Summary, string(woBytes), string(patchBytes), plan.Digest, plan.CreatedAt,
	)
	if err != nil {
		return COOPlan{}, fmt.Errorf("insert coo plan: %w", err)
	}

	return plan, nil
}

// ReviewAndApplyPlan records the owner's approve/reject decision against the immutable plan digest
// and, only when approved, applies allowlisted channel strategy patches with audit logging.
func (s *Service) ReviewAndApplyPlan(ctx context.Context, planID, digest, decision, reviewerID string) (COOPlan, error) {
	if decision != "approve" && decision != "reject" {
		return COOPlan{}, fmt.Errorf("%w: decision must be approve or reject", ErrInvalidChange)
	}
	if strings.TrimSpace(reviewerID) == "" {
		reviewerID = "owner"
	}

	plan, err := s.GetCOOPlan(ctx, planID)
	if err != nil {
		return COOPlan{}, err
	}

	if plan.Status != PlanStatusPending || plan.Digest != digest {
		return COOPlan{}, ErrDigestMismatch
	}

	now := time.Now().UTC().Format(time.RFC3339)

	if decision == "reject" {
		if _, err := s.db.ExecContext(
			ctx,
			`UPDATE coo_plans SET status = ?, reviewed_at = ?, reviewer_id = ? WHERE id = ? AND status = ?`,
			PlanStatusRejected, now, reviewerID, plan.ID, PlanStatusPending,
		); err != nil {
			return COOPlan{}, fmt.Errorf("reject coo plan: %w", err)
		}
		for _, recID := range plan.RecommendationIDs {
			_, _ = s.db.ExecContext(ctx, `UPDATE growth_recommendations SET status = ?, reviewed_at = ?, reviewer_id = ? WHERE id = ?`, RecStatusRejected, now, reviewerID, recID)
		}
		return s.GetCOOPlan(ctx, plan.ID)
	}

	// Approve: apply allowlisted channel patches validated by company.Repository.
	for chID, patch := range plan.ConfigPatch {
		ch, chErr := s.companies.GetChannel(ctx, chID)
		if chErr != nil {
			return COOPlan{}, chErr
		}
		cfg := ch.Config
		if patch.Tone != nil {
			cfg.Tone = *patch.Tone
		}
		if patch.EditorialPrompt != nil {
			cfg.EditorialPrompt = *patch.EditorialPrompt
		}
		if len(patch.PostingTimes) > 0 {
			cfg.PostingTimes = patch.PostingTimes
		}
		if _, updErr := s.companies.UpdateChannel(ctx, chID, company.UpdateChannelInput{
			Topic:       patch.Topic,
			DailyTarget: patch.DailyTarget,
			Config:      &cfg,
		}); updErr != nil {
			return COOPlan{}, fmt.Errorf("apply approved channel patch for %s: %w", chID, updErr)
		}
	}

	res, err := s.db.ExecContext(
		ctx,
		`UPDATE coo_plans SET status = ?, reviewed_at = ?, applied_at = ?, reviewer_id = ? WHERE id = ? AND status = ?`,
		PlanStatusApplied, now, now, reviewerID, plan.ID, PlanStatusPending,
	)
	if err != nil {
		return COOPlan{}, fmt.Errorf("mark coo plan applied: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return COOPlan{}, ErrDigestMismatch
	}

	for _, recID := range plan.RecommendationIDs {
		_, _ = s.db.ExecContext(ctx, `UPDATE growth_recommendations SET status = ?, reviewed_at = ?, reviewer_id = ? WHERE id = ?`, RecStatusApproved, now, reviewerID, recID)
	}

	evPayload, _ := json.Marshal(map[string]any{
		"plan_id":            plan.ID,
		"reviewer_id":        reviewerID,
		"recommendation_ids": plan.RecommendationIDs,
	})
	_, _ = s.db.ExecContext(
		ctx,
		`INSERT INTO events (aggregate_type, aggregate_id, event_type, payload_json, created_at) VALUES ('coo_plan', ?, 'coo.plan.applied', ?, ?)`,
		plan.ID, string(evPayload), now,
	)

	return s.GetCOOPlan(ctx, plan.ID)
}

func (s *Service) GetCOOPlan(ctx context.Context, id string) (COOPlan, error) {
	var p COOPlan
	var recRaw, woRaw, patchRaw string
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, company_id, local_date, timezone, status, recommendation_ids_json, summary, work_orders_json, config_patch_json, digest, created_at, reviewed_at, applied_at, reviewer_id
		 FROM coo_plans WHERE id = ?`,
		id,
	).Scan(&p.ID, &p.CompanyID, &p.LocalDate, &p.Timezone, &p.Status, &recRaw, &p.Summary, &woRaw, &patchRaw, &p.Digest, &p.CreatedAt, &p.ReviewedAt, &p.AppliedAt, &p.ReviewerID)
	if errors.Is(err, sql.ErrNoRows) {
		return COOPlan{}, ErrNotFound
	}
	if err != nil {
		return COOPlan{}, fmt.Errorf("get coo plan: %w", err)
	}

	_ = json.Unmarshal([]byte(recRaw), &p.RecommendationIDs)
	_ = json.Unmarshal([]byte(woRaw), &p.WorkOrders)
	_ = json.Unmarshal([]byte(patchRaw), &p.ConfigPatch)
	return p, nil
}

func (s *Service) ListCOOPlans(ctx context.Context) ([]COOPlan, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, company_id, local_date, timezone, status, recommendation_ids_json, summary, work_orders_json, config_patch_json, digest, created_at, reviewed_at, applied_at, reviewer_id
		 FROM coo_plans ORDER BY created_at DESC LIMIT 30`,
	)
	if err != nil {
		return nil, fmt.Errorf("list coo plans: %w", err)
	}
	defer rows.Close()

	var out []COOPlan
	for rows.Next() {
		var p COOPlan
		var recRaw, woRaw, patchRaw string
		if err := rows.Scan(&p.ID, &p.CompanyID, &p.LocalDate, &p.Timezone, &p.Status, &recRaw, &p.Summary, &woRaw, &patchRaw, &p.Digest, &p.CreatedAt, &p.ReviewedAt, &p.AppliedAt, &p.ReviewerID); err != nil {
			return nil, fmt.Errorf("scan coo plan: %w", err)
		}
		_ = json.Unmarshal([]byte(recRaw), &p.RecommendationIDs)
		_ = json.Unmarshal([]byte(woRaw), &p.WorkOrders)
		_ = json.Unmarshal([]byte(patchRaw), &p.ConfigPatch)
		out = append(out, p)
	}

	return out, rows.Err()
}

func (s *Service) getRecommendation(ctx context.Context, id string) (Recommendation, error) {
	var r Recommendation
	var evRaw, chgRaw string
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, channel_id, window_days, sample_size, status, evidence_ids_json, finding, recommended_change_json, rationale, uncertainty, digest, created_at, reviewed_at, reviewer_id
		 FROM growth_recommendations WHERE id = ?`,
		id,
	).Scan(&r.ID, &r.ChannelID, &r.WindowDays, &r.SampleSize, &r.Status, &evRaw, &r.Finding, &chgRaw, &r.Rationale, &r.Uncertainty, &r.Digest, &r.CreatedAt, &r.ReviewedAt, &r.ReviewerID)
	if errors.Is(err, sql.ErrNoRows) {
		return Recommendation{}, ErrNotFound
	}
	if err != nil {
		return Recommendation{}, fmt.Errorf("get recommendation: %w", err)
	}

	_ = json.Unmarshal([]byte(evRaw), &r.EvidenceIDs)
	_ = json.Unmarshal([]byte(chgRaw), &r.RecommendedChange)
	return r, nil
}
