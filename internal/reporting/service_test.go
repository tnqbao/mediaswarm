package reporting

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
)

func TestDailyReportTimezoneWindowConfirmedCountsAndUnknownMetrics(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "reports.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	_ = compRepo.EnsureSeeded(ctx, "main")
	channels, _ := compRepo.ListChannels(ctx)
	chID := channels[0].ID

	// 2026-12-10 02:00 Asia/Ho_Chi_Minh == 2026-12-09T19:00:00Z (inside local 2026-12-10).
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO workflows (id, channel_id, state, version, created_at, updated_at) VALUES ('wf-pub', ?, 'PUBLISHED', 1, '2026-12-09T19:00:00Z', '2026-12-09T19:30:00Z')`, chID)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO workflows (id, channel_id, state, version, created_at, updated_at) VALUES ('wf-proc', ?, 'PUBLISHING', 1, '2026-12-09T20:00:00Z', '2026-12-09T20:10:00Z')`, chID)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO content_revisions (id, workflow_id, kind, revision_no, payload_json, digest, created_at) VALUES ('rev-1', 'wf-pub', 'final', 1, '{}', 'd1', '2026-12-09T19:05:00Z')`)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO content_revisions (id, workflow_id, kind, revision_no, payload_json, digest, created_at) VALUES ('rev-2', 'wf-proc', 'final', 1, '{}', 'd2', '2026-12-09T20:05:00Z')`)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO publications (id, workflow_id, final_revision_id, channel_id, state, remote_ids_json) VALUES ('pub-1', 'wf-pub', 'rev-1', ?, 'published', '{}')`, chID)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO publications (id, workflow_id, final_revision_id, channel_id, state, remote_ids_json) VALUES ('pub-2', 'wf-proc', 'rev-2', ?, 'processing', '{}')`, chID)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO insights (id, publication_id, channel_id, metric, value, period, collected_at) VALUES ('ins-1', 'pub-1', ?, 'post_media_view', NULL, 'lifetime', '2026-12-09T21:00:00Z')`, chID)

	svc := NewService(db.SQL(), compRepo)
	rep, err := svc.BuildDailyReport(ctx, ReportTypeDailySummary, "2026-12-10", "Asia/Ho_Chi_Minh")
	if err != nil {
		t.Fatalf("BuildDailyReport: %v", err)
	}

	if len(rep.Channels) != 1 {
		t.Fatalf("expected 1 channel report, got %d", len(rep.Channels))
	}
	ch := rep.Channels[0]
	if ch.WorkflowsCreated != 2 || ch.PublishedConfirmed != 1 || ch.ProcessingOrUnknown != 1 {
		t.Fatalf("unexpected channel counts: %+v", ch)
	}
	if len(ch.Insights) != 1 || ch.Insights[0].Value != nil {
		t.Fatalf("expected unknown (nil) insight preserved honestly, got %+v", ch.Insights)
	}

	s1, err := svc.PersistSnapshot(ctx, rep)
	if err != nil {
		t.Fatalf("PersistSnapshot 1: %v", err)
	}
	s2, err := svc.PersistSnapshot(ctx, rep)
	if err != nil || s2.ID != s1.ID {
		t.Fatalf("expected idempotent snapshot ID %s, got %s err=%v", s1.ID, s2.ID, err)
	}

	text := FormatTelegramSummary(s1)
	if !strings.Contains(text, "Đã đăng: 1 bài") || !strings.Contains(text, "chưa có dữ liệu") {
		t.Fatalf("unexpected Telegram summary: %s", text)
	}
}
