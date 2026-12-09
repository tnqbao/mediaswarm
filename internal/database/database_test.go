package database

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOpenAndMigrateUp(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	if err := db.Ping(ctx); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}

	applied, err := db.MigrateUp(ctx)
	if err != nil {
		t.Fatalf("MigrateUp failed: %v", err)
	}

	if applied == 0 {
		t.Fatal("expected at least one applied migration")
	}

	secondApplied, err := db.MigrateUp(ctx)
	if err != nil {
		t.Fatalf("idempotent MigrateUp failed: %v", err)
	}

	if secondApplied != 0 {
		t.Fatalf("expected 0 migrations on second run, got %d", secondApplied)
	}
}
