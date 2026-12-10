package approval

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/provider/telegram"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

const callbackTTL = 48 * time.Hour

type ApprovalHook func(ctx context.Context, gate, workflowID, revisionID string) error

type Service struct {
	repo        *Repository
	workflows   *workflow.Service
	companies   *company.Repository
	tg          *telegram.Client
	ownerID     int64
	logger      *slog.Logger
	onApproved  ApprovalHook
	dailyReport func(ctx context.Context) (string, error)
}

func NewService(repo *Repository, workflows *workflow.Service, companies *company.Repository, tg *telegram.Client, ownerID int64, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &Service{
		repo:      repo,
		workflows: workflows,
		companies: companies,
		tg:        tg,
		ownerID:   ownerID,
		logger:    logger,
	}
}

func (s *Service) WithOnApproved(hook ApprovalHook) *Service {
	s.onApproved = hook
	return s
}

func (s *Service) WithDailyReportProvider(fn func(ctx context.Context) (string, error)) *Service {
	s.dailyReport = fn
	return s
}

func (s *Service) SendProposalApproval(ctx context.Context, wf workflow.Workflow, rev workflow.Revision, summary string) error {
	rows, err := s.createGateButtons(ctx, wf.ID, "gate1", rev)
	if err != nil {
		return err
	}

	text := fmt.Sprintf("[Gate 1 — Proposal #%d]\n\n%s", rev.RevisionNo, strings.TrimSpace(summary))
	return s.tg.SendMessage(ctx, text, rows)
}

func (s *Service) SendFinalPreview(ctx context.Context, wf workflow.Workflow, rev workflow.Revision, mediaPath string, isVideo bool, caption string) error {
	trimmedPath := strings.TrimSpace(mediaPath)
	if trimmedPath == "" {
		return fmt.Errorf("final preview requires a valid media artifact path")
	}

	if _, err := os.Stat(trimmedPath); err != nil {
		return fmt.Errorf("final preview media artifact unreadable: %w", err)
	}

	rows, err := s.createGateButtons(ctx, wf.ID, "gate2", rev)
	if err != nil {
		return err
	}

	text := fmt.Sprintf("[Gate 2 — Final Preview #%d]\n\n%s", rev.RevisionNo, strings.TrimSpace(caption))
	if isVideo {
		return s.tg.SendVideo(ctx, trimmedPath, text, rows)
	}

	return s.tg.SendPhoto(ctx, trimmedPath, text, rows)
}

func (s *Service) ProcessUpdate(ctx context.Context, upd telegram.Update) error {
	alreadyDone, err := s.repo.BeginUpdate(ctx, upd.UpdateID)
	if err != nil {
		return err
	}

	if alreadyDone {
		return nil
	}

	if upd.CallbackQuery != nil {
		if err := s.handleCallback(ctx, upd.CallbackQuery); err != nil {
			return err
		}
		return s.repo.MarkUpdateProcessed(ctx, upd.UpdateID)
	}

	if upd.Message != nil {
		if err := s.handleCommand(ctx, upd.Message); err != nil {
			return err
		}
		return s.repo.MarkUpdateProcessed(ctx, upd.UpdateID)
	}

	return s.repo.MarkUpdateProcessed(ctx, upd.UpdateID)
}

func (s *Service) RunPoller(ctx context.Context) {
	offset, err := s.repo.LastUpdateID(ctx)
	if err != nil {
		s.logger.Warn("load telegram update offset failed", "error", err)
	}
	if offset > 0 {
		offset++
	}

	s.logger.Info("telegram long-polling started", "initial_offset", offset)

	for {
		if ctx.Err() != nil {
			return
		}

		updates, err := s.tg.GetUpdates(ctx, offset, 25)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.logger.Warn("telegram getUpdates failed", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}

		for _, upd := range updates {
			if err := s.ProcessUpdate(ctx, upd); err != nil {
				s.logger.Warn("process telegram update failed; will retry without advancing offset", "update_id", upd.UpdateID, "error", err)
				break
			}
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
		}
	}
}

func (s *Service) createGateButtons(ctx context.Context, workflowID, gate string, rev workflow.Revision) ([][]telegram.InlineButton, error) {
	actor := formatOwnerActor(s.ownerID)
	expires := time.Now().UTC().Add(callbackTTL)

	decisions := []struct {
		key   string
		label string
	}{
		{"approve", "Approve"},
		{"revise", "Revise"},
		{"reject", "Reject"},
	}

	row := make([]telegram.InlineButton, 0, len(decisions))
	for _, d := range decisions {
		opaqueID := "cb_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		target := CallbackTarget{
			WorkflowID: workflowID,
			Gate:       gate,
			RevisionID: rev.ID,
			Digest:     rev.Digest,
			Decision:   d.key,
		}
		if err := s.repo.SaveCallbackAction(ctx, opaqueID, target, actor, expires); err != nil {
			return nil, err
		}
		row = append(row, telegram.InlineButton{Text: d.label, CallbackData: opaqueID})
	}

	return [][]telegram.InlineButton{row}, nil
}

func (s *Service) handleCallback(ctx context.Context, cb *telegram.CallbackQuery) error {
	if err := s.tg.ValidateCallback(cb); err != nil {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Unauthorized")
		return nil
	}

	data := strings.TrimSpace(cb.Data)
	if strings.HasPrefix(data, "cmd:") {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "OK")
		return s.dispatchCommand(ctx, "/"+strings.TrimPrefix(data, "cmd:"))
	}

	actor := formatOwnerActor(cb.From.ID)
	target, wf, err := s.repo.ConsumeAndApprove(ctx, data, actor)
	if errors.Is(err, ErrCallbackUnavailable) {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Action expired or already processed")
		return nil
	}
	if errors.Is(err, workflow.ErrDigestMismatch) || errors.Is(err, workflow.ErrInvalidTransition) || errors.Is(err, workflow.ErrNotFound) || errors.Is(err, workflow.ErrConflict) {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Approval rejected: workflow state changed")
		return nil
	}
	if err != nil {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Internal error")
		return err
	}

	if target.Decision == "approve" && s.onApproved != nil {
		if err := s.onApproved(ctx, target.Gate, target.WorkflowID, target.RevisionID); err != nil {
			s.logger.Warn("post-approval hook failed", "gate", target.Gate, "workflow_id", target.WorkflowID, "error", err)
		}
	}

	reply := fmt.Sprintf("Recorded %s (%s) -> %s", target.Decision, target.Gate, wf.State)
	_ = s.tg.AnswerCallback(ctx, cb.ID, reply)
	// Confirmation delivery is best-effort after the approval is durably committed.
	_ = s.tg.SendMessage(ctx, fmt.Sprintf("Updated (%s): %s", target.Gate, wf.State), nil)
	return nil
}

func (s *Service) handleCommand(ctx context.Context, msg *telegram.Message) error {
	if err := s.tg.ValidateMessage(msg); err != nil {
		return nil
	}

	fields := strings.Fields(strings.TrimSpace(msg.Text))
	if len(fields) == 0 {
		return nil
	}

	cmd := strings.ToLower(strings.SplitN(fields[0], "@", 2)[0])
	return s.dispatchCommand(ctx, cmd)
}

func (s *Service) dispatchCommand(ctx context.Context, cmd string) error {
	switch cmd {
	case "/status":
		return s.replyStatus(ctx)
	case "/pending":
		return s.replyPending(ctx)
	case "/channels":
		return s.replyChannels(ctx)
	case "/today", "/report":
		return s.replyDailyReport(ctx)
	case "/pause":
		return s.updateCompanyStatus(ctx, "paused")
	case "/resume":
		return s.updateCompanyStatus(ctx, "running")
	case "/help", "/start":
		return s.tg.SendMessage(ctx, "MediaSwarm Control Panel — chọn thao tác nhanh bên dưới:", mainMenuButtons())
	default:
		return nil
	}
}

func mainMenuButtons() [][]telegram.InlineButton {
	return [][]telegram.InlineButton{
		{
			{Text: "Status", CallbackData: "cmd:status"},
			{Text: "Pending", CallbackData: "cmd:pending"},
			{Text: "Channels", CallbackData: "cmd:channels"},
		},
		{
			{Text: "Today Report", CallbackData: "cmd:today"},
			{Text: "Resume", CallbackData: "cmd:resume"},
			{Text: "Pause", CallbackData: "cmd:pause"},
		},
	}
}

func (s *Service) replyDailyReport(ctx context.Context) error {
	if s.dailyReport == nil {
		return s.tg.SendMessage(ctx, "Daily reporting service is not configured.", nil)
	}

	text, err := s.dailyReport(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "Failed to build daily report.", nil)
	}

	return s.tg.SendMessage(ctx, text, mainMenuButtons())
}

func (s *Service) replyStatus(ctx context.Context) error {
	comp, err := s.companies.GetCompany(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "Company status unavailable", nil)
	}

	return s.tg.SendMessage(ctx, fmt.Sprintf("Company: %s\nStatus: %s\nTimezone: %s", comp.Name, comp.Status, comp.Timezone), mainMenuButtons())
}

func (s *Service) replyPending(ctx context.Context) error {
	wfs, err := s.workflows.ListWorkflows(ctx, 50)
	if err != nil {
		return s.tg.SendMessage(ctx, "Could not list pending workflows", nil)
	}

	var lines []string
	for _, wf := range wfs {
		if wf.State == workflow.StateIdeaReviewPending || wf.State == workflow.StateFinalReviewPending {
			lines = append(lines, fmt.Sprintf("- %s [%s] (channel %s)", wf.ID, wf.State, wf.ChannelID))
		}
	}

	if len(lines) == 0 {
		return s.tg.SendMessage(ctx, "No workflows pending approval.", nil)
	}

	return s.tg.SendMessage(ctx, "Pending approvals:\n"+strings.Join(lines, "\n"), nil)
}

func (s *Service) replyChannels(ctx context.Context) error {
	channels, err := s.companies.ListChannels(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "Could not list channels", nil)
	}

	lines := make([]string, 0, len(channels))
	for _, ch := range channels {
		state := "disabled"
		if ch.Enabled {
			state = "enabled"
		}
		lines = append(lines, fmt.Sprintf("- %s (%s, target %d/day)", ch.Key, state, ch.DailyTarget))
	}

	return s.tg.SendMessage(ctx, "Channels:\n"+strings.Join(lines, "\n"), nil)
}

func (s *Service) updateCompanyStatus(ctx context.Context, status string) error {
	comp, err := s.companies.GetCompany(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "Company not initialized", nil)
	}

	if err := s.companies.UpdateStatus(ctx, comp.ID, status); err != nil {
		return s.tg.SendMessage(ctx, "Failed to update company status", nil)
	}

	return s.tg.SendMessage(ctx, fmt.Sprintf("Company %s is now %s.", comp.Name, status), nil)
}

func formatOwnerActor(ownerID int64) string {
	return "telegram:" + strconv.FormatInt(ownerID, 10)
}
