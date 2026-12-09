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

func TestSchedulerRespectsPauseScheduleTimeAndLeaseRecovery(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "sched.db"))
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

	channels, _ := compRepo.ListChannels(ctx)
	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	wf, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)

	queue := task.NewQueue(db.SQL())
	executed := 0
	runner := NewRunner(queue, compRepo, map[string]TaskHandler{
		"publish": func(_ context.Context, _ task.Task) error {
			executed++
			return nil
		},
	}, Config{Workers: 1, LeaseTTL: time.Minute, MaxAttempts: 2}, nil)

	// 1. Due task must NOT run while company is paused.
	if _, err := runner.SchedulePublication(ctx, wf.ID, time.Now().UTC().Add(-time.Second)); err != nil {
		t.Fatalf("schedule due task: %v", err)
	}

	ran, err := runner.RunOnce(ctx, "w-1")
	if err != nil || ran || executed != 0 {
		t.Fatalf("expected paused company to skip work, got ran=%v executed=%d err=%v", ran, executed, err)
	}

	// 2. Resume company -> due task runs.
	comp, _ := compRepo.GetCompany(ctx)
	if err := compRepo.UpdateStatus(ctx, comp.ID, "running"); err != nil {
		t.Fatalf("resume company: %v", err)
	}

	ran, err = runner.RunOnce(ctx, "w-1")
	if err != nil || !ran || executed != 1 {
		t.Fatalf("expected resumed company to execute due task, got ran=%v executed=%d err=%v", ran, executed, err)
	}

	// 3. Future scheduled task must NOT run early.
	if _, err := runner.SchedulePublication(ctx, wf.ID, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("schedule future task: %v", err)
	}

	ran, err = runner.RunOnce(ctx, "w-1")
	if err != nil || ran || executed != 1 {
		t.Fatalf("expected future task not to run early, got ran=%v executed=%d err=%v", ran, executed, err)
	}

	// 4. Expired lease is recovered and executed.
	dueTask, _ := runner.SchedulePublication(ctx, wf.ID, time.Now().UTC().Add(-time.Minute))
	_, _ = db.SQL().ExecContext(ctx, `UPDATE tasks SET status = 'running', lease_owner = 'dead-worker', lease_until = '2020-01-01T00:00:00Z' WHERE id = ?`, dueTask.ID)

	ran, err = runner.RunOnce(ctx, "w-2")
	if err != nil || !ran || executed != 2 {
		t.Fatalf("expected expired lease to be recovered and executed, got ran=%v executed=%d err=%v", ran, executed, err)
	}
}
