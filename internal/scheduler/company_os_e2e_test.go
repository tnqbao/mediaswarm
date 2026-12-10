package scheduler

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/agent"
	"github.com/tnqbao/mediaswarm/internal/analytics"
	"github.com/tnqbao/mediaswarm/internal/budget"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/media/ffmpeg"
	"github.com/tnqbao/mediaswarm/internal/production"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/provider/facebook"
	"github.com/tnqbao/mediaswarm/internal/provider/muse"
	"github.com/tnqbao/mediaswarm/internal/provider/news"
	"github.com/tnqbao/mediaswarm/internal/publishing"
	"github.com/tnqbao/mediaswarm/internal/reporting"
	"github.com/tnqbao/mediaswarm/internal/research"
	"github.com/tnqbao/mediaswarm/internal/task"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

func TestAICompanyOSEndToEndLoop(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "company_os_e2e.db"))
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
	chID := channels[0].ID

	agentRepo := agent.NewRepository(db.SQL())
	_ = agentRepo.EnsureSeeded(ctx, comp.ID)
	_ = agentRepo.EnsureDefaultPrompts(ctx)

	budgetRepo := budget.NewRepository(db.SQL())
	_ = budgetRepo.EnsureDefaultLimits(ctx, comp.ID)

	rssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<rss version="2.0"><channel><title>Wire</title><item><title>AI Launch</title><link>https://example.com/launch</link></item></channel></rss>`))
	}))
	defer rssSrv.Close()

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 120, G: 200, A: 255})
	_ = png.Encode(&pngBuf, img)
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBuf.Bytes())
	}))
	defer mediaSrv.Close()

	fbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v27.0/page-os":
			_, _ = w.Write([]byte(`{"id":"page-os","name":"Pilot OS"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v27.0/page-os/photos":
			_, _ = w.Write([]byte(`{"id":"ph-os","post_id":"page-os_ph-os"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/insights"):
			_, _ = w.Write([]byte(`{"data":[{"name":"post_media_view","values":[{"value":250}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fbSrv.Close()

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	queue := task.NewQueue(db.SQL())
	resSvc := research.NewService(research.NewRepository(db.SQL()), wfSvc, news.New())
	muURL, _ := url.Parse(mediaSrv.URL)
	prodSvc := production.NewService(production.NewRepository(db.SQL()), wfSvc, muse.New(stubMuseDriver{mediaURL: mediaSrv.URL + "/os.png"}, []string{muURL.Hostname()}), ffmpeg.New("ffmpeg", "ffprobe"), tmp)
	pubRepo, _ := publishing.NewRepository(db.SQL(), bytes.Repeat([]byte{4}, 32))
	pubSvc := publishing.NewService(pubRepo, wfSvc, facebook.New("v27.0").WithBaseURL(fbSrv.URL))
	if _, err := pubSvc.ConnectPage(ctx, publishing.ConnectPageInput{ChannelID: chID, ExternalPageID: "page-os", AccessToken: "tok"}); err != nil {
		t.Fatalf("ConnectPage: %v", err)
	}

	intel := funcIntel(func(_ context.Context, req provider.AgentRequest) (provider.AgentResult, error) {
		if strings.Contains(req.Prompt, "recommended_change") {
			return provider.AgentResult{Text: `{"status":"recommendation","finding":"Strong views","recommended_change":{"daily_target":2,"tone":"direct"},"rationale":"2x baseline","uncertainty":"n=2","evidence_ids":["ev-prior","` + latestInsightID(db.SQL()) + `"]}`}, nil
		}
		if strings.Contains(req.Prompt, "work_orders") {
			return provider.AgentResult{Text: `{"summary":"Scale to 2 posts","work_orders":[{"channel_id":"` + chID + `","topic":"AI Launch","format":"image","rationale":"approved growth rec"}]}`}, nil
		}
		return provider.AgentResult{
			Text:  `{"title":"AI Launch","caption":"Verified update","image_prompt":"Minimalist art","source_refs":["https://example.com/launch"]}`,
			Usage: &provider.AgentUsage{TotalTokens: 120},
		}, nil
	})

	pipeline := NewPipeline(db.SQL(), compRepo, wfSvc, resSvc, intel, prodSvc, nil, pubSvc, queue, []string{rssSrv.URL}).
		WithAgents(agentRepo).
		WithBudgets(budgetRepo)

	planner := NewDailyPlanner(db.SQL(), compRepo, wfSvc, queue, nil)
	runner := NewRunner(queue, compRepo, pipeline.Handlers(), Config{Workers: 1, LeaseTTL: time.Minute, MaxAttempts: 2}, nil)

	// 1. Day 1: DailyPlanner -> Research -> Gate 1 -> Produce -> Gate 2 -> Publish -> Insights.
	today := time.Now().UTC()
	if n, err := planner.PlanDate(ctx, today); err != nil || n != 1 {
		t.Fatalf("PlanDate day 1: n=%d err=%v", n, err)
	}
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("research run: ran=%v err=%v", ran, err)
	}

	wfs, _ := wfSvc.ListWorkflows(ctx, 5)
	propRev, _ := wfSvc.LatestRevisionByKind(ctx, wfs[0].ID, "proposal")
	if _, err := wfSvc.RecordApproval(ctx, wfs[0].ID, workflow.ApprovalInput{Gate: "gate1", RevisionID: propRev.ID, Digest: propRev.Digest, Decision: "approve", OperatorID: "owner"}); err != nil {
		t.Fatalf("gate1 approve: %v", err)
	}
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("produce run: ran=%v err=%v", ran, err)
	}

	finalRev, _ := wfSvc.LatestRevisionByKind(ctx, wfs[0].ID, "final")
	if _, err := wfSvc.RecordApproval(ctx, wfs[0].ID, workflow.ApprovalInput{Gate: "gate2", RevisionID: finalRev.ID, Digest: finalRev.Digest, Decision: "approve", OperatorID: "owner"}); err != nil {
		t.Fatalf("gate2 approve: %v", err)
	}
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("publish run: ran=%v err=%v", ran, err)
	}

	_, _ = db.SQL().ExecContext(ctx, `UPDATE tasks SET run_after = ? WHERE type = 'insights' AND status = 'queued'`, time.Now().UTC().Add(-time.Second).Format(time.RFC3339))
	if ran, err := runner.RunOnce(ctx, "w1"); err != nil || !ran {
		t.Fatalf("insights run: ran=%v err=%v", ran, err)
	}

	// 2. Verify agent attribution, prompt version, usage records, and Daily Report.
	execs, _ := agentRepo.ListExecutions(ctx, 10)
	if len(execs) == 0 || execs[0].PromptVersion != "research_proposal@v1" || execs[0].InputHash == "" {
		t.Fatalf("expected attributed execution with prompt version and input_hash, got %+v", execs)
	}

	repSvc := reporting.NewService(db.SQL(), compRepo)
	rep, err := repSvc.BuildDailyReport(ctx, reporting.ReportTypeDailySummary, today.Format("2006-01-02"), "UTC")
	if err != nil || len(rep.Channels) != 1 || rep.Channels[0].PublishedConfirmed != 1 {
		t.Fatalf("unexpected daily report: %+v err=%v", rep, err)
	}

	// 3. Growth -> COO -> CEO Approve -> Day 2 DailyPlanner scales to daily_target=2.
	_, _ = db.SQL().ExecContext(ctx, `INSERT INTO insights (id, channel_id, metric, value, period, collected_at) VALUES ('ev-prior', ?, 'post_media_view', 120, 'lifetime', ?)`, chID, today.Format(time.RFC3339))
	analyticsSvc := analytics.NewService(db.SQL(), compRepo, agentRepo, budgetRepo, intel)
	rec, err := analyticsSvc.AnalyzeChannel(ctx, chID, 7, 2)
	if err != nil || rec.Status != analytics.RecStatusPending {
		t.Fatalf("Growth AnalyzeChannel failed: %+v err=%v", rec, err)
	}

	tomorrow := today.AddDate(0, 0, 1)
	plan, err := analyticsSvc.ProposeCOOPlan(ctx, tomorrow.Format("2006-01-02"), "UTC", []string{rec.ID})
	if err != nil || plan.Status != analytics.PlanStatusPending {
		t.Fatalf("COO ProposeCOOPlan failed: %+v err=%v", plan, err)
	}

	if _, err := analyticsSvc.ReviewAndApplyPlan(ctx, plan.ID, plan.Digest, "approve", "owner"); err != nil {
		t.Fatalf("CEO approve COO plan failed: %v", err)
	}

	if n, err := planner.PlanDate(ctx, tomorrow); err != nil || n != 2 {
		t.Fatalf("expected Day 2 planner to create 2 workflows after approved COO plan, got n=%d err=%v", n, err)
	}
}

func latestInsightID(sqlDB *sql.DB) string {
	var id string
	_ = sqlDB.QueryRow(`SELECT id FROM insights WHERE id != 'ev-prior' ORDER BY collected_at DESC LIMIT 1`).Scan(&id)
	return id
}
