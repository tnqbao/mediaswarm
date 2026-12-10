package approval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/provider/telegram"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

func TestTelegramApprovalGatesReplayAndCommands(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "m4.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compRepo := company.NewRepository(db.SQL())
	if err := compRepo.EnsureSeeded(ctx); err != nil {
		t.Fatalf("seed company: %v", err)
	}

	channels, err := compRepo.ListChannels(ctx)
	if err != nil || len(channels) == 0 {
		t.Fatalf("list channels: %v", err)
	}

	var (
		mu             sync.Mutex
		sentCallbacks  []string
		sentMessages   []string
		answerMessages []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		mu.Lock()
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			if txt, ok := body["text"].(string); ok {
				sentMessages = append(sentMessages, txt)
			}
			if rm, ok := body["reply_markup"].(map[string]any); ok {
				if rows, ok := rm["inline_keyboard"].([]any); ok {
					for _, rawRow := range rows {
						if row, ok := rawRow.([]any); ok {
							for _, btn := range row {
								if b, ok := btn.(map[string]any); ok {
									if cb, ok := b["callback_data"].(string); ok {
										sentCallbacks = append(sentCallbacks, cb)
									}
								}
							}
						}
					}
				}
			}
		}
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			if txt, ok := body["text"].(string); ok {
				answerMessages = append(answerMessages, txt)
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer srv.Close()

	wfSvc := workflow.NewService(workflow.NewRepository(db.SQL()))
	tgClient := telegram.New("bot-token", 1001, 1001).WithBaseURL(srv.URL)
	svc := NewService(NewRepository(db.SQL()), wfSvc, compRepo, tgClient, 1001, nil)

	// Move workflow to PROPOSAL_PENDING and send Gate 1 approval message.
	wf, err := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	wf, err = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateResearching)
	if err != nil {
		t.Fatalf("transition researching: %v", err)
	}
	rev, err := wfSvc.CreateRevision(ctx, wf.ID, "proposal", nil, `{"topic":"AI"}`)
	if err != nil {
		t.Fatalf("create revision: %v", err)
	}
	wf, err = wfSvc.Transition(ctx, wf.ID, wf.Version, workflow.StateIdeaReviewPending)
	if err != nil {
		t.Fatalf("transition proposal_pending: %v", err)
	}

	if err := svc.SendProposalApproval(ctx, wf, rev, "AI news proposal"); err != nil {
		t.Fatalf("SendProposalApproval: %v", err)
	}

	if len(sentCallbacks) != 5 {
		t.Fatalf("expected 5 inline callback buttons on gate1, got %d", len(sentCallbacks))
	}
	approveCB := sentCallbacks[0]

	// Unauthorized actor must be rejected without consuming callback.
	err = svc.ProcessUpdate(ctx, telegram.Update{
		UpdateID:      10,
		CallbackQuery: &telegram.CallbackQuery{ID: "cb-unauth", From: telegram.User{ID: 9999}, Data: approveCB},
	})
	if err != nil {
		t.Fatalf("unauth callback returned unexpected error: %v", err)
	}

	// Owner approves via opaque callback -> workflow transitions to IDEA_APPROVED.
	err = svc.ProcessUpdate(ctx, telegram.Update{
		UpdateID:      11,
		CallbackQuery: &telegram.CallbackQuery{ID: "cb-ok", From: telegram.User{ID: 1001}, Data: approveCB},
	})
	if err != nil {
		t.Fatalf("owner approve callback failed: %v", err)
	}

	gotWF, err := wfSvc.GetWorkflow(ctx, wf.ID)
	if err != nil || gotWF.State != workflow.StateIdeaApproved {
		t.Fatalf("expected IDEA_APPROVED, got %s (err=%v)", gotWF.State, err)
	}

	// Replaying the same opaque callback must be rejected cleanly.
	err = svc.ProcessUpdate(ctx, telegram.Update{
		UpdateID:      12,
		CallbackQuery: &telegram.CallbackQuery{ID: "cb-replay", From: telegram.User{ID: 1001}, Data: approveCB},
	})
	if err != nil {
		t.Fatalf("replay callback failed: %v", err)
	}

	// Duplicate update_id must be ignored idempotently.
	if err := svc.ProcessUpdate(ctx, telegram.Update{UpdateID: 12}); err != nil {
		t.Fatalf("duplicate update failed: %v", err)
	}

	// Owner /resume and /status commands.
	err = svc.ProcessUpdate(ctx, telegram.Update{
		UpdateID: 13,
		Message:  &telegram.Message{From: telegram.User{ID: 1001}, Chat: telegram.Chat{ID: 1001}, Text: "/resume"},
	})
	if err != nil {
		t.Fatalf("/resume failed: %v", err)
	}

	comp, err := compRepo.GetCompany(ctx)
	if err != nil || comp.Status != "running" {
		t.Fatalf("expected company running after /resume, got %+v err=%v", comp, err)
	}

	if last, err := svc.repo.LastUpdateID(ctx); err != nil || last != 13 {
		t.Fatalf("expected last update ID 13, got %d (err=%v)", last, err)
	}

	// Owner triggers ad-hoc immediate post -> workflow created with NULL daily_run_id and NULL next_action_at.
	err = svc.ProcessUpdate(ctx, telegram.Update{
		UpdateID:      14,
		CallbackQuery: &telegram.CallbackQuery{ID: "cb-run-now", From: telegram.User{ID: 1001}, Data: "ch:run_now:" + channels[0].ID},
	})
	if err != nil {
		t.Fatalf("ch:run_now callback failed: %v", err)
	}

	var adHocCount, queuedResearch int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM workflows WHERE channel_id = ? AND daily_run_id IS NULL AND next_action_at IS NULL AND state = 'PLANNED'`, channels[0].ID).Scan(&adHocCount); err != nil || adHocCount != 1 {
		t.Fatalf("expected 1 ad-hoc PLANNED workflow, got %d (err=%v)", adHocCount, err)
	}
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE type = 'research' AND status = 'queued' AND priority = 9`).Scan(&queuedResearch); err != nil || queuedResearch != 1 {
		t.Fatalf("expected 1 high-priority queued research task, got %d (err=%v)", queuedResearch, err)
	}

	// Test interactive Gate 1 feedback button: tap feedback -> type custom feedback -> persisted in approvals.reason and research queued.
	wf2, err := wfSvc.CreateWorkflow(ctx, channels[0].ID, nil)
	if err != nil {
		t.Fatalf("create wf2: %v", err)
	}
	wf2, _ = wfSvc.Transition(ctx, wf2.ID, wf2.Version, workflow.StateResearching)
	rev2, _ := wfSvc.CreateRevision(ctx, wf2.ID, "proposal", nil, `{"topic":"Old"}`)
	wf2, _ = wfSvc.Transition(ctx, wf2.ID, wf2.Version, workflow.StateIdeaReviewPending)

	mu.Lock()
	sentCallbacks = nil
	mu.Unlock()

	if err := svc.SendProposalApproval(ctx, wf2, rev2, "Old draft"); err != nil {
		t.Fatalf("SendProposalApproval wf2: %v", err)
	}
	feedbackCB := sentCallbacks[1] // second button on row 1 is "💬 Góp ý sửa"
	if err := svc.ProcessUpdate(ctx, telegram.Update{
		UpdateID:      15,
		CallbackQuery: &telegram.CallbackQuery{ID: "cb-fb", From: telegram.User{ID: 1001}, Data: feedbackCB},
	}); err != nil {
		t.Fatalf("feedback callback failed: %v", err)
	}
	if err := svc.ProcessUpdate(ctx, telegram.Update{
		UpdateID: 16,
		Message:  &telegram.Message{From: telegram.User{ID: 1001}, Chat: telegram.Chat{ID: 1001}, Text: "Viết ngắn gọn hơn và giọng văn u tối hơn"},
	}); err != nil {
		t.Fatalf("feedback text failed: %v", err)
	}

	gotWF2, _ := wfSvc.GetWorkflow(ctx, wf2.ID)
	if gotWF2.State != workflow.StateResearching {
		t.Fatalf("expected RESEARCHING after feedback, got %s", gotWF2.State)
	}
	var savedReason string
	if err := db.SQL().QueryRowContext(ctx, `SELECT reason FROM approvals WHERE workflow_id = ? AND gate = 'gate1'`, wf2.ID).Scan(&savedReason); err != nil || savedReason != "Viết ngắn gọn hơn và giọng văn u tối hơn" {
		t.Fatalf("expected saved feedback reason, got %q (err=%v)", savedReason, err)
	}
}
