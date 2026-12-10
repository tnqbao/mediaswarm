package analytics

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/agent"
	"github.com/tnqbao/mediaswarm/internal/budget"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
)

func TestCOOPlanReviewRejectApproveAndReplayProtection(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "coo.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	_ = compRepo.EnsureSeeded(ctx, "main")
	comp, _ := compRepo.GetCompany(ctx)
	channels, _ := compRepo.ListChannels(ctx)
	chID := channels[0].ID

	agentRepo := agent.NewRepository(db.SQL())
	_ = agentRepo.EnsureSeeded(ctx, comp.ID)
	_ = agentRepo.EnsureDefaultPrompts(ctx)

	budgetRepo := budget.NewRepository(db.SQL())
	_ = budgetRepo.EnsureDefaultLimits(ctx, comp.ID)

	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO insights (id, channel_id, metric, value, period, collected_at) VALUES ('ev-1', ?, 'post_media_view', 200, 'lifetime', ?)`, chID, now)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO insights (id, channel_id, metric, value, period, collected_at) VALUES ('ev-2', ?, 'post_media_view', 420, 'lifetime', ?)`, chID, now)

	intel := &stubIntel{
		reply: `{"status":"recommendation","finding":"Concise tone performs better","recommended_change":{"tone":"concise","daily_target":2},"rationale":"higher views","uncertainty":"n=2","evidence_ids":["ev-1","ev-2"]}`,
	}
	svc := NewService(db.SQL(), compRepo, agentRepo, budgetRepo, intel)

	rec, err := svc.AnalyzeChannel(ctx, chID, 7, 2)
	if err != nil {
		t.Fatalf("AnalyzeChannel: %v", err)
	}

	intel.reply = `{"summary":"Focus on concise tone","work_orders":[{"channel_id":"` + chID + `","topic":"AI Trends","format":"image","rationale":"backed by growth rec"}]}`
	plan, err := svc.ProposeCOOPlan(ctx, "2026-12-11", "Asia/Ho_Chi_Minh", []string{rec.ID})
	if err != nil || plan.Status != PlanStatusPending {
		t.Fatalf("ProposeCOOPlan failed: %+v err=%v", plan, err)
	}

	// Wrong digest must be rejected.
	if _, err := svc.ReviewAndApplyPlan(ctx, plan.ID, "wrong-digest", "approve", "owner"); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}

	// Approve applies the allowlisted channel patch once and marks plan applied.
	applied, err := svc.ReviewAndApplyPlan(ctx, plan.ID, plan.Digest, "approve", "owner")
	if err != nil || applied.Status != PlanStatusApplied {
		t.Fatalf("ReviewAndApplyPlan approve failed: %+v err=%v", applied, err)
	}

	chAfter, _ := compRepo.GetChannel(ctx, chID)
	if chAfter.Config.Tone != "concise" || chAfter.DailyTarget != 2 {
		t.Fatalf("expected approved channel patch applied, got tone=%q target=%d", chAfter.Config.Tone, chAfter.DailyTarget)
	}

	// Replaying approval must fail with ErrDigestMismatch.
	if _, err := svc.ReviewAndApplyPlan(ctx, plan.ID, plan.Digest, "approve", "owner"); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected replay rejection, got %v", err)
	}
}
