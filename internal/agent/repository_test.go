package agent

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
)

func TestAgentIdempotentSeedingUpdatesAndAttribution(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "agents.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	if err := compRepo.EnsureSeeded(ctx, "main"); err != nil {
		t.Fatalf("seed company: %v", err)
	}
	comp, _ := compRepo.GetCompany(ctx)

	repo := NewRepository(db.SQL())
	if err := repo.EnsureSeeded(ctx, comp.ID); err != nil {
		t.Fatalf("first EnsureSeeded: %v", err)
	}

	agents, err := repo.ListAgents(ctx)
	if err != nil || len(agents) != 7 {
		t.Fatalf("expected 7 seeded logical agents, got %d err=%v", len(agents), err)
	}

	// Edit one agent and ensure re-seeding preserves owner edits without duplicating.
	resAg, err := repo.GetAgentByRole(ctx, RoleResearch)
	if err != nil {
		t.Fatalf("GetAgentByRole: %v", err)
	}

	newModel := "gemini-4-hydrogen-low"
	newEffort := "low"
	updated, err := repo.UpdateAgent(ctx, resAg.ID, UpdateAgentInput{
		Model:  &newModel,
		Effort: &newEffort,
	})
	if err != nil || updated.Model != newModel || updated.Effort != newEffort {
		t.Fatalf("UpdateAgent failed: %+v err=%v", updated, err)
	}

	if err := repo.EnsureSeeded(ctx, comp.ID); err != nil {
		t.Fatalf("second EnsureSeeded: %v", err)
	}

	agentsAfter, _ := repo.ListAgents(ctx)
	if len(agentsAfter) != 7 {
		t.Fatalf("expected 7 agents after idempotent re-seed, got %d", len(agentsAfter))
	}

	reloaded, _ := repo.GetAgent(ctx, resAg.ID)
	if reloaded.Model != newModel {
		t.Fatalf("expected owner edit to survive re-seed, got model=%q", reloaded.Model)
	}

	// Reject unauthorized capabilities.
	if _, err := repo.UpdateAgent(ctx, resAg.ID, UpdateAgentInput{
		Capabilities: []string{"facebook_publish"},
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for unauthorized capability, got %v", err)
	}

	// Record and query real execution attribution.
	if err := repo.RecordExecution(ctx, Execution{
		AgentID:       resAg.ID,
		Role:          resAg.Role,
		Provider:      resAg.Provider,
		Model:         newModel,
		Effort:        newEffort,
		PromptVersion: "v1",
		Status:        "completed",
		DurationMS:    420,
	}); err != nil {
		t.Fatalf("RecordExecution failed: %v", err)
	}

	execs, err := repo.ListExecutions(ctx, 10)
	if err != nil || len(execs) != 1 || execs[0].Model != newModel {
		t.Fatalf("unexpected executions: %+v err=%v", execs, err)
	}
}
