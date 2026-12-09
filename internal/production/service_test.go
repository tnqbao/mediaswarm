package production

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/media/ffmpeg"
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

func validPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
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

	pngBytes := validPNGBytes(t)
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer mediaSrv.Close()

	u, _ := url.Parse(mediaSrv.URL)
	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	resSvc := research.NewService(research.NewRepository(db.SQL()), wfSvc, news.New())
	museClient := muse.New(fixtureMuseDriver{mediaURL: mediaSrv.URL + "/img.png"}, []string{u.Hostname()})
	prodSvc := NewService(NewRepository(db.SQL()), wfSvc, museClient, ffmpeg.New("ffmpeg", "ffprobe"), tmp)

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

	wf, err = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{
		Gate: "gate1", RevisionID: propRev.ID, Digest: propRev.Digest, Decision: "approve", OperatorID: "ceo-1",
	})
	if err != nil || wf.State != workflow.StateIdeaApproved {
		t.Fatalf("Gate 1 approval failed: state=%s err=%v", wf.State, err)
	}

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

	wf, err = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{
		Gate: "gate2", RevisionID: finalRev.ID, Digest: finalRev.Digest, Decision: "approve", OperatorID: "ceo-1",
	})
	if err != nil || wf.State != workflow.StateFinalApproved {
		t.Fatalf("Gate 2 approval failed: state=%s err=%v", wf.State, err)
	}

	// Negative test: arbitrary non-image bytes must fail QC and transition to BLOCKED
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("not-a-valid-png"))
	}))
	defer badSrv.Close()

	bu, _ := url.Parse(badSrv.URL)
	badMuse := muse.New(fixtureMuseDriver{mediaURL: badSrv.URL + "/bad.png"}, []string{bu.Hostname()})
	badProd := NewService(NewRepository(db.SQL()), wfSvc, badMuse, ffmpeg.New("ffmpeg", "ffprobe"), tmp)

	wf2, _ := wfSvc.CreateWorkflow(ctx, "ch-1", nil)
	prop2, _ := resSvc.Run(ctx, wf2.ID, provider.ResearchRequest{FeedURLs: []string{rssSrv.URL}, MaxItems: 1}, research.Proposal{ChannelID: "ch-1"})
	_, _ = wfSvc.RecordApproval(ctx, wf2.ID, workflow.ApprovalInput{Gate: "gate1", RevisionID: prop2.ID, Digest: prop2.Digest, Decision: "approve", OperatorID: "ceo-1"})

	_, badQC, err := badProd.ProduceAndReview(ctx, wf2.ID, ContentBrief{
		ProposalRevisionID: prop2.ID, Title: "Bad", Caption: "Bad", Locale: "en-US", MediaType: provider.MediaImage, Prompt: "test", SourceRefs: []string{"https://example.com/ai"},
	})
	if err != nil || badQC.Passed {
		t.Fatalf("expected QC failure for arbitrary bytes, got passed=%v err=%v", badQC.Passed, err)
	}

	got2, _ := wfSvc.GetWorkflow(ctx, wf2.ID)
	if got2.State != workflow.StateBlocked {
		t.Fatalf("expected BLOCKED workflow state on invalid media, got %s", got2.State)
	}
}

func TestValidateImageContent_WebPFallback(t *testing.T) {
	stubProbe := ffmpeg.New("ffmpeg", "ffprobe").WithRunner(func(_ context.Context, _ string, _ []string) ([]byte, error) {
		return []byte(`{"streams":[{"codec_type":"video","codec_name":"webp","width":498,"height":623}],"format":{"size":"1024"}}`), nil
	})

	svc := &Service{processor: stubProbe}
	tmpPath := filepath.Join(t.TempDir(), "sample.webp")
	// Minimal non-PNG file so stdlib image.DecodeConfig falls back to ffprobe.
	if err := writeTestFile(tmpPath, []byte("RIFFxxxxWEBPVP8 ")); err != nil {
		t.Fatalf("write webp fixture: %v", err)
	}

	if err := svc.validateImageContent(context.Background(), tmpPath); err != nil {
		t.Fatalf("expected webp image to pass via ffprobe fallback, got %v", err)
	}
}

func writeTestFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}

type delayedMuseDriver struct {
	pollsUntilDone int
	polls          int
}

func (d *delayedMuseDriver) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "muse", Readiness: provider.ReadinessReady}, nil
}

func (d *delayedMuseDriver) Submit(_ context.Context, _ provider.GenerationRequest) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: "job-slow", Status: "running"}, nil
}

func (d *delayedMuseDriver) Status(_ context.Context, id string) (provider.GenerationJob, error) {
	d.polls++
	if d.polls < d.pollsUntilDone {
		return provider.GenerationJob{ProviderJobID: id, Status: "running"}, nil
	}
	return provider.GenerationJob{ProviderJobID: id, Status: "completed"}, nil
}

func TestAwaitCompletionExceedsOldTenPollLimit(t *testing.T) {
	driver := &delayedMuseDriver{pollsUntilDone: 15}
	svc := (&Service{media: muse.New(driver, nil)}).WithPolling(time.Millisecond, 5*time.Second)

	job, err := svc.awaitCompletion(context.Background(), provider.GenerationJob{ProviderJobID: "job-slow", Status: "running"})
	if err != nil || job.Status != "completed" || driver.polls != 15 {
		t.Fatalf("expected completion after 15 polls, got job=%+v polls=%d err=%v", job, driver.polls, err)
	}
}
