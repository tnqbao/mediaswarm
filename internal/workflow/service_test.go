package workflow

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/database"
)

func setupTestDB(t *testing.T) (*database.DB, string) {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "wf.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	_, err = db.SQL().ExecContext(ctx, `INSERT INTO companies (id, name, timezone, settings, status, created_at, updated_at) VALUES ('comp-1', 'MediaSwarm', 'UTC', '{}', 'paused', '2026-12-09T00:00:00Z', '2026-12-09T00:00:00Z')`)
	if err != nil {
		t.Fatalf("seed company: %v", err)
	}

	_, err = db.SQL().ExecContext(ctx, `INSERT INTO channels (id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled, created_at, updated_at) VALUES ('ch-1', 'comp-1', 'tech-news', 'Tech', '{}', '{}', 1, 1, '2026-12-09T00:00:00Z', '2026-12-09T00:00:00Z')`)
	if err != nil {
		t.Fatalf("seed channel: %v", err)
	}

	return db, "ch-1"
}

func TestWorkflowTransitionsAndApprovals(t *testing.T) {
	db, channelID := setupTestDB(t)
	svc := NewService(NewRepository(db.SQL()))
	ctx := context.Background()

	wf, err := svc.CreateWorkflow(ctx, channelID, nil)
	if err != nil {
		t.Fatalf("CreateWorkflow failed: %v", err)
	}

	// Invalid transition must fail
	if _, err := svc.Transition(ctx, wf.ID, wf.Version, StatePublished); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition, got %v", err)
	}

	wf, err = svc.Transition(ctx, wf.ID, wf.Version, StateResearching)
	if err != nil {
		t.Fatalf("Transition to RESEARCHING failed: %v", err)
	}

	// Optimistic lock conflict
	if _, err := svc.Transition(ctx, wf.ID, 1, StateIdeaReviewPending); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	wf, err = svc.Transition(ctx, wf.ID, wf.Version, StateIdeaReviewPending)
	if err != nil {
		t.Fatalf("Transition to IDEA_REVIEW_PENDING failed: %v", err)
	}

	// Direct transition to IDEA_APPROVED without approval record must fail
	if _, err := svc.Transition(ctx, wf.ID, wf.Version, StateIdeaApproved); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired, got %v", err)
	}

	rev, err := svc.CreateRevision(ctx, wf.ID, "proposal", nil, `{"idea":"Go 1.25"}`)
	if err != nil || rev.RevisionNo != 1 {
		t.Fatalf("CreateRevision failed: rev=%+v err=%v", rev, err)
	}

	// Digest mismatch must fail
	_, err = svc.RecordApproval(ctx, wf.ID, ApprovalInput{
		Gate: "gate1", RevisionID: rev.ID, Digest: "tampered", Decision: "approve", OperatorID: "ceo-1",
	})
	if !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}

	// Valid Gate 1 approval
	wf, err = svc.RecordApproval(ctx, wf.ID, ApprovalInput{
		Gate: "gate1", RevisionID: rev.ID, Digest: rev.Digest, Decision: "approve", OperatorID: "ceo-1",
	})
	if err != nil || wf.State != StateIdeaApproved {
		t.Fatalf("expected IDEA_APPROVED, got %s err=%v", wf.State, err)
	}

	events, err := svc.ListEvents(ctx, 0, 50)
	if err != nil || len(events) < 4 {
		t.Fatalf("expected persisted events, got %d err=%v", len(events), err)
	}
}
