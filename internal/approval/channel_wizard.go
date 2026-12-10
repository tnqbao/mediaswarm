package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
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

type FacebookOAuthProvider interface {
	BuildOAuthURL(appID, redirectURI, state string) string
	ExchangeOAuthCode(ctx context.Context, appID, appSecret, redirectURI, code string) (string, error)
}

// RegisterRoutes mounts the public Facebook OAuth redirect callback under /api/v1.
func (s *Service) RegisterRoutes(api *gin.RouterGroup) {
	api.GET("/oauth/facebook/callback", s.handleFacebookOAuthCallback)
}

func (s *Service) oauthConfigured() bool {
	return s.fbOAuth != nil && s.metaAppID != "" && s.metaAppSecret != "" && s.publicURL != ""
}

func (s *Service) oauthRedirectURI() string {
	return s.publicURL + "/api/v1/oauth/facebook/callback"
}

func (s *Service) issueOAuthState() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	state := hex.EncodeToString(buf[:])

	now := time.Now().UTC()
	s.wizMu.Lock()
	if s.oauthStates == nil {
		s.oauthStates = make(map[string]time.Time)
	}
	for k, exp := range s.oauthStates {
		if now.After(exp) {
			delete(s.oauthStates, k)
		}
	}
	s.oauthStates[state] = now.Add(10 * time.Minute)
	s.wizMu.Unlock()
	return state
}

func (s *Service) consumeOAuthState(state string) bool {
	s.wizMu.Lock()
	defer s.wizMu.Unlock()
	exp, ok := s.oauthStates[state]
	if !ok {
		return false
	}
	delete(s.oauthStates, state)
	return time.Now().UTC().Before(exp)
}

func (s *Service) handleFacebookOAuthCallback(c *gin.Context) {
	if !s.oauthConfigured() || s.fbLister == nil {
		c.Data(http.StatusServiceUnavailable, "text/html; charset=utf-8", []byte("<h3>MediaSwarm: Facebook OAuth chưa được cấu hình.</h3>"))
		return
	}

	if errMsg := strings.TrimSpace(c.Query("error_description")); errMsg != "" {
		c.Data(http.StatusBadRequest, "text/html; charset=utf-8", []byte("<h3>Đăng nhập Facebook đã bị hủy hoặc thất bại. Bạn có thể đóng cửa sổ này và quay lại Telegram.</h3>"))
		return
	}

	state := strings.TrimSpace(c.Query("state"))
	code := strings.TrimSpace(c.Query("code"))
	if state == "" || code == "" || !s.consumeOAuthState(state) {
		c.Data(http.StatusBadRequest, "text/html; charset=utf-8", []byte("<h3>Phiên đăng nhập không hợp lệ hoặc đã hết hạn. Vui lòng quay lại Telegram và bấm Đăng nhập Facebook lại.</h3>"))
		return
	}

	userToken, err := s.fbOAuth.ExchangeOAuthCode(c.Request.Context(), s.metaAppID, s.metaAppSecret, s.oauthRedirectURI(), code)
	if err != nil {
		s.logger.Warn("facebook oauth code exchange failed", "error", err)
		c.Data(http.StatusBadGateway, "text/html; charset=utf-8", []byte("<h3>Không lấy được token từ Facebook. Vui lòng thử lại hoặc dùng cách nhập Access Token thủ công trên Telegram.</h3>"))
		return
	}

	pages, err := s.fbLister.ListManagedPages(c.Request.Context(), userToken)
	if err != nil {
		s.logger.Warn("facebook oauth list pages failed", "error", err)
		c.Data(http.StatusBadGateway, "text/html; charset=utf-8", []byte("<h3>Đã đăng nhập nhưng không lấy được danh sách Facebook Page. Vui lòng kiểm tra quyền pages_show_list của App.</h3>"))
		return
	}

	if err := s.sendPagePicker(c.Request.Context(), pages); err != nil {
		s.logger.Warn("send telegram page picker after oauth failed", "error", err)
	}

	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte("<h3>✅ Đăng nhập Facebook thành công!</h3><p>Bạn có thể đóng cửa sổ này và quay lại Telegram để chọn Page.</p>"))
}

func (s *Service) sendPagePicker(ctx context.Context, pages []facebook.ManagedPage) error {
	if len(pages) == 0 {
		s.clearWizard()
		return s.tg.SendMessage(ctx, "⚠️ Tài khoản này chưa quản lý Facebook Page nào.", [][]telegram.InlineButton{backAndMenuRow("ch:add_fb")})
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
	rows = append(rows, backAndMenuRow("ch:add_fb"))
	return s.tg.SendMessage(ctx, fmt.Sprintf("📘 Bước 3/4 — Tìm thấy %d Page. Chọn Page bạn muốn thêm:", len(pages)), rows)
}

type wizardState struct {
	step       string
	channelID  string
	callbackID string
	gate       string
	actor      string
	pages      []facebook.ManagedPage
	expiresAt  time.Time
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
	rows = append(rows, []telegram.InlineButton{
		{Text: "🏠 Về menu", CallbackData: "cmd:start"},
	})

	return s.tg.SendMessage(ctx, b.String(), rows)
}

func (s *Service) replyChannelDetail(ctx context.Context, channelID string) error {
	s.clearWizard()
	ch, err := s.companies.GetChannel(ctx, channelID)
	if err != nil {
		return s.tg.SendMessage(ctx, "⚠️ Không tìm thấy kênh này.", [][]telegram.InlineButton{backAndMenuRow("cmd:channels")})
	}

	status := "⏸ Đang tắt"
	toggleLabel := "▶️ Bật kênh"
	if ch.Enabled {
		status = "🟢 Đang bật"
		toggleLabel = "⏸ Tắt kênh"
	}

	mode := "Tin tức (AI tự tìm web)"
	if ch.Config.ContentMode == company.ContentModeCreative {
		mode = "Sáng tạo (AI tự viết)"
	} else if len(ch.Config.SourceURLs) > 0 {
		mode = "Tin tức (RSS)"
	}

	sched := "Đăng ngay sau khi duyệt"
	if ch.Config.PublishingMode == company.PublishingModeScheduled && len(ch.Config.PostingTimes) > 0 {
		sched = fmt.Sprintf("Hẹn giờ %s (%s)", strings.Join(ch.Config.PostingTimes, ", "), ch.Config.Timezone)
	}

	idea := strings.TrimSpace(ch.Config.EditorialPrompt)
	if idea == "" {
		idea = ch.Topic
	}

	styleRefStatus := "Chưa đặt"
	if strings.TrimSpace(ch.Config.StyleRefPath) != "" {
		styleRefStatus = "Đã lưu"
		if note := strings.TrimSpace(ch.Config.StyleRefNote); note != "" {
			styleRefStatus += " (" + note + ")"
		}
	}

	localeLabel := strings.TrimSpace(ch.Config.Locale)
	if localeLabel == "" {
		localeLabel = "vi-VN"
	}

	text := fmt.Sprintf(
		"📺 %s\n\n• Trạng thái: %s\n• Chủ đề / Idea: %s\n• Ngôn ngữ: %s\n• Chế độ: %s\n• Số bài/ngày: %d bài\n• Lịch đăng: %s\n• Ảnh/Video mẫu (Style): %s",
		channelLabel(ch), status, idea, localeLabel, mode, ch.DailyTarget, sched, styleRefStatus,
	)

	rows := [][]telegram.InlineButton{
		{
			{Text: "🚀 Tạo bài đăng ngay (Ngoài lịch)", CallbackData: "ch:run_now:" + ch.ID},
		},
		{
			{Text: "✏️ Sửa mô tả / Idea", CallbackData: "ch:edit_idea:" + ch.ID},
			{Text: "🌐 Ngôn ngữ", CallbackData: "ch:edit_locale:" + ch.ID},
		},
		{
			{Text: "🖼 Ảnh/Video mẫu", CallbackData: "ch:edit_style:" + ch.ID},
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
		backAndMenuRow("cmd:channels"),
	}

	return s.tg.SendMessage(ctx, text, rows)
}

func (s *Service) handleChannelCallback(ctx context.Context, cb *telegram.CallbackQuery, data string) error {
	switch {
	case data == "ch:add":
		s.clearWizard()
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Chọn nền tảng")
		rows := [][]telegram.InlineButton{
			{
				{Text: "📘 Facebook", CallbackData: "ch:add_fb"},
				{Text: "🎵 TikTok (Sắp ra mắt)", CallbackData: "ch:add_tiktok"},
			},
			backAndMenuRow("cmd:channels"),
		}
		return s.tg.SendMessage(ctx, "➕ THÊM KÊNH MỚI — Bước 1/4\n\nChọn nền tảng bạn muốn kết nối:", rows)

	case data == "ch:add_tiktok":
		_ = s.tg.AnswerCallback(ctx, cb.ID, "TikTok hiện đang tạm tắt (chưa hỗ trợ)")
		return nil

	case data == "ch:add_fb":
		s.clearWizard()
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Chọn cách kết nối Facebook")
		if s.fbLister == nil || s.pageConnector == nil {
			return s.tg.SendMessage(ctx, "⚠️ Chưa cấu hình dịch vụ kết nối Facebook.", [][]telegram.InlineButton{backAndMenuRow("ch:add")})
		}
		var rows [][]telegram.InlineButton
		if s.oauthConfigured() {
			state := s.issueOAuthState()
			oauthURL := s.fbOAuth.BuildOAuthURL(s.metaAppID, s.oauthRedirectURI(), state)
			rows = append(rows, []telegram.InlineButton{
				{Text: "🔐 Đăng nhập Facebook (App MediaSwarm)", URL: oauthURL},
			})
		} else {
			rows = append(rows, []telegram.InlineButton{
				{Text: "🔐 Đăng nhập Facebook (App MediaSwarm)", CallbackData: "ch:add_fb_oauth_help"},
			})
		}
		rows = append(rows,
			[]telegram.InlineButton{{Text: "🔑 Nhập Access Token thủ công", CallbackData: "ch:add_fb_manual"}},
			backAndMenuRow("ch:add"),
		)
		return s.tg.SendMessage(ctx, "📘 THÊM KÊNH FACEBOOK — Bước 2/4\n\nChọn cách kết nối tài khoản Facebook của bạn:\n• **Đăng nhập Facebook**: mở cửa sổ đăng nhập qua App MediaSwarm để tự lấy danh sách Page.\n• **Nhập Access Token thủ công**: dán User Access Token trực tiếp.", rows)

	case data == "ch:add_fb_oauth_help":
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Cần cấu hình OAuth trong env")
		rows := [][]telegram.InlineButton{
			{{Text: "🔑 Nhập Access Token thủ công", CallbackData: "ch:add_fb_manual"}},
			backAndMenuRow("ch:add_fb"),
		}
		return s.tg.SendMessage(ctx, "⚙️ Để dùng popup **Đăng nhập Facebook**, cần cấu hình đủ 3 biến trong `~/.config/mediaswarm/env`:\n• `MEDIASWARM_META_APP_ID`\n• `MEDIASWARM_META_APP_SECRET`\n• `MEDIASWARM_PUBLIC_URL` (domain HTTPS trỏ vào VPS, và thêm `<PUBLIC_URL>/api/v1/oauth/facebook/callback` vào Valid OAuth Redirect URIs trên Meta App)\n\nTrong lúc chưa bật OAuth, bạn có thể bấm **🔑 Nhập Access Token thủ công** bên dưới.", rows)

	case data == "ch:add_fb_manual":
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập User Access Token")
		if s.fbLister == nil || s.pageConnector == nil {
			return s.tg.SendMessage(ctx, "⚠️ Chưa cấu hình dịch vụ kết nối Facebook.", [][]telegram.InlineButton{backAndMenuRow("ch:add_fb")})
		}
		s.setWizard(wizardState{step: "add_fb_token"})
		return s.tg.SendMessage(ctx, "🔑 THÊM KÊNH — Bước 2/4\n\nGửi **Facebook User Access Token** của bạn vào đây để lấy danh sách Page.\n\n(Token chỉ dùng 1 lần để lấy Page, không lưu dạng rõ.)", [][]telegram.InlineButton{backAndMenuRow("ch:add_fb")})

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
		return s.tg.SendMessage(ctx, fmt.Sprintf("✅ Đã kết nối Page **%s**!\n\n📝 Bước 4/4 — Nhập mô tả / Idea nội dung cho kênh này (vd: Tâm sự đêm khuya, giọng văn nhẹ nhàng, sâu lắng):", page.Name), [][]telegram.InlineButton{backAndMenuRow("ch:view:" + ch.ID)})

	case strings.HasPrefix(data, "ch:view:"):
		_ = s.tg.AnswerCallback(ctx, cb.ID, "OK")
		return s.replyChannelDetail(ctx, strings.TrimPrefix(data, "ch:view:"))

	case strings.HasPrefix(data, "ch:run_now:"):
		chID := strings.TrimPrefix(data, "ch:run_now:")
		ch, err := s.companies.GetChannel(ctx, chID)
		if err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không tìm thấy kênh")
			return nil
		}
		if _, err := s.repo.TriggerAdHocPost(ctx, chID); err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không thể tạo bài ngay")
			return s.tg.SendMessage(ctx, "⚠️ Không thể kích hoạt tạo bài ngay: "+err.Error(), [][]telegram.InlineButton{backAndMenuRow("ch:view:" + chID)})
		}
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Đang tạo bài đăng ngay!")
		msg := fmt.Sprintf(
			"🚀 Đã kích hoạt tạo bài đăng ngay cho kênh **%s**!\n\n• Không ảnh hưởng đến lịch đăng và chỉ tiêu hàng ngày.\n• AI đang lên ý tưởng và sẽ gửi duyệt trong khoảng 15–30 giây.",
			channelLabel(ch),
		)
		return s.tg.SendMessage(ctx, msg, [][]telegram.InlineButton{backAndMenuRow("ch:view:" + chID)})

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
		return s.tg.SendMessage(ctx, "✏️ Nhập mô tả / Idea mới cho kênh:", [][]telegram.InlineButton{backAndMenuRow("ch:view:" + chID)})

	case strings.HasPrefix(data, "ch:edit_locale:"):
		chID := strings.TrimPrefix(data, "ch:edit_locale:")
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Chọn ngôn ngữ")
		s.setWizard(wizardState{step: "edit_locale", channelID: chID})
		rows := [][]telegram.InlineButton{
			{
				{Text: "🇻🇳 Tiếng Việt (vi-VN)", CallbackData: "ch:set_locale:" + chID + ":vi-VN"},
				{Text: "🇺🇸 English (en-US)", CallbackData: "ch:set_locale:" + chID + ":en-US"},
			},
			{
				{Text: "🇹🇭 ไทย (th-TH)", CallbackData: "ch:set_locale:" + chID + ":th-TH"},
				{Text: "🇲🇽 Español (es-MX)", CallbackData: "ch:set_locale:" + chID + ":es-MX"},
			},
			{
				{Text: "🇯🇵 日本語 (ja-JP)", CallbackData: "ch:set_locale:" + chID + ":ja-JP"},
				{Text: "🇰🇷 한국어 (ko-KR)", CallbackData: "ch:set_locale:" + chID + ":ko-KR"},
			},
			backAndMenuRow("ch:view:" + chID),
		}
		return s.tg.SendMessage(ctx, "🌐 Chọn ngôn ngữ viết tiêu đề & caption cho kênh (hoặc gõ mã ngôn ngữ khác như `fr-FR`, `zh-CN`):", rows)

	case strings.HasPrefix(data, "ch:set_locale:"):
		rest := strings.TrimPrefix(data, "ch:set_locale:")
		idx := strings.LastIndexByte(rest, ':')
		if idx <= 0 || idx >= len(rest)-1 {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Ngôn ngữ không hợp lệ")
			return nil
		}
		chID := rest[:idx]
		locale := rest[idx+1:]
		ch, err := s.companies.GetChannel(ctx, chID)
		if err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không tìm thấy kênh")
			return nil
		}
		cfg := ch.Config
		cfg.Locale = locale
		if _, err := s.companies.UpdateChannel(ctx, chID, company.UpdateChannelInput{Config: &cfg}); err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Cập nhật thất bại")
			return nil
		}
		s.clearWizard()
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Đã đổi ngôn ngữ sang "+locale)
		return s.replyChannelDetail(ctx, chID)

	case strings.HasPrefix(data, "ch:edit_style:"):
		chID := strings.TrimPrefix(data, "ch:edit_style:")
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Gửi ảnh/video mẫu")
		s.setWizard(wizardState{step: "edit_style", channelID: chID})
		return s.tg.SendMessage(ctx, "🖼 Gửi **1 ảnh hoặc video mẫu** (có thể kèm chú thích style, vd: \"Tone màu tối điện ảnh, ánh sáng mờ ảo\") để dùng làm reference mỗi khi AI tạo ảnh cho kênh này.\n\nHoặc gõ `xoa` để bỏ ảnh mẫu hiện tại:", [][]telegram.InlineButton{backAndMenuRow("ch:view:" + chID)})

	case strings.HasPrefix(data, "ch:edit_target:"):
		chID := strings.TrimPrefix(data, "ch:edit_target:")
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập số bài/ngày")
		s.setWizard(wizardState{step: "edit_target", channelID: chID})
		return s.tg.SendMessage(ctx, "🔢 Nhập số bài viết mỗi ngày (vd: 1, 2 hoặc 3):", [][]telegram.InlineButton{backAndMenuRow("ch:view:" + chID)})

	case strings.HasPrefix(data, "ch:edit_sched:"):
		chID := strings.TrimPrefix(data, "ch:edit_sched:")
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Nhập lịch đăng")
		s.setWizard(wizardState{step: "edit_sched", channelID: chID})
		return s.tg.SendMessage(ctx, "⏰ Nhập giờ đăng bài theo giờ Việt Nam (vd: `09:00, 21:00`) hoặc gõ `ngay` để đăng ngay sau khi duyệt:", [][]telegram.InlineButton{backAndMenuRow("ch:view:" + chID)})

	case strings.HasPrefix(data, "ch:del_ask:"):
		chID := strings.TrimPrefix(data, "ch:del_ask:")
		ch, err := s.companies.GetChannel(ctx, chID)
		if err != nil {
			_ = s.tg.AnswerCallback(ctx, cb.ID, "Không tìm thấy kênh")
			return nil
		}
		_ = s.tg.AnswerCallback(ctx, cb.ID, "Xác nhận xóa?")
		rows := [][]telegram.InlineButton{
			{{Text: "🗑 Xác nhận xóa", CallbackData: "ch:del_yes:" + chID}},
			backAndMenuRow("ch:view:" + chID),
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

func (s *Service) handleWizardMessage(ctx context.Context, msg *telegram.Message) (bool, error) {
	wiz := s.getWizard()
	if wiz == nil {
		return false, nil
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" {
		text = strings.TrimSpace(msg.Caption)
	}

	if strings.EqualFold(text, "/cancel") {
		s.clearWizard()
		return true, s.tg.SendMessage(ctx, "Đã hủy thao tác.", menuOnlyRow())
	}

	switch wiz.step {
	case "edit_locale":
		locale := strings.TrimSpace(text)
		if locale == "" {
			return true, s.tg.SendMessage(ctx, "⚠️ Vui lòng chọn nút ngôn ngữ hoặc nhập mã ngôn ngữ (vd: `en-US`, `vi-VN`, `th-TH`):", [][]telegram.InlineButton{backAndMenuRow("ch:view:" + wiz.channelID)})
		}
		ch, err := s.companies.GetChannel(ctx, wiz.channelID)
		if err != nil {
			s.clearWizard()
			return true, s.tg.SendMessage(ctx, "⚠️ Không tìm thấy kênh.", menuOnlyRow())
		}
		cfg := ch.Config
		cfg.Locale = locale
		if _, err := s.companies.UpdateChannel(ctx, ch.ID, company.UpdateChannelInput{Config: &cfg}); err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Lưu ngôn ngữ thất bại: "+err.Error(), [][]telegram.InlineButton{backAndMenuRow("ch:view:" + ch.ID)})
		}
		s.clearWizard()
		return true, s.replyChannelDetail(ctx, ch.ID)

	case "edit_style":
		ch, err := s.companies.GetChannel(ctx, wiz.channelID)
		if err != nil {
			s.clearWizard()
			return true, s.tg.SendMessage(ctx, "⚠️ Không tìm thấy kênh.", menuOnlyRow())
		}
		cfg := ch.Config
		if strings.EqualFold(text, "xoa") || strings.EqualFold(text, "clear") {
			cfg.StyleRefPath = ""
			cfg.StyleRefNote = ""
			if _, err := s.companies.UpdateChannel(ctx, ch.ID, company.UpdateChannelInput{Config: &cfg}); err != nil {
				return true, s.tg.SendMessage(ctx, "⚠️ Xóa ảnh mẫu thất bại: "+err.Error(), [][]telegram.InlineButton{backAndMenuRow("ch:view:" + ch.ID)})
			}
			s.clearWizard()
			return true, s.replyChannelDetail(ctx, ch.ID)
		}

		refPath, err := s.downloadReferenceMedia(ctx, msg, "chref_"+ch.ID)
		if err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Vui lòng gửi **1 ảnh hoặc video** (hoặc gõ `xoa` để bỏ mẫu cũ):", [][]telegram.InlineButton{backAndMenuRow("ch:view:" + ch.ID)})
		}
		cfg.StyleRefPath = refPath
		cfg.StyleRefNote = text
		if _, err := s.companies.UpdateChannel(ctx, ch.ID, company.UpdateChannelInput{Config: &cfg}); err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Lưu ảnh mẫu thất bại: "+err.Error(), [][]telegram.InlineButton{backAndMenuRow("ch:view:" + ch.ID)})
		}
		s.clearWizard()
		return true, s.replyChannelDetail(ctx, ch.ID)

	case "approval_feedback":
		refPath, _ := s.downloadReferenceMedia(ctx, msg, "fbref")
		feedback := text
		if feedback == "" && refPath == "" {
			return true, s.tg.SendMessage(ctx, "⚠️ Vui lòng nhập nội dung góp ý hoặc gửi ảnh/video mẫu (hoặc bấm Về menu để hủy):", menuOnlyRow())
		}

		storedReason := feedback
		if refPath != "" {
			if storedReason == "" {
				storedReason = "Tạo lại theo đúng phong cách của ảnh/video mẫu đính kèm."
			}
			storedReason = fmt.Sprintf("[REF_MEDIA:%s] %s", refPath, storedReason)
		}

		target, wf, err := s.repo.ConsumeAndApproveWithReason(ctx, wiz.callbackID, wiz.actor, storedReason)
		s.clearWizard()
		if err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Không thể gửi góp ý: bài viết đã được xử lý hoặc phiên đã hết hạn.", menuOnlyRow())
		}
		chLabel := ""
		if ch, chErr := s.companies.GetChannel(ctx, wf.ChannelID); chErr == nil {
			chLabel = channelLabel(ch)
		}
		chSuffix := ""
		if chLabel != "" {
			chSuffix = " cho kênh " + chLabel
		}
		refNote := ""
		if refPath != "" {
			refNote = "\n🖼 Đã đính kèm ảnh/video mẫu làm style reference."
		}
		displayFeedback := feedback
		if displayFeedback == "" {
			displayFeedback = "(Theo ảnh/video mẫu đính kèm)"
		}
		actionNote := "AI đang chỉnh sửa lại nội dung theo đúng góp ý của bạn và sẽ gửi duyệt lại ngay."
		if target.Gate == "gate2" {
			actionNote = "Hệ thống đang xử lý lại bản hoàn chỉnh theo đúng góp ý của bạn và sẽ gửi duyệt lại ngay."
		}
		return true, s.tg.SendMessage(ctx, fmt.Sprintf("💬 Đã nhận góp ý%s:\n\"%s\"%s\n\n%s", chSuffix, displayFeedback, refNote, actionNote), nil)

	case "add_fb_token":
		pages, err := s.fbLister.ListManagedPages(ctx, text)
		if err != nil {
			return true, s.tg.SendMessage(ctx, "⚠️ Token không hợp lệ hoặc không lấy được danh sách Page. Vui lòng gửi lại:", [][]telegram.InlineButton{backAndMenuRow("ch:add_fb")})
		}
		return true, s.sendPagePicker(ctx, pages)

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

func (s *Service) downloadReferenceMedia(ctx context.Context, msg *telegram.Message, prefix string) (string, error) {
	if msg == nil {
		return "", fmt.Errorf("nil message")
	}

	var fileID string
	isVideo := false

	if len(msg.Photo) > 0 {
		fileID = msg.Photo[len(msg.Photo)-1].FileID
	} else if msg.Video != nil && msg.Video.FileID != "" {
		fileID = msg.Video.FileID
		isVideo = true
	} else if msg.Document != nil && msg.Document.FileID != "" {
		mime := strings.ToLower(msg.Document.MimeType)
		if strings.HasPrefix(mime, "image/") {
			fileID = msg.Document.FileID
		} else if strings.HasPrefix(mime, "video/") {
			fileID = msg.Document.FileID
			isVideo = true
		}
	}

	if fileID == "" {
		return "", fmt.Errorf("no image or video attached")
	}

	baseDir := s.dataDir
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	refDir := filepath.Join(baseDir, "references")
	savedPath, err := s.tg.DownloadFile(ctx, fileID, refDir, prefix)
	if err != nil {
		return "", err
	}

	if isVideo {
		if framePath, fErr := extractVideoKeyframe(ctx, s.ffmpegBin, savedPath); fErr == nil {
			return framePath, nil
		}
	}

	return savedPath, nil
}

func extractVideoKeyframe(ctx context.Context, ffmpegBin, videoPath string) (string, error) {
	if ffmpegBin == "" {
		ffmpegBin = "ffmpeg"
	}
	framePath := strings.TrimSuffix(videoPath, filepath.Ext(videoPath)) + "_frame.png"
	cmd := exec.CommandContext(ctx, ffmpegBin, "-y", "-ss", "00:00:01", "-i", videoPath, "-vframes", "1", framePath)
	if err := cmd.Run(); err != nil {
		cmd0 := exec.CommandContext(ctx, ffmpegBin, "-y", "-i", videoPath, "-vframes", "1", framePath)
		if err2 := cmd0.Run(); err2 != nil {
			return "", err2
		}
	}
	if st, err := os.Stat(framePath); err != nil || st.Size() == 0 {
		return "", fmt.Errorf("extracted keyframe missing or empty")
	}
	return framePath, nil
}
