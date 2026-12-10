package publishing

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/provider/facebook"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

func TestPublishPhotoReelReconcileAndInsights(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "m5.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	if err := compRepo.EnsureSeeded(ctx, "main"); err != nil {
		t.Fatalf("seed company: %v", err)
	}

	channels, err := compRepo.ListChannels(ctx)
	if err != nil || len(channels) != 1 {
		t.Fatalf("expected 1 channel, got %d err=%v", len(channels), err)
	}
	chID := channels[0].ID

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v27.0/page-100":
			_, _ = w.Write([]byte(`{"id":"page-100","name":"Main Page"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v27.0/page-100/photos":
			_, _ = w.Write([]byte(`{"id":"ph-1","post_id":"page-100_ph-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v27.0/page-100/video_reels":
			if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
				var p map[string]string
				_ = json.NewDecoder(r.Body).Decode(&p)
				_, _ = w.Write([]byte(`{"video_id":"vid-99","upload_url":"` + srvURL + `/rupload/vid-99"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"post_id":"post-99"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/rupload/vid-99":
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v27.0/vid-99":
			_, _ = w.Write([]byte(`{"id":"vid-99","status":{"video_status":"ready","publishing_phase":{"status":"complete","publish_status":"published"}},"permalink_url":"/reel/vid-99/"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/insights"):
			_, _ = w.Write([]byte(`{"data":[{"name":"post_media_view","values":[{"value":128}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	masterKey := bytes.Repeat([]byte{9}, 32)
	repo, err := NewRepository(db.SQL(), masterKey)
	if err != nil {
		t.Fatalf("new repo: %v", err)
	}

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	fbClient := facebook.New("v27.0").WithBaseURL(srv.URL)
	svc := NewService(repo, wfSvc, fbClient)

	_, _ = db.SQL().ExecContext(ctx, `UPDATE companies SET status = 'running'`)

	// 1. Connect Page & verify token is encrypted at rest.
	conn, err := svc.ConnectPage(ctx, ConnectPageInput{
		ChannelID:      chID,
		ExternalPageID: "page-100",
		AccessToken:    "SECRET-PAGE-TOKEN-XYZ",
	})
	if err != nil || !conn.Capabilities.CanPublishPhoto || !conn.Capabilities.CanPublishReel {
		t.Fatalf("ConnectPage failed: %+v err=%v", conn, err)
	}

	var storedCred string
	_ = db.SQL().QueryRowContext(ctx, `SELECT credential_ref FROM channel_connections WHERE id = ?`, conn.ID).Scan(&storedCred)
	if strings.Contains(storedCred, "SECRET-PAGE-TOKEN-XYZ") {
		t.Fatal("page access token must be encrypted at rest")
	}

	// 2. Unapproved workflow must be rejected.
	wfUnapproved, _ := wfSvc.CreateWorkflow(ctx, chID, nil)
	if _, err := svc.PublishApproved(ctx, PublishInput{WorkflowID: wfUnapproved.ID, RevisionID: "rev-1"}); err == nil {
		t.Fatal("expected publish rejection for unapproved workflow")
	}

	// 3. Approved Photo workflow publishes to PUBLISHED and collects insights.
	imgPath := filepath.Join(t.TempDir(), "img.jpg")
	_ = os.WriteFile(imgPath, []byte("jpeg-bytes"), 0o600)
	wfPhoto, revPhoto := createApprovedWorkflowWithArtifact(t, ctx, db.SQL(), wfSvc, chID, "page-100", "image", "Hello Facebook", imgPath)

	// Wrong destination Page must be rejected.
	if _, err := svc.PublishApproved(ctx, PublishInput{WorkflowID: wfPhoto.ID, RevisionID: revPhoto.ID, ExternalPageID: "wrong-page"}); err == nil {
		t.Fatal("expected rejection for wrong destination Page")
	}

	// Modified artifact on disk must be rejected.
	_ = os.WriteFile(imgPath, []byte("tampered-bytes"), 0o600)
	if _, err := svc.PublishApproved(ctx, PublishInput{WorkflowID: wfPhoto.ID, RevisionID: revPhoto.ID}); err == nil {
		t.Fatal("expected rejection for modified artifact hash")
	}
	_ = os.WriteFile(imgPath, []byte("jpeg-bytes"), 0o600)

	pub, err := svc.PublishApproved(ctx, PublishInput{
		WorkflowID:     wfPhoto.ID,
		RevisionID:     revPhoto.ID,
		ExternalPageID: "page-100",
	})
	if err != nil || pub.State != "published" || pub.RemoteID != "page-100_ph-1" {
		t.Fatalf("photo publish failed: %+v err=%v", pub, err)
	}

	gotPhotoWF, _ := wfSvc.GetWorkflow(ctx, wfPhoto.ID)
	if gotPhotoWF.State != workflow.StatePublished {
		t.Fatalf("expected PUBLISHED workflow state, got %s", gotPhotoWF.State)
	}

	insights, err := svc.CollectInsights(ctx, pub.ID)
	if err != nil || len(insights) != 1 || insights[0].Metric != "post_media_view" || *insights[0].Value != 128 {
		t.Fatalf("CollectInsights failed: %+v err=%v", insights, err)
	}

	// 4. Approved Reel workflow starts as processing and reconciles to PUBLISHED.
	vidPath := filepath.Join(t.TempDir(), "reel.mp4")
	_ = os.WriteFile(vidPath, []byte("mp4-bytes"), 0o600)
	wfReel, revReel := createApprovedWorkflowWithArtifact(t, ctx, db.SQL(), wfSvc, chID, "page-100", "text_to_video", "Hello Reel", vidPath)

	reelPub, err := svc.PublishApproved(ctx, PublishInput{
		WorkflowID: wfReel.ID,
		RevisionID: revReel.ID,
		IsReel:     true,
	})
	if err != nil || reelPub.State != "processing" || reelPub.RemoteID != "vid-99" {
		t.Fatalf("reel publish failed: %+v err=%v", reelPub, err)
	}

	reconciled, err := svc.ReconcilePublication(ctx, reelPub.ID)
	if err != nil || reconciled.State != "published" || reconciled.Permalink != "https://www.facebook.com/reel/vid-99/" {
		t.Fatalf("reconcile failed: %+v err=%v", reconciled, err)
	}

	gotReelWF, _ := wfSvc.GetWorkflow(ctx, wfReel.ID)
	if gotReelWF.State != workflow.StatePublished {
		t.Fatalf("expected PUBLISHED reel workflow after reconcile, got %s", gotReelWF.State)
	}

	// 5. Incomplete manifest (missing external_page_id) must be rejected.
	imgPath2 := filepath.Join(t.TempDir(), "img2.jpg")
	_ = os.WriteFile(imgPath2, []byte("jpeg-bytes-2"), 0o600)
	wfIncomplete, revIncomplete := createApprovedWorkflowWithArtifact(t, ctx, db.SQL(), wfSvc, chID, "", "image", "Incomplete manifest", imgPath2)
	if _, err := svc.PublishApproved(ctx, PublishInput{WorkflowID: wfIncomplete.ID, RevisionID: revIncomplete.ID}); !errors.Is(err, ErrIncompleteManifest) {
		t.Fatalf("expected ErrIncompleteManifest, got %v", err)
	}

	// 6. Changing connected Page after Gate 2 approval must block publishing.
	imgPath3 := filepath.Join(t.TempDir(), "img3.jpg")
	_ = os.WriteFile(imgPath3, []byte("jpeg-bytes-3"), 0o600)
	wfRedirect, revRedirect := createApprovedWorkflowWithArtifact(t, ctx, db.SQL(), wfSvc, chID, "page-old", "image", "Redirect test", imgPath3)
	if _, err := svc.PublishApproved(ctx, PublishInput{WorkflowID: wfRedirect.ID, RevisionID: revRedirect.ID}); !errors.Is(err, ErrWrongPage) {
		t.Fatalf("expected ErrWrongPage when connected Page differs from approved manifest, got %v", err)
	}
}

func createApprovedWorkflowWithArtifact(t *testing.T, ctx context.Context, sqlDB *sql.DB, wfSvc *workflow.Service, chID, externalPageID, mediaType, caption, mediaPath string) (workflow.Workflow, workflow.Revision) {
	t.Helper()
	wf, _ := wfSvc.CreateWorkflow(ctx, chID, nil)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateResearching)
	prop, _ := wfSvc.CreateRevision(ctx, wf.ID, "proposal", nil, `{"topic":"test"}`)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateIdeaReviewPending)
	wf, _ = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{Gate: "gate1", RevisionID: prop.ID, Digest: prop.Digest, Decision: "approve", OperatorID: "owner"})
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateCreating)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateProducing)

	hash, err := hashFileSHA256(mediaPath)
	if err != nil {
		t.Fatalf("hash artifact: %v", err)
	}

	payload := `{"caption":"` + caption + `","media_type":"` + mediaType + `","external_page_id":"` + externalPageID + `","artifact_sha256":"` + hash + `"}`
	finalRev, _ := wfSvc.CreateRevision(ctx, wf.ID, "final", &prop.ID, payload)

	_, err = sqlDB.ExecContext(ctx, `INSERT INTO artifacts (id, revision_id, storage_key, sha256, mime, size, created_at) VALUES (?, ?, ?, ?, 'image/jpeg', 10, '2026-12-10T00:00:00Z')`, "art-"+finalRev.ID, finalRev.ID, mediaPath, hash)
	if err != nil {
		t.Fatalf("insert artifact: %v", err)
	}

	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateQCReview)
	wf, _ = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateFinalReviewPending)
	wf, err = wfSvc.RecordApproval(ctx, wf.ID, workflow.ApprovalInput{Gate: "gate2", RevisionID: finalRev.ID, Digest: finalRev.Digest, Decision: "approve", OperatorID: "owner"})
	if err != nil || wf.State != workflow.StateFinalApproved {
		t.Fatalf("failed to prepare FINAL_APPROVED workflow: state=%s err=%v", wf.State, err)
	}
	return wf, finalRev
}
