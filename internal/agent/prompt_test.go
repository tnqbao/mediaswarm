package agent

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/database"
)

func TestPromptVersioningActivateRollbackAndDeterministicRender(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "prompts.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	repo := NewRepository(db.SQL())
	if err := repo.EnsureDefaultPrompts(ctx); err != nil {
		t.Fatalf("EnsureDefaultPrompts: %v", err)
	}

	v1, err := repo.GetActivePrompt(ctx, PromptKeyCreativeProposal)
	if err != nil || v1.Version != 1 {
		t.Fatalf("expected active v1, got %+v err=%v", v1, err)
	}

	v2, err := repo.CreatePromptVersion(ctx, PromptKeyCreativeProposal, "V2 template for {{topic}}", "v1", "owner")
	if err != nil || v2.Version != 2 {
		t.Fatalf("expected created v2, got %+v err=%v", v2, err)
	}

	// Activate v2, then rollback to v1; v2 history must remain intact.
	if err := repo.ActivatePromptVersion(ctx, PromptKeyCreativeProposal, 2); err != nil {
		t.Fatalf("activate v2: %v", err)
	}
	active, _ := repo.GetActivePrompt(ctx, PromptKeyCreativeProposal)
	if active.Version != 2 {
		t.Fatalf("expected active v2, got %d", active.Version)
	}

	if err := repo.ActivatePromptVersion(ctx, PromptKeyCreativeProposal, 1); err != nil {
		t.Fatalf("rollback v1: %v", err)
	}
	active, _ = repo.GetActivePrompt(ctx, PromptKeyCreativeProposal)
	if active.Version != 1 {
		t.Fatalf("expected active v1 after rollback, got %d", active.Version)
	}

	versions, err := repo.ListPromptVersions(ctx, PromptKeyCreativeProposal)
	if err != nil || len(versions) != 2 {
		t.Fatalf("expected 2 immutable versions retained, got %d err=%v", len(versions), err)
	}

	// Deterministic render and input hash.
	r1, h1 := RenderPrompt(v2.Template, map[string]string{"topic": "Night city"})
	r2, h2 := RenderPrompt(v2.Template, map[string]string{"topic": "Night city"})
	if r1 != "V2 template for Night city" || r1 != r2 || h1 != h2 {
		t.Fatalf("expected deterministic render/hash, got (%q,%q) vs (%q,%q)", r1, h1, r2, h2)
	}
}
