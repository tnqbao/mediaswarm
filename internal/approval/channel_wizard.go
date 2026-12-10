package approval

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/provider/facebook"
	"github.com/tnqbao/mediaswarm/internal/provider/telegram"
	"github.com/tnqbao/mediaswarm/internal/publishing"
)

type PageLister interface {
	ListManagedPages(ctx context.Context, userAccessToken string) ([]facebook.ManagedPage, error)
}

type PageConnector interface {
	ConnectPage(ctx context.Context, input publishing.ConnectPageInput) (publishing.PageConnection, error)
}

type wizardState struct {
	step      string
	channelID string
	pages     []facebook.ManagedPage
	expiresAt time.Time
}

func (s *Service) setWizard(st wizardState) {
	st.expiresAt = time.Now().UTC().Add(10 * time.Minute)
	s.wizMu.Lock()
	s.wizard = &st
	s.wizMu.Unlock()
}

func (s *Service) getWizard() *wizardState {
	s.wizMu.Lock()
	defer s.wizMu.Unlock()
	if s.wizard == nil || time.Now().UTC().After(s.wizard.expiresAt) {
		s.wizard = nil
		return nil
	}
	cp := *s.wizard
	return &cp
}

func (s *Service) clearWizard() {
	s.wizMu.Lock()
	s.wizard = nil
	s.wizMu.Unlock()
}

func channelLabel(ch company.Channel) string {
	name := strings.TrimSpace(ch.Config.DisplayName)
	if name == "" {
		name = ch.Key
	}
	platform := strings.TrimSpace(ch.Config.Platform)
	if platform == "" {
		platform = "Facebook"
	}
	return fmt.Sprintf("%s (%s)", name, platform)
}

func (s *Service) replyChannels(ctx context.Context) error {
	s.clearWizard()
	channels, err := s.companies.ListChannels(ctx)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không tải được danh sách kênh.", nil)
	}

	var b strings.Builder
	b.WriteString("📺 DANH SÁCH KÊNH\n")
	var rows [][]telegram.InlineButton

	if len(channels) == 0 {
		b.WriteString("\nChưa có kênh nào. Bấm nút bên dưới để thêm kênh đầu tiên.")
	}

	for _, ch := range channels {
		icon := "⏸"
		if ch.Enabled {
			icon = "✅"
		}
		label := channelLabel(ch)
		fmt.Fprintf(&b, "\n%s %s: %s", icon, label, ch.Topic)
		rows = append(rows, []telegram.InlineButton{
			{Text: fmt.Sprintf("%s %s — Xem chi tiết", icon, label), CallbackData: "ch:view:" + ch.ID},
		})
	}

	rows = append(rows, []telegram.InlineButton{
		{Text: "➕ Thêm kênh mới", CallbackData: "ch:add"},
	})

	return s.tg.SendMessage(ctx, b.String(), rows)
}

func (s *Service) replyChannelDetail(ctx context.Context, channelID string) error {
	ch, err := s.companies.GetChannel(ctx, channelID)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không tìm thấy kênh này.", nil)
	}

	status := "⏸ Đang tắt"
	toggleLabel := "▶️ Bật kênh"
	if ch.Enabled {
		status = "🟢 Đang bật"
		toggleLabel = "⏸ Tắt kênh"
	}

	mode := "Tin tức (RSS)"
	if ch.Config.ContentMode == company.ContentModeCreative {
		mode = "Sáng tạo (Không cần RSS)"
	}

	sched := "Đăng ngay sau khi duyệt"
	if ch.Config.PublishingMode == company.PublishingModeScheduled && len(ch.Config.PostingTimes) > 0 {
		sched = fmt.Sprintf("Hẹn giờ %s (%s)", strings.Join(ch.Config.PostingTimes, ", "), ch.Config.Timezone)
	}

	idea := strings.TrimSpace(ch.Config.EditorialPrompt)
	if idea == "" {
		idea = ch.Topic
	}

	text := fmt.Sprintf(
		"📺 %s\n\n• Trạng thái: %s\n• Chủ đề / Idea: %s\n• Chế độ: %s\n• Số bài/ngày: %d bài\n• Lịch đăng: %s",
		channelLabel(ch), status, idea, mode, ch.DailyTarget, sched,
	)

	rows := [][]telegram.InlineButton{
		{
			{Text: "✏️ Sửa mô tả / Idea", CallbackData: "ch:edit_idea:" + ch.ID},
			{Text: "🔢 Số bài/ngày", CallbackData: "ch:edit_target:" + ch.ID},
		},
		{
			{Text: "⏰ Lên lịch đăng", CallbackData: "ch:edit_sched:" + ch.ID},
			{Text: "🔄 Đổi chế độ", CallbackData: "ch:toggle_mode:" + ch.ID},
		},
		{
			{Text: toggleLabel, CallbackData: "ch:toggle:" + ch.ID},
			{Text: "🗑 Xóa kênh", CallbackData: "ch:del_ask:" + ch.ID},
		},
		{
			{Text: "⬅️ Quay lại danh sách kênh", CallbackData: "cmd:channels"},
		},
	}

	return s.tg.SendMessage(ctx, text, rows)
}

func (s *Service) handleChannelCallback(ctx context.Context, cb *telegram.CallbackQuery, data string) error {
	switch {
	case data == "ch:add":
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Chọn nền tảng")
		rows := [][]telegram.InlineButton{
			{
				{Text: "📘 Facebook", CallbackData: "ch:add_fb"},
				{Text: "🎵 TikTok (Sắp ra mắt)", CallbackData: "ch:add_tiktok"},
			},
			{
				{Text: "⬅️ Hủy", CallbackData: "cmd:channels"},
			},
		}
		return s.tg.SendMessage(ctx, "➕ THÊM KÊNH MỚI — Bước 1/4\n\nChọn nền tảng bạn muốn kết nối:", rows)

	case data == "ch:add_tiktok":
		_ = s.tg.AnswerCallback(ctx, cb.ID, "TikTok hiện đang tạm tắt (chưa hỗ trợ)")
		return nil

	case data == "ch:add_fb":
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập User Access Token")
		if s.fbLister == nil || s.pageConnector == nil {
			return s.tg.SendMessage(ctx, "⚠️ Chưa cấu hình dịch vụ kết nối Facebook.", nil)
		}
		s.setWizard(wizardState{step: "add_fb_token"})
		return s.tg.SendMessage(ctx, "🔑 THÊM KÊNH — Bước 2/4\n\nGửi **Facebook User Access Token** của bạn vào đây để lấy danh sách Page.\n\n(Gõ /cancel để hủy. Token chỉ dùng 1 lần để lấy Page, không lưu dạng rõ.)", nil)

	case strings.HasPrefix(data, "ch:pick_page:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(data, "ch:pick_page:"))
		wiz := s.getWizard()
		if err != nil || wiz == nil || wiz.step != "add_fb_pick_page" || idx < 0 || idx >= len(wiz.pages) {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Phiên chọn Page đã hết hạn")
			return nil
		}
		page := wiz.pages[idx]
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Đang kết nối "+page.Name)

		chKey := makeChannelKey(page.Name, page.ID)
		ch, err := s.companies.CreateChannel(ctx, company.CreateChannelInput{
			Key:         chKey,
			Topic:       page.Name,
			DailyTarget: 1,
			Config: company.ChannelConfig{
				DisplayName:    page.Name,
				Platform:       "Facebook",
				ContentMode:    company.ContentModeCreative,
				Locale:         "vi-VN",
				MediaType:      "image",
				AspectRatio:    "1:1",
				Timezone:       "Asia/Ho_Chi_Minh",
				PublishingMode: company.PublishingModeImmediate,
			},
		})
		if err != nil {
			s.clearWizard()
			return s.tg.SendMessage(ctx, "⚠️ Không tạo được kênh: "+err.Error(), nil)
		}

		if _, err := s.pageConnector.ConnectPage(ctx, publishing.ConnectPageInput{
			ChannelID:      ch.ID,
			ExternalPageID: page.ID,
			AccessToken:    page.AccessToken,
		}); err != nil {
			_ = s.companies.DeleteChannel(ctx, ch.ID)
			s.clearWizard()
			return s.tg.SendMessage(ctx, "⚠️ Kết nối Facebook Page thất bại: "+err.Error(), nil)
		}

		s.setWizard(wizardState{step: "add_channel_idea", channelID: ch.ID})
		return s.tg.SendMessage(ctx, fmt.Sprintf("✅ Đã kết nối Page **%s**!\n\n📝 Bước 4/4 — Nhập mô tả / Idea nội dung cho kênh này (vd: Tâm sự đêm khuya, giọng văn nhẹ nhàng, sâu lắng):", page.Name), nil)

	case strings.HasPrefix(data, "ch:view:"):
		_ = s.tg.AnswerCallback(ctx, cb.ID, "OK")
		return s.replyChannelDetail(ctx, strings.TrimPrefix(data, "ch:view:"))

	case strings.HasPrefix(data, "ch:toggle:"):
		chID := strings.TrimPrefix(data, "ch:toggle:")
		ch, err := s.companies.GetChannel(ctx, chID)
		if err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không tìm thấy kênh")
			return nil
		}
		next := !ch.Enabled
		_, _ = s.companies.UpdateChannel(ctx, chID, company.UpdateChannelInput{Enabled: &next})
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Đã cập nhật trạng thái kênh")
		return s.replyChannelDetail(ctx, chID)

	case strings.HasPrefix(data, "ch:toggle_mode:"):
		chID := strings.TrimPrefix(data, "ch:toggle_mode:")
		ch, err := s.companies.GetChannel(ctx, chID)
		if err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không tìm thấy kênh")
			return nil
		}
		cfg := ch.Config
		if cfg.ContentMode == company.ContentModeCreative {
			cfg.ContentMode = company.ContentModeResearch
		} else {
			cfg.ContentMode = company.ContentModeCreative
		}
		_, _ = s.companies.UpdateChannel(ctx, chID, company.UpdateChannelInput{Config: &cfg})
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Đã đổi chế độ nội dung")
		return s.replyChannelDetail(ctx, chID)

	case strings.HasPrefix(data, "ch:edit_idea:"):
		chID := strings.TrimPrefix(data, "ch:edit_idea:")
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập mô tả mới")
		s.setWizard(wizardState{step: "edit_idea", channelID: chID})
		return s.tg.SendMessage(ctx, "✏️ Nhập mô tả / Idea mới cho kênh (gõ /cancel để hủy):", nil)

	case strings.HasPrefix(data, "ch:edit_target:"):
		chID := strings.TrimPrefix(data, "ch:edit_target:")
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập số bài/ngày")
		s.setWizard(wizardState{step: "edit_target", channelID: chID})
		return s.tg.SendMessage(ctx, "🔢 Nhập số bài viết mỗi ngày (vd: 1, 2 hoặc 3 — gõ /cancel để hủy):", nil)

	case strings.HasPrefix(data, "ch:edit_sched:"):
		chID := strings.TrimPrefix(data, "ch:edit_sched:")
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập lịch đăng")
		s.setWizard(wizardState{step: "edit_sched", channelID: chID})
		return s.tg.SendMessage(ctx, "⏰ Nhập giờ đăng bài theo giờ Việt Nam (vd: `09:00, 21:00`) hoặc gõ `ngay` để đăng ngay sau khi duyệt:", nil)

	case strings.HasPrefix(data, "ch:del_ask:"):
		chID := strings.TrimPrefix(data, "ch:del_ask:")
		ch, err := s.companies.GetChannel(ctx, chID)
		if err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không tìm thấy kênh")
			return nil
		}
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Xác nhận xóa?")
		rows := [][]telegram.InlineButton{
			{
				{Text: "🗑 Xác nhận xóa", CallbackData: "ch:del_yes:" + chID},
				{Text: "⬅️ Hủy", CallbackData: "ch:view:" + chID},
			},
		}
		return s.tg.SendMessage(ctx, fmt.Sprintf("⚠️ Bạn chắc chắn muốn xóa kênh **%s** khỏi hệ thống?", channelLabel(ch)), rows)

	case strings.HasPrefix(data, "ch:del_yes:"):
		chID := strings.TrimPrefix(data, "ch:del_yes:")
		if err := s.companies.DeleteChannel(ctx, chID); err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không xóa được kênh")
			return s.tg.SendMessage(ctx, "⚠️ Không thể xóa kênh (có thể đang có dữ liệu liên kết).", nil)
		}
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Đã xóa kênh")
		return s.replyChannels(ctx)
	}

	return nil
}

func (s *Service) handleWizardText(ctx context.Context, text string) (bool, error) {
	wiz := s.getWizard()
	if wiz == nil {
		return false, nil
	}

	if strings.EqualFold(strings.TrimSpace(text), "/cancel") {
		s.clearWizard()
		return true, s.tg.SendMessage(ctx, "Đã hủy thao tác.", nil)
	}

	switch wiz.step {
	case "add_fb_token":
		pages, err := s.fbLister.ListManagedPages(ctx, text)
		if err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Token không hợp lệ hoặc không lấy được danh sách Page. Vui lòng gửi lại hoặc gõ /cancel.", nil)
		}
		if len(pages) == 0 {
			s.clearWizard()
			return true, s.tg.SendMessage(ctx, "⚠️ Tài khoản này chưa quản lý Facebook Page nào.", nil)
		}

		s.setWizard(wizardState{step: "add_fb_pick_page", pages: pages})
		var rows [][]telegram.InlineButton
		for i, p := range pages {
			if i >= 20 {
				break
			}
			rows = append(rows, []telegram.InlineButton{
				{Text: fmt.Sprintf("📘 %s", p.Name), CallbackData: fmt.Sprintf("ch:pick_page:%d", i)},
			})
		}
		rows = append(rows, []telegram.InlineButton{{Text: "⬅️ Hủy", CallbackData: "cmd:channels"}})
		return true, s.tg.SendMessage(ctx, fmt.Sprintf("📘 Bước 3/4 — Tìm thấy %d Page. Chọn Page bạn muốn thêm:", len(pages)), rows)

	case "add_channel_idea", "edit_idea":
		idea := strings.TrimSpace(text)
		ch, err := s.companies.GetChannel(ctx, wiz.channelID)
		if err != nil {
			s.clearWizard()
			return true, s.tg.SendMessage(ctx, "⚠️ Không tìm thấy kênh.", nil)
		}
		cfg := ch.Config
		cfg.EditorialPrompt = idea
		if _, err := s.companies.UpdateChannel(ctx, ch.ID, company.UpdateChannelInput{
			Topic:  &idea,
			Config: &cfg,
		}); err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Lưu mô tả thất bại: "+err.Error(), nil)
		}
		s.clearWizard()
		return true, s.replyChannelDetail(ctx, ch.ID)

	case "edit_target":
		n, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil || n < 1 || n > 10 {
			return true, s.tg.SendMessage(ctx, "⚠️ Vui lòng nhập số nguyên từ 1 đến 10 (hoặc /cancel):", nil)
		}
		if _, err := s.companies.UpdateChannel(ctx, wiz.channelID, company.UpdateChannelInput{DailyTarget: &n}); err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Cập nhật thất bại: "+err.Error(), nil)
		}
		s.clearWizard()
		return true, s.replyChannelDetail(ctx, wiz.channelID)

	case "edit_sched":
		ch, err := s.companies.GetChannel(ctx, wiz.channelID)
		if err != nil {
			s.clearWizard()
			return true, s.tg.SendMessage(ctx, "⚠️ Không tìm thấy kênh.", nil)
		}
		cfg := ch.Config
		trimmed := strings.ToLower(strings.TrimSpace(text))
		if trimmed == "ngay" || trimmed == "immediate" {
			cfg.PublishingMode = company.PublishingModeImmediate
			cfg.PostingTimes = nil
		} else {
			parts := strings.Split(text, ",")
			var slots []string
			for _, p := range parts {
				if s := strings.TrimSpace(p); s != "" {
					slots = append(slots, s)
				}
			}
			cfg.Timezone = "Asia/Ho_Chi_Minh"
			cfg.PublishingMode = company.PublishingModeScheduled
			cfg.PostingTimes = slots
		}
		if _, err := s.companies.UpdateChannel(ctx, ch.ID, company.UpdateChannelInput{Config: &cfg}); err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Giờ không hợp lệ (đúng dạng `HH:MM`, vd `09:00, 21:00`). Nhập lại hoặc /cancel:", nil)
		}
		s.clearWizard()
		return true, s.replyChannelDetail(ctx, ch.ID)
	}

	return false, nil
}

var nonSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func makeChannelKey(name, pageID string) string {
	slug := nonSlugRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
	slug = strings.Trim(slug, "-")
	suffix := pageID
	if len(suffix) > 6 {
		suffix = suffix[len(suffix)-6:]
	}
	if slug == "" {
		return "fb-" + suffix
	}
	return slug + "-" + suffix
}
