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
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/provider/telegram"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

const callbackTTL = 48 * time.Hour

type ApprovalHook func(ctx context.Context, gate, workflowID, revisionID string) error

type Service struct {
	repo          *Repository
	workflows     *workflow.Service
	companies     *company.Repository
	tg            *telegram.Client
	ownerID       int64
	logger        *slog.Logger
	onApproved    ApprovalHook
	dailyReport   func(ctx context.Context) (string, error)
	quotaProvider func(ctx context.Context) (string, error)
	fbLister      PageLister
	pageConnector PageConnector
	fbOAuth       FacebookOAuthProvider
	metaAppID     string
	metaAppSecret string
	publicURL     string
	dataDir       string
	ffmpegBin     string
	wizMu         sync.Mutex
	wizard        *wizardState
	oauthStates   map[string]time.Time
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

func (s *Service) WithQuotaProvider(fn func(ctx context.Context) (string, error)) *Service {
	s.quotaProvider = fn
	return s
}

func (s *Service) WithChannelOnboarding(lister PageLister, connector PageConnector) *Service {
	s.fbLister = lister
	s.pageConnector = connector
	return s
}

func (s *Service) WithFacebookOAuth(appID, appSecret, publicURL string, oauth FacebookOAuthProvider) *Service {
	s.metaAppID = strings.TrimSpace(appID)
	s.metaAppSecret = strings.TrimSpace(appSecret)
	s.publicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
	s.fbOAuth = oauth
	return s
}

func (s *Service) WithMediaStorage(dataDir, ffmpegBin string) *Service {
	s.dataDir = strings.TrimSpace(dataDir)
	s.ffmpegBin = strings.TrimSpace(ffmpegBin)
	if s.ffmpegBin == "" {
		s.ffmpegBin = "ffmpeg"
	}
	return s
}

func (s *Service) SendProposalApproval(ctx context.Context, wf workflow.Workflow, rev workflow.Revision, summary string) error {
	rows, err := s.createGateButtons(ctx, wf.ID, "gate1", rev)
	if err != nil {
		return err
	}

	text := fmt.Sprintf("💡 ĐỀ XUẤT Ý TƯỞNG (Lần #%d)\n\n%s", rev.RevisionNo, strings.TrimSpace(summary))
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

	text := fmt.Sprintf("🎬 DUYỆT BẢN HOÀN CHỈNH (Lần #%d)\n\n%s", rev.RevisionNo, strings.TrimSpace(caption))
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

	type btnSpec struct {
		key   string
		label string
	}

	var specRows [][]btnSpec
	if gate == "gate1" {
		specRows = [][]btnSpec{
			{
				{key: "approve", label: "✅ Duyệt"},
				{key: "feedback", label: "💬 Góp ý sửa"},
			},
			{
				{key: "revise", label: "✏️ Sửa nhanh"},
				{key: "new_topic", label: "🔍 Kiếm nội dung khác"},
			},
			{
				{key: "reject", label: "❌ Bỏ qua"},
			},
		}
	} else {
		specRows = [][]btnSpec{
			{
				{key: "approve", label: "🚀 Đăng bài"},
				{key: "feedback", label: "💬 Góp ý sửa"},
			},
			{
				{key: "revise", label: "🔄 Tạo lại"},
				{key: "reject", label: "❌ Hủy"},
			},
		}
	}

	rows := make([][]telegram.InlineButton, 0, len(specRows))
	for _, specRow := range specRows {
		row := make([]telegram.InlineButton, 0, len(specRow))
		for _, d := range specRow {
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
		rows = append(rows, row)
	}

	return rows, nil
}

func (s *Service) handleCallback(ctx context.Context, cb *telegram.CallbackQuery) error {
	if err := s.tg.ValidateCallback(cb); err != nil {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Unauthorized")
		return nil
	}

	data := strings.TrimSpace(cb.Data)
	if strings.HasPrefix(data, "cmd:") {
		s.clearWizard()
		_ = s.tg.AnswerCallback(ctx, cb.ID, "OK")
		return s.dispatchCommand(ctx, "/"+strings.TrimPrefix(data, "cmd:"))
	}
	if strings.HasPrefix(data, "ch:") {
		return s.handleChannelCallback(ctx, cb, data)
	}

	actor := formatOwnerActor(cb.From.ID)

	if peeked, pErr := s.repo.PeekCallbackAction(ctx, data, actor); pErr == nil && peeked.Decision == "feedback" {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập góp ý chỉnh sửa")
		s.setWizard(wizardState{
			step:       "approval_feedback",
			callbackID: data,
			gate:       peeked.Gate,
			actor:      actor,
		})
		prompt := "💬 Nhập góp ý để AI chỉnh sửa lại bài viết này (có thể gửi kèm **ảnh/video mẫu** để định hình style, hoặc nhắn chữ như: \"Viết ngắn gọn hơn, giọng văn u tối hơn\"):"
		if peeked.Gate == "gate2" {
			prompt = "💬 Nhập góp ý chỉnh sửa bản hoàn chỉnh:\n• Có thể gửi **chữ** (sửa caption/hashtag, đổi ngôn ngữ, giữ nguyên ảnh)\n• Hoặc gửi **ảnh/video mẫu** (kèm chú thích) để AI tạo lại đúng style bạn muốn:"
		}
		return s.tg.SendMessage(ctx, prompt, menuOnlyRow())
	}

	target, wf, err := s.repo.ConsumeAndApprove(ctx, data, actor)
	if errors.Is(err, ErrCallbackUnavailable) {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nút này đã được xử lý hoặc hết hạn")
		return nil
	}
	if errors.Is(err, workflow.ErrDigestMismatch) || errors.Is(err, workflow.ErrInvalidTransition) || errors.Is(err, workflow.ErrNotFound) || errors.Is(err, workflow.ErrConflict) {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Không thể xử lý: trạng thái bài viết đã thay đổi")
		return nil
	}
	if err != nil {
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Có lỗi hệ thống")
		return err
	}

	if target.Decision == "approve" && s.onApproved != nil {
		if err := s.onApproved(ctx, target.Gate, target.WorkflowID, target.RevisionID); err != nil {
			s.logger.Warn("post-approval hook failed", "gate", target.Gate, "workflow_id", target.WorkflowID, "error", err)
		}
	}

	chLabel := ""
	if ch, chErr := s.companies.GetChannel(ctx, wf.ChannelID); chErr == nil {
		chLabel = channelLabel(ch)
	}

	toast, msg := formatApprovalFeedback(target.Gate, target.Decision, chLabel)
	_ = s.tg.AnswerCallback(ctx, cb.ID, toast)
	// Confirmation delivery is best-effort after the approval is durably committed.
	_ = s.tg.SendMessage(ctx, msg, nil)
	return nil
}

func formatApprovalFeedback(gate, decision, channelName string) (toast, message string) {
	chSuffix := ""
	if strings.TrimSpace(channelName) != "" {
		chSuffix = fmt.Sprintf(" cho kênh %s", channelName)
	}

	if gate == "gate1" {
		switch decision {
		case "approve":
			return "Đã duyệt ý tưởng", fmt.Sprintf("✅ Đã duyệt ý tưởng%s — Hệ thống đang tạo nội dung & hình ảnh và sẽ gửi bản hoàn chỉnh để bạn duyệt.", chSuffix)
		case "revise":
			return "Đang sửa lại ý tưởng", fmt.Sprintf("✏️ Đã yêu cầu sửa lại ý tưởng%s — AI sẽ viết lại tốt hơn và gửi lại ngay.", chSuffix)
		case "new_topic":
			return "Đang tìm nội dung khác", fmt.Sprintf("🔍 Đang tìm chủ đề hoàn toàn khác%s — AI sẽ bỏ qua bài cũ và đề xuất ý tưởng mới.", chSuffix)
		case "reject":
			return "Đã bỏ qua ý tưởng", fmt.Sprintf("❌ Đã bỏ qua ý tưởng này%s.", chSuffix)
		}
	}

	if gate == "gate2" {
		switch decision {
		case "approve":
			return "Đã duyệt đăng bài", fmt.Sprintf("🚀 Đã duyệt đăng bài%s — Hệ thống đang tiến hành đăng lên Facebook.", chSuffix)
		case "revise":
			return "Đang tạo lại bản cuối", fmt.Sprintf("🔄 Đã yêu cầu tạo lại bản hoàn chỉnh%s — Hệ thống sẽ sản xuất lại và gửi duyệt.", chSuffix)
		case "reject":
			return "Đã hủy bài viết", fmt.Sprintf("❌ Đã hủy bài viết này%s (không đăng).", chSuffix)
		}
	}

	return "Đã ghi nhận", "✅ Đã cập nhật trạng thái bài viết."
}

func (s *Service) handleCommand(ctx context.Context, msg *telegram.Message) error {
	if err := s.tg.ValidateMessage(msg); err != nil {
		return nil
	}

	if handled, err := s.handleWizardMessage(ctx, msg); handled {
		return err
	}

	raw := strings.TrimSpace(msg.Text)
	if raw == "" {
		return nil
	}

	fields := strings.Fields(raw)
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
	case "/quota", "/budget":
		return s.replyQuota(ctx)
	case "/pause":
		return s.updateCompanyStatus(ctx, "paused")
	case "/resume":
		return s.updateCompanyStatus(ctx, "running")
	case "/help", "/start":
		return s.tg.SendMessage(ctx, "🎛 MediaSwarm — Bảng điều khiển nhanh:", mainMenuButtons())
	default:
		return nil
	}
}

func mainMenuButtons() [][]telegram.InlineButton {
	return [][]telegram.InlineButton{
		{
			{Text: "📊 Báo cáo", CallbackData: "cmd:today"},
			{Text: "📋 Trạng thái", CallbackData: "cmd:status"},
			{Text: "⏳ Chờ duyệt", CallbackData: "cmd:pending"},
		},
		{
			{Text: "📺 Kênh", CallbackData: "cmd:channels"},
			{Text: "💰 Ngân sách", CallbackData: "cmd:quota"},
		},
		{
			{Text: "▶️ Chạy tiếp", CallbackData: "cmd:resume"},
			{Text: "⏸ Tạm dừng", CallbackData: "cmd:pause"},
		},
	}
}

func menuOnlyRow() [][]telegram.InlineButton {
	return [][]telegram.InlineButton{
		{{Text: "🏠 Về menu", CallbackData: "cmd:start"}},
	}
}

func backAndMenuRow(backCallback string) []telegram.InlineButton {
	return []telegram.InlineButton{
		{Text: "⬅️ Quay lại", CallbackData: backCallback},
		{Text: "🏠 Về menu", CallbackData: "cmd:start"},
	}
}

func (s *Service) replyDailyReport(ctx context.Context) error {
	if s.dailyReport == nil {
		return s.tg.SendMessage(ctx, "⚠️ Chưa bật dịch vụ báo cáo ngày.", menuOnlyRow())
	}

	text, err := s.dailyReport(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không tạo được báo cáo hôm nay.", menuOnlyRow())
	}

	return s.tg.SendMessage(ctx, text, menuOnlyRow())
}

func (s *Service) replyQuota(ctx context.Context) error {
	rows := [][]telegram.InlineButton{
		{
			{Text: "🔄 Làm mới", CallbackData: "cmd:quota"},
			{Text: "🏠 Về menu", CallbackData: "cmd:start"},
		},
	}
	if s.quotaProvider == nil {
		return s.tg.SendMessage(ctx, "⚠️ Chưa bật dịch vụ kiểm tra ngân sách.", rows)
	}

	text, err := s.quotaProvider(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không kiểm tra được quota Antigravity lúc này.", rows)
	}

	return s.tg.SendMessage(ctx, text, rows)
}

func (s *Service) replyStatus(ctx context.Context) error {
	comp, err := s.companies.GetCompany(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không lấy được trạng thái hệ thống.", menuOnlyRow())
	}

	statusLabel := "⏸ Đang tạm dừng"
	if comp.Status == "running" {
		statusLabel = "🟢 Đang hoạt động"
	}

	channels, _ := s.companies.ListChannels(ctx)
	enabledCount := 0
	for _, ch := range channels {
		if ch.Enabled {
			enabledCount++
		}
	}

	wfs, _ := s.workflows.ListWorkflows(ctx, 50)
	pendingCount := 0
	for _, wf := range wfs {
		if wf.State == workflow.StateIdeaReviewPending || wf.State == workflow.StateFinalReviewPending {
			pendingCount++
		}
	}

	text := fmt.Sprintf(
		"🏢 %s\n\n• Trạng thái: %s\n• Kênh đang bật: %d/%d\n• Bài chờ duyệt: %d\n• Múi giờ: %s",
		comp.Name, statusLabel, enabledCount, len(channels), pendingCount, comp.Timezone,
	)
	return s.tg.SendMessage(ctx, text, menuOnlyRow())
}

func (s *Service) replyPending(ctx context.Context) error {
	wfs, err := s.workflows.ListWorkflows(ctx, 50)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không tải được danh sách chờ duyệt.", menuOnlyRow())
	}

	channels, _ := s.companies.ListChannels(ctx)
	chName := make(map[string]string, len(channels))
	for _, ch := range channels {
		chName[ch.ID] = channelLabel(ch)
	}

	var lines []string
	for _, wf := range wfs {
		if wf.State == workflow.StateIdeaReviewPending {
			lines = append(lines, fmt.Sprintf("• %s — Chờ duyệt ý tưởng", chName[wf.ChannelID]))
		}
		if wf.State == workflow.StateFinalReviewPending {
			lines = append(lines, fmt.Sprintf("• %s — Chờ duyệt bản cuối", chName[wf.ChannelID]))
		}
	}

	if len(lines) == 0 {
		return s.tg.SendMessage(ctx, "✅ Hiện không có bài nào chờ duyệt.", menuOnlyRow())
	}

	return s.tg.SendMessage(ctx, "⏳ Danh sách chờ duyệt:\n\n"+strings.Join(lines, "\n"), menuOnlyRow())
}

func (s *Service) updateCompanyStatus(ctx context.Context, status string) error {
	comp, err := s.companies.GetCompany(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Hệ thống chưa được khởi tạo.", menuOnlyRow())
	}

	if err := s.companies.UpdateStatus(ctx, comp.ID, status); err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không cập nhật được trạng thái hệ thống.", menuOnlyRow())
	}

	if status == "running" {
		return s.tg.SendMessage(ctx, fmt.Sprintf("▶️ %s đã hoạt động trở lại.", comp.Name), menuOnlyRow())
	}
	return s.tg.SendMessage(ctx, fmt.Sprintf("⏸ %s đã tạm dừng.", comp.Name), menuOnlyRow())
}

func formatOwnerActor(ownerID int64) string {
	return "telegram:" + strconv.FormatInt(ownerID, 10)
}
