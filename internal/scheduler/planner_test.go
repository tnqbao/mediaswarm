package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/task"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

func TestDailyPlannerDeduplicatesAcrossTicksAndRespectsPause(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "planner.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	if err := compRepo.EnsureSeeded(ctx, "main"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	queue := task.NewQueue(db.SQL())
	planner := NewDailyPlanner(db.SQL(), compRepo, wfSvc, queue, nil)

	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

	// Paused company creates zero workflows.
	n, err := planner.PlanDate(ctx, now)
	if err != nil || n != 0 {
		t.Fatalf("expected 0 workflows while paused, got %d err=%v", n, err)
	}

	// Resume company -> creates exactly 1 workflow for the 1 enabled channel.
	comp, _ := compRepo.GetCompany(ctx)
	_ = compRepo.UpdateStatus(ctx, comp.ID, "running")

	n, err = planner.PlanDate(ctx, now)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 workflow on first tick, got %d err=%v", n, err)
	}

	// Second tick on the same day must be deduplicated (0 new workflows).
	n, err = planner.PlanDate(ctx, now.Add(time.Hour))
	if err != nil || n != 0 {
		t.Fatalf("expected 0 duplicate workflows on same day, got %d err=%v", n, err)
	}
}
