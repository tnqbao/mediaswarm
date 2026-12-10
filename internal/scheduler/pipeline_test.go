package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/approval"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/media/ffmpeg"
	"github.com/tnqbao/mediaswarm/internal/production"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/provider/facebook"
	"github.com/tnqbao/mediaswarm/internal/provider/muse"
	"github.com/tnqbao/mediaswarm/internal/provider/news"
	"github.com/tnqbao/mediaswarm/internal/provider/telegram"
	"github.com/tnqbao/mediaswarm/internal/publishing"
	"github.com/tnqbao/mediaswarm/internal/research"
	"github.com/tnqbao/mediaswarm/internal/task"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type stubIntel struct{}

func (stubIntel) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "antigravity", Readiness: provider.ReadinessReady}, nil
}

func (stubIntel) Execute(_ context.Context, _ provider.AgentRequest) (provider.AgentResult, error) {
	return provider.AgentResult{Text: `{"title":"AI Milestone","caption":"Verified AI update","image_prompt":"Editorial illustration","source_refs":["https://example.com/news"]}`}, nil
}

type stubMuseDriver struct{ mediaURL string }

func (s stubMuseDriver) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "muse", Readiness: provider.ReadinessReady}, nil
}

func (s stubMuseDriver) Submit(_ context.Context, _ provider.GenerationRequest) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: "muse-e2e-1", Status: "completed", MediaURL: s.mediaURL}, nil
}

func (s stubMuseDriver) Status(_ context.Context, _ string) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: "muse-e2e-1", Status: "completed", MediaURL: s.mediaURL}, nil
}

func TestFullPipelineDailyPlannerToFacebookAndInsights(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "e2e_pipeline.db"))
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
	_ = compRepo.UpdateStatus(ctx, comp.ID, "running")
	channels, _ := compRepo.ListChannels(ctx)

	// Fixture RSS, PNG media, Telegram, and Facebook servers.
	rssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<rss version="2.0"><channel><title>Wire</title><item><title>AI News</title><link>https://example.com/news</link></item></channel></rss>`))
	}))
	defer rssSrv.Close()

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	_ = png.Encode(&pngBuf, img)
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBuf.Bytes())
	}))
	defer mediaSrv.Close()

	var (
		tgMu      sync.Mutex
		approveCB []string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tgMu.Lock()
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if rm, ok := body["reply_markup"].(map[string]any); ok {
				if rows, ok := rm["inline_keyboard"].([]any); ok && len(rows) > 0 {
					if first, ok := rows[0].([]any); ok && len(first) > 0 {
						if btn, ok := first[0].(map[string]any); ok {
							approveCB = append(approveCB, btn["callback_data"].(string))
						}
					}
				}
			}
		} else if strings.HasSuffix(r.URL.Path, "/sendPhoto") {
			_ = r.ParseMultipartForm(4 << 20)
			if rmRaw := r.FormValue("reply_markup"); rmRaw != "" {
				var rm struct {
					InlineKeyboard [][]telegram.InlineButton `json:"inline_keyboard"`
				}
				_ = json.Unmarshal([]byte(rmRaw), &rm)
				if len(rm.InlineKeyboard) > 0 && len(rm.InlineKeyboard[0]) > 0 {
					approveCB = append(approveCB, rm.InlineKeyboard[0][0].CallbackData)
				}
			}
		}
		tgMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer tgSrv.Close()

	fbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v27.0/page-1":
			_, _ = w.Write([]byte(`{"id":"page-1","name":"Pilot Page"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v27.0/page-1/photos":
			_, _ = w.Write([]byte(`{"id":"ph-1","post_id":"page-1_ph-1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/insights"):
			_, _ = w.Write([]byte(`{"data":[{"name":"post_media_view","values":[{"value":77}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fbSrv.Close()

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	queue := task.NewQueue(db.SQL())
	resSvc := research.NewService(research.NewRepository(db.SQL()), wfSvc, news.New())
	muURL, _ := url.Parse(mediaSrv.URL)
	prodSvc := production.NewService(production.NewRepository(db.SQL()), wfSvc, muse.New(stubMuseDriver{mediaURL: mediaSrv.URL + "/a.png"}, []string{muURL.Hostname()}), ffmpeg.New("ffmpeg", "ffprobe"), tmp)
	pubRepo, _ := publishing.NewRepository(db.SQL(), bytes.Repeat([]byte{3}, 32))
	pubSvc := publishing.NewService(pubRepo, wfSvc, facebook.New("v27.0").WithBaseURL(fbSrv.URL))
	if _, err := pubSvc.ConnectPage(ctx, publishing.ConnectPageInput{ChannelID: channels[0].ID, ExternalPageID: "page-1", AccessToken: "tok"}); err != nil {
		t.Fatalf("ConnectPage: %v", err)
	}

	tgClient := telegram.New("bot-tok", 1001, 1001).WithBaseURL(tgSrv.URL)
	apprSvc := approval.NewService(approval.NewRepository(db.SQL()), wfSvc, compRepo, tgClient, 1001, nil)
	pipeline := NewPipeline(db.SQL(), compRepo, wfSvc, resSvc, stubIntel{}, prodSvc, apprSvc, pubSvc, queue, []string{rssSrv.URL})
	apprSvc.WithOnApproved(pipeline.OnApproved)

	planner := NewDailyPlanner(db.SQL(), compRepo, wfSvc, queue, nil)
	runner := NewRunner(queue, compRepo, pipeline.Handlers(), Config{Workers: 1, LeaseTTL: time.Minute, MaxAttempts: 2}, nil)

	// 1. DailyPlanner creates 1 workflow + research task.
	if n, err := planner.PlanDate(ctx, time.Now().UTC()); err != nil || n != 1 {
		t.Fatalf("PlanDate: n=%d err=%v", n, err)
	}

	// 2. Worker runs research -> sends Gate 1 Telegram.
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("research stage failed: ran=%v err=%v", ran, err)
	}

	// 3. Owner approves Gate 1 -> hook enqueues produce task.
	if err := apprSvc.ProcessUpdate(ctx, telegram.Update{UpdateID: 1, CallbackQuery: &telegram.CallbackQuery{ID: "c1", From: telegram.User{ID: 1001}, Data: approveCB[0]}}); err != nil {
		t.Fatalf("Gate 1 approve: %v", err)
	}

	// 4. Worker runs produce -> Muse + QC -> sends Gate 2 Telegram preview.
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("produce stage failed: ran=%v err=%v", ran, err)
	}

	// 5. Owner approves Gate 2 -> hook enqueues publish task.
	if err := apprSvc.ProcessUpdate(ctx, telegram.Update{UpdateID: 2, CallbackQuery: &telegram.CallbackQuery{ID: "c2", From: telegram.User{ID: 1001}, Data: approveCB[1]}}); err != nil {
		t.Fatalf("Gate 2 approve: %v", err)
	}

	// 6. Worker runs publish -> Facebook Photo published -> enqueues insights.
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("publish stage failed: ran=%v err=%v", ran, err)
	}

	wfs, _ := wfSvc.ListWorkflows(ctx, 10)
	if len(wfs) != 1 || wfs[0].State != workflow.StatePublished {
		t.Fatalf("expected 1 PUBLISHED workflow, got %+v", wfs)
	}
}

type funcIntel func(ctx context.Context, req provider.AgentRequest) (provider.AgentResult, error)

func (f funcIntel) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "antigravity", Readiness: provider.ReadinessReady}, nil
}

func (f funcIntel) Execute(ctx context.Context, req provider.AgentRequest) (provider.AgentResult, error) {
	return f(ctx, req)
}

func TestCreativeModeSkipsRSSAndResearchRejectsUnverifiedSource(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "modes.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	_ = compRepo.EnsureSeeded(ctx, "news-ch")
	channels, _ := compRepo.ListChannels(ctx)
	newsCh := channels[0]

	rssHits := 0
	rssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rssHits++
		_, _ = w.Write([]byte(`<rss version="2.0"><channel><title>Wire</title><item><title>Real Story</title><link>https://example.com/real</link></item></channel></rss>`))
	}))
	defer rssSrv.Close()

	creativeCh, err := compRepo.CreateChannel(ctx, company.CreateChannelInput{
		Key:   "creative-ch",
		Topic: "Original midnight fiction",
		Config: company.ChannelConfig{
			ContentMode: company.ContentModeCreative,
			Locale:      "vi-VN",
			MediaType:   "image",
		},
	})
	if err != nil {
		t.Fatalf("create creative channel: %v", err)
	}

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{G: 200, A: 255})
	_ = png.Encode(&pngBuf, img)
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBuf.Bytes())
	}))
	defer mediaSrv.Close()

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	queue := task.NewQueue(db.SQL())
	resSvc := research.NewService(research.NewRepository(db.SQL()), wfSvc, news.New())
	muURL, _ := url.Parse(mediaSrv.URL)
	prodSvc := production.NewService(production.NewRepository(db.SQL()), wfSvc, muse.New(stubMuseDriver{mediaURL: mediaSrv.URL + "/c.png"}, []string{muURL.Hostname()}), ffmpeg.New("ffmpeg", "ffprobe"), tmp)

	// 1. Creative channel must skip RSS and pass QC with no source_refs.
	creativeIntel := funcIntel(func(_ context.Context, req provider.AgentRequest) (provider.AgentResult, error) {
		if !strings.Contains(req.Prompt, "Original midnight fiction") {
			t.Fatalf("expected channel topic in creative prompt, got: %s", req.Prompt)
		}
		return provider.AgentResult{Text: `{"title":"Đêm mưa","caption":"Một câu chuyện ngắn.","image_prompt":"Rainy street at night"}`}, nil
	})
	creativePipe := NewPipeline(db.SQL(), compRepo, wfSvc, resSvc, creativeIntel, prodSvc, nil, nil, queue, []string{rssSrv.URL})
	cwf, _ := wfSvc.CreateWorkflow(ctx, creativeCh.ID, nil)
	if err := creativePipe.handleResearch(ctx, task.Task{WorkflowID: cwf.ID}); err != nil {
		t.Fatalf("creative handleResearch: %v", err)
	}
	if rssHits != 0 {
		t.Fatalf("expected 0 RSS hits in creative mode, got %d", rssHits)
	}

	cwf, _ = wfSvc.GetWorkflow(ctx, cwf.ID)
	var propID, propDigest string
	_ = db.SQL().QueryRowContext(ctx, `SELECT id, digest FROM content_revisions WHERE workflow_id = ? AND kind = 'proposal'`, cwf.ID).Scan(&propID, &propDigest)
	if _, err := wfSvc.RecordApproval(ctx, cwf.ID, workflow.ApprovalInput{
		RevisionID: propID,
		Digest:     propDigest,
		Gate:       "gate1",
		Decision:   "approve",
		OperatorID: "owner",
	}); err != nil {
		t.Fatalf("approve creative gate1: %v", err)
	}
	if err := creativePipe.handleProduce(ctx, task.Task{WorkflowID: cwf.ID}); err != nil {
		t.Fatalf("creative handleProduce: %v", err)
	}
	cwf, _ = wfSvc.GetWorkflow(ctx, cwf.ID)
	if cwf.State != workflow.StateFinalReviewPending {
		t.Fatalf("expected creative workflow in FINAL_REVIEW_PENDING after QC, got %s", cwf.State)
	}

	// 2. Research channel must fetch RSS first and reject unverified source_refs.
	hallucinatingIntel := funcIntel(func(_ context.Context, req provider.AgentRequest) (provider.AgentResult, error) {
		if !strings.Contains(req.Prompt, "https://example.com/real") {
			t.Fatalf("expected fetched RSS URL in research prompt, got: %s", req.Prompt)
		}
		return provider.AgentResult{Text: `{"title":"Fake","caption":"Fake","image_prompt":"Art","source_refs":["https://fake.example/not-fetched"]}`}, nil
	})
	researchPipe := NewPipeline(db.SQL(), compRepo, wfSvc, resSvc, hallucinatingIntel, prodSvc, nil, nil, queue, []string{rssSrv.URL})
	rwf, _ := wfSvc.CreateWorkflow(ctx, newsCh.ID, nil)
	if err := researchPipe.handleResearch(ctx, task.Task{WorkflowID: rwf.ID}); err == nil {
		t.Fatal("expected research handleResearch to reject unverified source_ref")
	}
	if rssHits != 1 {
		t.Fatalf("expected 1 RSS fetch in research mode, got %d", rssHits)
	}
}

type stubReconcileFB struct {
	mu             sync.Mutex
	reconcileCalls int
}

func (s *stubReconcileFB) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "facebook", Readiness: provider.ReadinessReady}, nil
}

func (s *stubReconcileFB) VerifyConnection(_ context.Context, _ provider.Channel) (provider.Capabilities, error) {
	return provider.Capabilities{CanPublishPhoto: true, CanPublishReel: true, CanReadInsights: true}, nil
}

func (s *stubReconcileFB) Publish(_ context.Context, _ provider.PublicationRequest) (provider.PublicationReceipt, error) {
	return provider.PublicationReceipt{RemoteID: "vid-1", Status: "processing"}, nil
}

func (s *stubReconcileFB) Reconcile(_ context.Context, _ provider.Channel, remoteID string) (provider.PublicationReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconcileCalls++
	if s.reconcileCalls < 3 {
		return provider.PublicationReceipt{RemoteID: remoteID, Status: "processing"}, nil
	}
	return provider.PublicationReceipt{RemoteID: remoteID, Status: "published", Permalink: "https://fb.example/vid-1"}, nil
}

func (s *stubReconcileFB) Insights(_ context.Context, _ provider.InsightsRequest) (provider.InsightsSnapshot, error) {
	v := float64(123)
	return provider.InsightsSnapshot{
		Period: "lifetime",
		Metrics: map[string]*float64{
			"post_media_view": &v,
		},
	}, nil
}

func TestReconcileLoopProcessingToPublishedAndInsights(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "reconcile.db"))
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
	_ = compRepo.UpdateStatus(ctx, comp.ID, "running")
	channels, _ := compRepo.ListChannels(ctx)

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	queue := task.NewQueue(db.SQL())
	fb := &stubReconcileFB{}
	pubRepo, _ := publishing.NewRepository(db.SQL(), bytes.Repeat([]byte{5}, 32))
	pubSvc := publishing.NewService(pubRepo, wfSvc, fb)
	if _, err := pubSvc.ConnectPage(ctx, publishing.ConnectPageInput{ChannelID: channels[0].ID, ExternalPageID: "page-r", AccessToken: "tok"}); err != nil {
		t.Fatalf("ConnectPage: %v", err)
	}

	// Prepare a workflow in PUBLISHING with a processing publication.
	wf, err := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}
	_, _ = db.SQL().ExecContext(ctx, `UPDATE workflows SET state = 'PUBLISHING' WHERE id = ?`, wf.ID)

	rev, _ := wfSvc.CreateRevision(ctx, wf.ID, "final", nil, `{"caption":"ok","media_type":"image"}`)
	pub, attID, err := pubRepo.CreatePublicationAndAttempt(ctx, wf.ID, rev.ID, channels[0].ID, "photo")
	if err != nil {
		t.Fatalf("CreatePublicationAndAttempt: %v", err)
	}
	_ = pubRepo.UpdatePublicationResult(ctx, pub.ID, attID, "processing", "vid-1", "", "processing")

	pipeline := NewPipeline(db.SQL(), compRepo, wfSvc, nil, nil, nil, nil, pubSvc, queue, nil)
	runner := NewRunner(queue, compRepo, pipeline.Handlers(), Config{Workers: 1, LeaseTTL: time.Minute, MaxAttempts: 2}, nil)

	// Pause the company: reconcile must still run to resolve in-flight publications.
	_ = compRepo.UpdateStatus(ctx, comp.ID, "paused")
	_, _ = queue.Enqueue(ctx, wf.ID, nil, "reconcile", 5, time.Now().UTC().Add(-time.Second))

	for i := 0; i < 3; i++ {
		_, _ = db.SQL().ExecContext(ctx, `UPDATE tasks SET run_after = ? WHERE type = 'reconcile' AND status = 'queued'`, time.Now().UTC().Add(-time.Second).Format(time.RFC3339))
		if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
			t.Fatalf("reconcile step %d failed: ran=%v err=%v", i+1, ran, err)
		}
	}

	wf, _ = wfSvc.GetWorkflow(ctx, wf.ID)
	if wf.State != workflow.StatePublished {
		t.Fatalf("expected PUBLISHED after 3 reconcile ticks, got %s", wf.State)
	}

	// Resume company and run enqueued insights task.
	_ = compRepo.UpdateStatus(ctx, comp.ID, "running")
	_, _ = db.SQL().ExecContext(ctx, `UPDATE tasks SET run_after = ? WHERE type = 'insights' AND status = 'queued'`, time.Now().UTC().Add(-time.Second).Format(time.RFC3339))
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("insights stage failed: ran=%v err=%v", ran, err)
	}

	var metricVal float64
	if err := db.SQL().QueryRowContext(ctx, `SELECT value FROM insights WHERE publication_id = ? AND metric = 'post_media_view'`, pub.ID).Scan(&metricVal); err != nil {
		t.Fatalf("expected persisted post_media_view insight: %v", err)
	}
	if metricVal != 123 {
		t.Fatalf("expected post_media_view=123, got %v", metricVal)
	}
}
