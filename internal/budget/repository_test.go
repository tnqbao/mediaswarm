package budget

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
)

func TestBudgetConcurrentReservationIdempotencyAndUnknownRetention(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "budget.db"))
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

	repo := NewRepository(db.SQL())
	if _, err := repo.UpsertLimit(ctx, UpsertLimitInput{
		ScopeType:  ScopeCompany,
		ScopeID:    comp.ID,
		Provider:   "muse",
		Operation:  "image",
		DailyLimit: 1,
	}); err != nil {
		t.Fatalf("UpsertLimit: %v", err)
	}

	// 1. Two concurrent workers competing for the last 1 slot: exactly 1 succeeds.
	var okCount atomic.Int32
	var errCount atomic.Int32
	var wg sync.WaitGroup
	for _, opKey := range []string{"gen:wf1:rev1", "gen:wf2:rev1"} {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			if err := repo.Reserve(ctx, key, "2026-12-10", comp.ID, channels[0].ID, "muse", "image"); err == nil {
				okCount.Add(1)
			} else if errors.Is(err, ErrBudgetExceeded) {
				errCount.Add(1)
			}
		}(opKey)
	}
	wg.Wait()

	if okCount.Load() != 1 || errCount.Load() != 1 {
		t.Fatalf("expected 1 success and 1 ErrBudgetExceeded, got ok=%d exceeded=%d", okCount.Load(), errCount.Load())
	}

	// 2. Retrying the winning operation key is idempotent and does not fail.
	winningKey := "gen:wf1:rev1"
	if err := repo.Reserve(ctx, winningKey, "2026-12-10", comp.ID, channels[0].ID, "muse", "image"); err != nil {
		winningKey = "gen:wf2:rev1"
		if err2 := repo.Reserve(ctx, winningKey, "2026-12-10", comp.ID, channels[0].ID, "muse", "image"); err2 != nil {
			t.Fatalf("expected idempotent retry to succeed, got %v", err2)
		}
	}

	// 3. Marking unknown retains capacity; a new operation must still be rejected.
	_ = repo.Settle(ctx, winningKey, StatusUnknown)
	if err := repo.Reserve(ctx, "gen:wf3:rev1", "2026-12-10", comp.ID, channels[0].ID, "muse", "image"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded while prior reservation is unknown, got %v", err)
	}

	// 4. Unknown observed amount is persisted as NULL (nil), never fabricated as 0.
	if err := repo.RecordUsage(ctx, UsageRecord{
		Provider:       "muse",
		ChannelID:      channels[0].ID,
		OperationKey:   winningKey,
		UsageType:      "credits",
		ObservedAmount: nil,
		Unit:           "credits",
	}); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	recs, err := repo.QueryUsage(ctx, "", "", channels[0].ID)
	if err != nil || len(recs) != 1 || recs[0].ObservedAmount != nil {
		t.Fatalf("expected 1 usage record with nil ObservedAmount, got %+v err=%v", recs, err)
	}
}
