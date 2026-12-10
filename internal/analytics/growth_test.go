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
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type stubIntel struct {
	reply string
	calls int
}

func (s *stubIntel) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "antigravity", Readiness: provider.ReadinessReady}, nil
}

func (s *stubIntel) Execute(_ context.Context, _ provider.AgentRequest) (provider.AgentResult, error) {
	s.calls++
	return provider.AgentResult{Text: s.reply}, nil
}

func TestGrowthAnalyzeInsufficientDataFabricatedEvidenceAndValidRecommendation(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "growth.db"))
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

	intel := &stubIntel{}
	svc := NewService(db.SQL(), compRepo, agentRepo, budgetRepo, intel)

	// 1. Insufficient insights -> no_recommendation without invoking LLM.
	noRec, err := svc.AnalyzeChannel(ctx, chID, 7, 2)
	if err != nil || noRec.Status != RecStatusNoRecommendation || intel.calls != 0 {
		t.Fatalf("expected no_recommendation with 0 LLM calls, got %+v calls=%d err=%v", noRec, intel.calls, err)
	}

	// Seed 2 real comparable insights.
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO insights (id, channel_id, metric, value, period, collected_at) VALUES ('ev-1', ?, 'post_media_view', 150, 'lifetime', ?)`, chID, now)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO insights (id, channel_id, metric, value, period, collected_at) VALUES ('ev-2', ?, 'post_media_view', 310, 'lifetime', ?)`, chID, now)

	// 2. Fabricated evidence_id must be rejected.
	intel.reply = `{"status":"recommendation","finding":"Evening posts do better","recommended_change":{"tone":"concise"},"rationale":"test","uncertainty":"small sample","evidence_ids":["ev-fake"]}`
	if _, err := svc.AnalyzeChannel(ctx, chID, 7, 2); !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("expected ErrInvalidEvidence, got %v", err)
	}

	// 3. Valid evidence_ids -> persisted pending recommendation with digest; channel config untouched.
	intel.reply = `{"status":"recommendation","finding":"Evening posts do better","recommended_change":{"tone":"concise"},"rationale":"2x views","uncertainty":"n=2","evidence_ids":["ev-1","ev-2"]}`
	rec, err := svc.AnalyzeChannel(ctx, chID, 7, 2)
	if err != nil || rec.Status != RecStatusPending || rec.Digest == "" || len(rec.EvidenceIDs) != 2 {
		t.Fatalf("expected pending recommendation with digest, got %+v err=%v", rec, err)
	}

	chAfter, _ := compRepo.GetChannel(ctx, chID)
	if chAfter.Config.Tone == "concise" {
		t.Fatal("growth analysis must not mutate channel config directly")
	}
}
