package production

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
	"os"
	"path/filepath"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type countingMediaStub struct {
	calls int
}

func (c *countingMediaStub) Health(context.Context) (provider.ProviderHealth, error) {
	return provider.ProviderHealth{Provider: "muse", Readiness: provider.ReadinessReady}, nil
}

func (c *countingMediaStub) Submit(_ context.Context, _ provider.GenerationRequest) (provider.GenerationJob, error) {
	c.calls++
	return provider.GenerationJob{ProviderJobID: "job-1", Status: "completed"}, nil
}

func (c *countingMediaStub) Status(_ context.Context, jobID string) (provider.GenerationJob, error) {
	return provider.GenerationJob{ProviderJobID: jobID, Status: "completed"}, nil
}

func (c *countingMediaStub) Download(_ context.Context, _ provider.GenerationJob, destDir string) (provider.Artifact, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return provider.Artifact{}, err
	}
	p := filepath.Join(destDir, "fallback.png")
	if err := os.WriteFile(p, makeTestPNGBytes(512, 512), 0o644); err != nil {
		return provider.Artifact{}, err
	}
	h, err := hashArtifactFile(p)
	if err != nil {
		return provider.Artifact{}, err
	}
	return provider.Artifact{Path: p, SHA256: h, MIME: "image/png", SizeBytes: 1024}, nil
}

func makeTestPNGBytes(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestProduceAndReview_ResearchPrefersSourceImageAndFallsBack(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db, err := database.Open(filepath.Join(tmpDir, "srcimg.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	if err := compRepo.EnsureSeeded(ctx); err != nil {
		t.Fatalf("seed: %v", err)
	}
	channels, _ := compRepo.ListChannels(ctx)
	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))

	pngBytes := makeTestPNGBytes(400, 400)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/article-with-img":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><meta property="og:image" content="/hero.png"></head><body>News</body></html>`))
		case "/hero.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/article-no-img":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>No image</title></head><body>Plain text</body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stub := &countingMediaStub{}
	svc := NewService(NewRepository(db.SQL()), wfSvc, stub, nil, tmpDir).WithSourceHTTPClient(srv.Client())

	// 1. Research Mode with valid og:image -> uses source image, 0 Muse calls.
	wf1, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	wf1, _ = wfSvc.Transition(ctx, wf1.ID, wf1.Version, workflow.StateResearching)
	prop1, _ := wfSvc.CreateRevision(ctx, wf1.ID, "proposal", nil, `{"topic":"News"}`)
	wf1, _ = wfSvc.Transition(ctx, wf1.ID, wf1.Version, workflow.StateIdeaReviewPending)
	wf1, err = wfSvc.RecordApproval(ctx, wf1.ID, workflow.ApprovalInput{
		Gate: "gate1", RevisionID: prop1.ID, Digest: prop1.Digest, Decision: "approve", OperatorID: "owner",
	})
	if err != nil {
		t.Fatalf("gate1 approve wf1: %v", err)
	}

	rev1, qc1, err := svc.ProduceAndReview(ctx, wf1.ID, ContentBrief{
		ProposalRevisionID: prop1.ID,
		ContentMode:        "research",
		ExternalPageID:     "page-1",
		Title:              "Headline",
		Caption:            "News caption",
		Locale:             "vi-VN",
		MediaType:          provider.MediaImage,
		Prompt:             "fallback prompt",
		SourceRefs:         []string{srv.URL + "/article-with-img"},
	})
	if err != nil || !qc1.Passed {
		t.Fatalf("expected source image to pass QC, err=%v qc=%+v", err, qc1)
	}
	if stub.calls != 0 {
		t.Fatalf("expected 0 Muse calls when source image succeeded, got %d", stub.calls)
	}
	var saved1 ContentBrief
	_ = json.Unmarshal([]byte(rev1.PayloadJSON), &saved1)
	if saved1.MediaOrigin != "source_image" {
		t.Fatalf("expected media_origin=source_image, got %q", saved1.MediaOrigin)
	}

	// 2. Research Mode without og:image -> falls back cleanly to Muse.
	wf2, _ := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	wf2, _ = wfSvc.Transition(ctx, wf2.ID, wf2.Version, workflow.StateResearching)
	prop2, _ := wfSvc.CreateRevision(ctx, wf2.ID, "proposal", nil, `{"topic":"News 2"}`)
	wf2, _ = wfSvc.Transition(ctx, wf2.ID, wf2.Version, workflow.StateIdeaReviewPending)
	wf2, err = wfSvc.RecordApproval(ctx, wf2.ID, workflow.ApprovalInput{
		Gate: "gate1", RevisionID: prop2.ID, Digest: prop2.Digest, Decision: "approve", OperatorID: "owner",
	})
	if err != nil {
		t.Fatalf("gate1 approve wf2: %v", err)
	}

	rev2, qc2, err := svc.ProduceAndReview(ctx, wf2.ID, ContentBrief{
		ProposalRevisionID: prop2.ID,
		ContentMode:        "research",
		ExternalPageID:     "page-1",
		Title:              "Headline 2",
		Caption:            "News caption 2",
		Locale:             "vi-VN",
		MediaType:          provider.MediaImage,
		Prompt:             "fallback prompt",
		SourceRefs:         []string{srv.URL + "/article-no-img"},
	})
	if err != nil || !qc2.Passed {
		t.Fatalf("expected fallback Muse image to pass QC, err=%v qc=%+v", err, qc2)
	}
	if stub.calls != 1 {
		t.Fatalf("expected 1 Muse fallback call, got %d", stub.calls)
	}
	var saved2 ContentBrief
	_ = json.Unmarshal([]byte(rev2.PayloadJSON), &saved2)
	if saved2.MediaOrigin != "muse" {
		t.Fatalf("expected media_origin=muse on fallback, got %q", saved2.MediaOrigin)
	}
}

func TestValidateExternalURL_BlocksPrivateTargets(t *testing.T) {
	blocked := []string{
		"http://localhost/admin",
		"http://127.0.0.1:8080/secret",
		"http://169.254.169.254/latest/meta-data",
		"file:///etc/passwd",
	}
	for _, raw := range blocked {
		u, _ := url.Parse(raw)
		if err := validateExternalURL(u, false); err == nil {
			t.Fatalf("expected %q to be blocked by SSRF check", raw)
		}
	}
}
