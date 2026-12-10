package ops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/provider"
)

type stubChecker struct {
	health provider.ProviderHealth
}

func (s stubChecker) Health(_ context.Context) (provider.ProviderHealth, error) {
	return s.health, nil
}

func TestBackupAndRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	_ = os.MkdirAll(dataDir, 0o750)

	dbPath := filepath.Join(dataDir, "mediaswarm.db")
	db, err := database.Open(dbPath)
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

	_ = os.WriteFile(filepath.Join(dataDir, "master.key"), []byte("0123456789abcdef0123456789abcdef"), 0o600)
	_ = os.WriteFile(filepath.Join(dataDir, "muse-sessions.enc"), []byte("encrypted-session"), 0o600)

	archivePath := filepath.Join(tmp, "backup.tar.gz")
	manifest, err := CreateBackup(ctx, db.SQL(), BackupOptions{
		DBPath:   dbPath,
		DataDir:  dataDir,
		DestPath: archivePath,
	})
	if err != nil {
		t.Fatalf("CreateBackup failed: %v", err)
	}

	if len(manifest.Files) != 3 {
		t.Fatalf("expected 3 files in backup manifest, got %v", manifest.Files)
	}

	dryRes, err := RestoreBackup(archivePath, "", true)
	if err != nil || !dryRes.DryRun || len(dryRes.Files) != 3 {
		t.Fatalf("dry-run restore failed: %+v err=%v", dryRes, err)
	}

	restoreDir := filepath.Join(tmp, "restored")
	res, err := RestoreBackup(archivePath, restoreDir, false)
	if err != nil || res.DryRun {
		t.Fatalf("restore failed: %+v err=%v", res, err)
	}

	restoredDB, err := database.Open(filepath.Join(restoreDir, "mediaswarm.db"))
	if err != nil {
		t.Fatalf("open restored db: %v", err)
	}
	defer func() { _ = restoredDB.Close() }()

	restoredRepo := company.NewRepository(restoredDB.SQL())
	channels, err := restoredRepo.ListChannels(ctx)
	if err != nil || len(channels) != 1 || channels[0].Key != "main" {
		t.Fatalf("expected restored channel 'main', got %+v err=%v", channels, err)
	}
}

func TestOpsControllerHealthAndOverview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	_, _ = db.MigrateUp(ctx)

	compRepo := company.NewRepository(db.SQL())
	_ = compRepo.EnsureSeeded(ctx, "main")

	ctrl := NewController(db.SQL(), compRepo, stubChecker{
		health: provider.ProviderHealth{
			Provider:  "antigravity",
			Readiness: provider.ReadinessReady,
		},
	})

	router := gin.New()
	ctrl.RegisterRoutes(router.Group("/api/v1"))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health/providers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for provider health, got %d", rec.Code)
	}

	var healthResp struct {
		Providers []provider.ProviderHealth `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &healthResp); err != nil {
		t.Fatalf("parse health response: %v", err)
	}
	if len(healthResp.Providers) != 3 || healthResp.Providers[2].Provider != "douyin" || healthResp.Providers[2].Readiness != provider.ReadinessBlocked {
		t.Fatalf("unexpected provider health payload: %+v", healthResp.Providers)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/ops/overview", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for ops overview, got %d", rec2.Code)
	}

	var ov Overview
	if err := json.Unmarshal(rec2.Body.Bytes(), &ov); err != nil {
		t.Fatalf("parse overview: %v", err)
	}
	if ov.Company.Name != "MediaSwarm" || len(ov.Channels) != 1 {
		t.Fatalf("unexpected overview: %+v", ov)
	}
}
