package production

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/provider/muse"
	"github.com/tnqbao/mediaswarm/internal/provider/news"
	"github.com/tnqbao/mediaswarm/internal/research"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type fixtureMuseDriver struct {
	mediaURL string
}

func (f fixtureMuseDriver) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "muse", Readiness: provider.ReadinessReady, CheckedAt: time.Now().UTC()}, nil
}

func (f fixtureMuseDriver) Submit(_ context.Context, _ provider.GenerationRequest) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: "muse-job-1", Status: "completed", MediaURL: f.mediaURL}, nil
}

func (f fixtureMuseDriver) Status(_ context.Context, _ string) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: "muse-job-1", Status: "completed", MediaURL: f.mediaURL}, nil
}

func TestResearchToProductionAndQCPipeline(t *testing.T) {
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "e2e.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO companies (id, name, timezone, settings, status, created_at, updated_at) VALUES ('comp-1', 'MediaSwarm', 'UTC', '{}', 'running', '2026-12-09T00:00:00Z', '2026-12-09T00:00:00Z')`)
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO channels (id, company_id, key, topic, locale_config, schedule_config, daily_target, enabled, created_at, updated_at) VALUES ('ch-1', 'comp-1', 'tech-news', 'Tech', '{}', '{}', 1, 1, '2026-12-09T00:00:00Z', '2026-12-09T00:00:00Z')`)

	rssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss version="2.0"><channel><title>Wire</title><item><title>AI Update</title><link>https://example.com/ai</link></item></channel></rss>`))
	}))
	defer rssSrv.Close()

	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png-artifact-bytes"))
	}))
	defer mediaSrv.Close()

	u, _ := url.Parse(mediaSrv.URL)
	wfSvc := workflow.NewService(db.SQL())
	resSvc := research.NewService(db.SQL(), wfSvc, news.New())
	museClient := muse.New(fixtureMuseDriver{mediaURL: mediaSrv.URL + "/img.png"}, []string{u.Hostname()})
	prodSvc := NewService(db.SQL(), wfSvc, museClient, tmp)

	wf, err := wfSvc.CreateWorkflow(ctx, "ch-1", nil)
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	propRev, err := resSvc.Run(ctx, wf.ID, provider.ResearchRequest{FeedURLs: []string{rssSrv.URL}, MaxItems: 5}, research.Proposal{
		ChannelID: "ch-1", Topic: "Tech", Angle: "Summary", Format: "photo", Locale: "en-US",
	})
	if err != nil {
		t.Fatalf("Research Run: %v", err)
	}

	// Gate 1 Approval
	wf, err = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{
		Gate: "gate1", RevisionID: propRev.ID, Digest: propRev.Digest, Decision: "approve", OperatorID: "ceo-1",
	})
	if err != nil || wf.State != workflow.StateIdeaApproved {
		t.Fatalf("Gate 1 approval failed: state=%s err=%v", wf.State, err)
	}

	// Production + QC
	finalRev, qc, err := prodSvc.ProduceAndReview(ctx, wf.ID, ContentBrief{
		ProposalRevisionID: propRev.ID,
		Title:              "AI Update",
		Caption:            "Latest AI summary",
		Locale:             "en-US",
		MediaType:          provider.MediaImage,
		Prompt:             "Editorial tech illustration",
		SourceRefs:         []string{"https://example.com/ai"},
	})
	if err != nil || !qc.Passed {
		t.Fatalf("ProduceAndReview failed: qc=%+v err=%v", qc, err)
	}

	// Gate 2 Approval
	wf, err = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{
		Gate: "gate2", RevisionID: finalRev.ID, Digest: finalRev.Digest, Decision: "approve", OperatorID: "ceo-1",
	})
	if err != nil || wf.State != workflow.StateFinalApproved {
		t.Fatalf("Gate 2 approval failed: state=%s err=%v", wf.State, err)
	}
}
