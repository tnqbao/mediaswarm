package scheduler

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/media/ffmpeg"
	"github.com/tnqbao/mediaswarm/internal/production"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/provider/facebook"
	"github.com/tnqbao/mediaswarm/internal/provider/muse"
	"github.com/tnqbao/mediaswarm/internal/provider/news"
	"github.com/tnqbao/mediaswarm/internal/publishing"
	"github.com/tnqbao/mediaswarm/internal/research"
	"github.com/tnqbao/mediaswarm/internal/task"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type countingMuseDriver struct {
	mediaURL    string
	submitCalls atomic.Int32
	statusCalls atomic.Int32
}

func (d *countingMuseDriver) Health(_ context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "muse", Readiness: provider.ReadinessReady}, nil
}

func (d *countingMuseDriver) Submit(_ context.Context, _ provider.GenerationRequest) (provider.GenerationJob, error) {
	d.submitCalls.Add(1)
	return provider.GenerationJob{ProviderJobID: "job-resume-1", Status: "completed", MediaURL: d.mediaURL}, nil
}

func (d *countingMuseDriver) Status(_ context.Context, jobID string) (provider.GenerationJob, error) {
	d.statusCalls.Add(1)
	return provider.GenerationJob{ProviderJobID: jobID, Status: "completed", MediaURL: d.mediaURL}, nil
}

func TestHardening_MissingPageAndUncitedResearchRejected(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "hardening1.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	_, _ = db.MigrateUp(ctx)

	compRepo := company.NewRepository(db.SQL())
	_ = compRepo.EnsureSeeded(ctx, "main")
	channels, _ := compRepo.ListChannels(ctx)

	rssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<rss version="2.0"><channel><title>Wire</title><item><title>Story</title><link>https://example.com/story</link></item></channel></rss>`))
	}))
	defer rssSrv.Close()

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	queue := task.NewQueue(db.SQL())
	resSvc := research.NewService(research.NewRepository(db.SQL()), wfSvc, news.New())
	pubRepo, _ := publishing.NewRepository(db.SQL(), bytes.Repeat([]byte{7}, 32))
	pubSvc := publishing.NewService(pubRepo, wfSvc, facebook.New("v27.0"))

	// 1. Research mode must reject uncited proposals (empty source_refs).
	uncitedIntel := funcIntel(func(_ context.Context, _ provider.AgentRequest) (provider.AgentResult, error) {
		return provider.AgentResult{Text: `{"title":"Uncited","caption":"No sources","image_prompt":"Art"}`}, nil
	})
	pipe := NewPipeline(db.SQL(), compRepo, wfSvc, resSvc, uncitedIntel, nil, nil, pubSvc, queue, []string{rssSrv.URL})
	wf1, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	if err := pipe.handleResearch(ctx, task.Task{WorkflowID: wf1.ID}); err == nil {
		t.Fatal("expected Research Mode to reject proposal with empty source_refs")
	}

	// 2. handleProduce must fail explicitly when no Facebook Page is connected.
	wf2, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	wf2, _ = wfSvc.Transition(ctx, wf2.ID, wf2.Version, workflow.StateResearching)
	prop, _ := wfSvc.CreateRevision(ctx, wf2.ID, "proposal", nil, `{"topic":"t","angle":"c","locale":"vi-VN","rationale":"p","source_urls":["https://example.com/story"]}`)
	wf2, _ = wfSvc.Transition(ctx, wf2.ID, wf2.Version, workflow.StateIdeaReviewPending)
	_, _ = wfSvc.RecordApproval(ctx, wf2.ID, workflow.ApprovalInput{Gate: "gate1", RevisionID: prop.ID, Digest: prop.Digest, Decision: "approve", OperatorID: "owner"})

	err = pipe.handleProduce(ctx, task.Task{WorkflowID: wf2.ID})
	if !errors.Is(err, publishing.ErrPageNotConnected) {
		t.Fatalf("expected ErrPageNotConnected when channel has no Page, got %v", err)
	}
}

func TestHardening_DurableGenerationResumeAndUnknownBlock(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "hardening2.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	_, _ = db.MigrateUp(ctx)

	compRepo := company.NewRepository(db.SQL())
	_ = compRepo.EnsureSeeded(ctx, "main")
	channels, _ := compRepo.ListChannels(ctx)

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{B: 255, A: 255})
	_ = png.Encode(&pngBuf, img)
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBuf.Bytes())
	}))
	defer mediaSrv.Close()

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	prodRepo := production.NewRepository(db.SQL())
	driver := &countingMuseDriver{mediaURL: mediaSrv.URL + "/r.png"}
	muURL, _ := url.Parse(mediaSrv.URL)
	prodSvc := production.NewService(prodRepo, wfSvc, muse.New(driver, []string{muURL.Hostname()}), ffmpeg.New("ffmpeg", "ffprobe"), tmp)

	// Simulate crash after provider Submit succeeded while workflow is in PRODUCING.
	wf, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateResearching)
	prop, _ := wfSvc.CreateRevision(ctx, wf.ID, "proposal", nil, `{"topic":"t"}`)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateIdeaReviewPending)
	wf, _ = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{Gate: "gate1", RevisionID: prop.ID, Digest: prop.Digest, Decision: "approve", OperatorID: "owner"})
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateCreating)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateProducing)

	reqID := "gen:" + wf.ID + ":" + prop.ID + ":rev1:image"
	if err := prodRepo.CreateGenerationIntent(ctx, production.GenerationRecord{
		ClientRequestID:    reqID,
		WorkflowID:         wf.ID,
		ProposalRevisionID: prop.ID,
		RevisionAttempt:    1,
		ProviderJobID:      "job-existing-99",
		MediaType:          provider.MediaImage,
		Status:             "submitted",
	}); err != nil {
		t.Fatalf("seed generation intent: %v", err)
	}

	_, qc, err := prodSvc.ProduceAndReview(ctx, wf.ID, production.ContentBrief{
		ProposalRevisionID: prop.ID,
		ContentMode:        company.ContentModeCreative,
		ExternalPageID:     "page-1",
		Title:              "Resume test",
		Caption:            "Resumed cleanly",
		Locale:             "vi-VN",
		MediaType:          provider.MediaImage,
		Prompt:             "art",
	})
	if err != nil || !qc.Passed {
		t.Fatalf("expected resumed production to pass QC, err=%v qc=%+v", err, qc)
	}
	if driver.submitCalls.Load() != 0 {
		t.Fatalf("expected 0 duplicate Submit calls on resume, got %d", driver.submitCalls.Load())
	}
	if driver.statusCalls.Load() == 0 {
		t.Fatal("expected Status() to be polled for existing provider job")
	}

	// Simulate crash during Submit (status='submitting'): must return ErrOutcomeUnknown, never auto-resubmit.
	wfUnk, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	wfUnk, _ = wfSvc.Transition(ctx, wfUnk.ID, wfUnk.Version, workflow.StateResearching)
	propU, _ := wfSvc.CreateRevision(ctx, wfUnk.ID, "proposal", nil, `{"topic":"u"}`)
	wfUnk, _ = wfSvc.Transition(ctx, wfUnk.ID, wfUnk.Version, workflow.StateIdeaReviewPending)
	wfUnk, _ = wfSvc.RecordApproval(ctx, wfUnk.ID, workflow.ApprovalInput{Gate: "gate1", RevisionID: propU.ID, Digest: propU.Digest, Decision: "approve", OperatorID: "owner"})
	wfUnk, _ = wfSvc.Transition(ctx, wfUnk.ID, wfUnk.Version, workflow.StateCreating)
	wfUnk, _ = wfSvc.Transition(ctx, wfUnk.ID, wfUnk.Version, workflow.StateProducing)

	_ = prodRepo.CreateGenerationIntent(ctx, production.GenerationRecord{
		ClientRequestID:    "gen:" + wfUnk.ID + ":" + propU.ID + ":rev1:image",
		WorkflowID:         wfUnk.ID,
		ProposalRevisionID: propU.ID,
		RevisionAttempt:    1,
		MediaType:          provider.MediaImage,
		Status:             "submitting",
	})

	_, _, err = prodSvc.ProduceAndReview(ctx, wfUnk.ID, production.ContentBrief{
		ProposalRevisionID: propU.ID,
		ContentMode:        company.ContentModeCreative,
		Caption:            "Unknown",
		Locale:             "vi-VN",
		MediaType:          provider.MediaImage,
	})
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) || pErr.Class != provider.ErrOutcomeUnknown {
		t.Fatalf("expected ErrOutcomeUnknown for ambiguous submitting job, got %v", err)
	}
}

func TestHardening_GateReviseEnqueueAndReconcileRecoveryWhilePaused(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := database.Open(filepath.Join(tmp, "hardening3.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	_, _ = db.MigrateUp(ctx)

	compRepo := company.NewRepository(db.SQL())
	_ = compRepo.EnsureSeeded(ctx, "main")
	channels, _ := compRepo.ListChannels(ctx)

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	queue := task.NewQueue(db.SQL())

	// 1. Gate 1 revise must atomically enqueue a research task.
	wf, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateResearching)
	prop, _ := wfSvc.CreateRevision(ctx, wf.ID, "proposal", nil, `{"topic":"v1"}`)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateIdeaReviewPending)

	wf, err = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{
		Gate:       "gate1",
		RevisionID: prop.ID,
		Digest:     prop.Digest,
		Decision:   "revise",
		OperatorID: "owner",
	})
	if err != nil || wf.State != workflow.StateResearching {
		t.Fatalf("expected RESEARCHING after Gate 1 revise, state=%s err=%v", wf.State, err)
	}

	var researchQueued int
	_ = db.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM tasks WHERE workflow_id = ? AND type = 'research' AND status = 'queued'`, wf.ID).Scan(&researchQueued)
	if researchQueued != 1 {
		t.Fatalf("expected 1 queued research task after Gate 1 revise, got %d", researchQueued)
	}

	// 2. DailyPlanner recovers missing reconcile tasks even while company is paused.
	pubRepo, _ := publishing.NewRepository(db.SQL(), bytes.Repeat([]byte{8}, 32))
	finalRev, _ := wfSvc.CreateRevision(ctx, wf.ID, "final", &prop.ID, `{"caption":"c","media_type":"image"}`)
	pub, attID, err := pubRepo.CreatePublicationAndAttempt(ctx, wf.ID, finalRev.ID, channels[0].ID, "photo")
	if err != nil {
		t.Fatalf("CreatePublicationAndAttempt: %v", err)
	}
	_ = pubRepo.UpdatePublicationResult(ctx, pub.ID, attID, "processing", "rem-1", "", "processing")

	planner := NewDailyPlanner(db.SQL(), compRepo, wfSvc, queue, nil)
	if _, err := planner.PlanDate(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("PlanDate while paused: %v", err)
	}

	var recQueued int
	_ = db.SQL().QueryRowContext(ctx, `SELECT COUNT(1) FROM tasks WHERE workflow_id = ? AND type = 'reconcile' AND status = 'queued'`, wf.ID).Scan(&recQueued)
	if recQueued != 1 {
		t.Fatalf("expected 1 recovered reconcile task while company paused, got %d", recQueued)
	}
}
