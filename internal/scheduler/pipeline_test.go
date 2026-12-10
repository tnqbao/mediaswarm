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
	return provider.AgentResult{Text: `{"title":"AI Milestone","caption":"Verified AI update","image_prompt":"Editorial illustration"}`}, nil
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
	pipeline := NewPipeline(db.SQL(), wfSvc, resSvc, stubIntel{}, prodSvc, apprSvc, pubSvc, queue, []string{rssSrv.URL})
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
