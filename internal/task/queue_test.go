package task

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/database"
)

func setupQueueDB(t *testing.T) (*database.DB, string) {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO companies (id, name, timezone, settings, status, created_at, updated_at) VALUES ('comp-1', 'MediaSwarm', 'UTC', '{}', 'paused', '2026-12-09T00:00:00Z', '2026-12-09T00:00:00Z')`)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO channels (id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled, created_at, updated_at) VALUES ('ch-1', 'comp-1', 'tech-news', 'Tech', '{}', '{}', 1, 1, '2026-12-09T00:00:00Z', '2026-12-09T00:00:00Z')`)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO workflows (id, channel_id, state, version, created_at, updated_at) VALUES ('wf-1', 'ch-1', 'PLANNED', 1, '2026-12-09T00:00:00Z', '2026-12-09T00:00:00Z')`)

	return db, "wf-1"
}

func TestQueueClaimCompleteAndLeaseRecovery(t *testing.T) {
	db, wfID := setupQueueDB(t)
	q := NewQueue(db.SQL())
	ctx := context.Background()

	_, err := q.Enqueue(ctx, wfID, nil, "research", 10, time.Now().UTC().Add(-time.Second))
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}

	claimed, err := q.Claim(ctx, "worker-1", -time.Second)
	if err != nil || claimed == nil {
		t.Fatalf("Claim failed: %v", err)
	}

	// Wrong owner cannot complete or heartbeat
	if err := q.Complete(ctx, claimed.ID, "wrong-worker"); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("expected ErrNotOwned for wrong owner, got %v", err)
	}

	// Second claim while running must return nil
	second, err := q.Claim(ctx, "worker-2", time.Minute)
	if err != nil || second != nil {
		t.Fatalf("expected nil on concurrent claim, got %+v err=%v", second, err)
	}

	// Expired lease recovers task back to queued
	recovered, err := q.RecoverExpiredLeases(ctx)
	if err != nil || recovered != 1 {
		t.Fatalf("expected 1 recovered task, got %d err=%v", recovered, err)
	}

	reclaimed, err := q.Claim(ctx, "worker-2", time.Minute)
	if err != nil || reclaimed == nil || reclaimed.Attempts != 2 {
		t.Fatalf("expected reclaimed task with attempts=2, got %+v err=%v", reclaimed, err)
	}

	if err := q.Heartbeat(ctx, reclaimed.ID, "worker-2", time.Minute); err != nil {
		t.Fatalf("Heartbeat failed: %v", err)
	}

	if err := q.Complete(ctx, reclaimed.ID, "worker-2"); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
}
