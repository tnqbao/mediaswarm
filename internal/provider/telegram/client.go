package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tnqbao/mediaswarm/internal/provider"
)

const (
	providerName   = "telegram"
	defaultBaseURL = "https://api.telegram.org"
	maxRespBytes   = 2 << 20
)

type InlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message,omitempty"`
	CallbackQuery *CallbackQuery `json:"callback_query,omitempty"`
}

type PhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FileSize int64  `json:"file_size,omitempty"`
}

type MediaFile struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
}

type Message struct {
	MessageID int64       `json:"message_id"`
	From      User        `json:"from"`
	Chat      Chat        `json:"chat"`
	Text      string      `json:"text"`
	Caption   string      `json:"caption,omitempty"`
	Photo     []PhotoSize `json:"photo,omitempty"`
	Video     *MediaFile  `json:"video,omitempty"`
	Document  *MediaFile  `json:"document,omitempty"`
}

type Chat struct {
	ID int64 `json:"id"`
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message,omitempty"`
	Data    string   `json:"data"`
}

type User struct {
	ID int64 `json:"id"`
}

type Client struct {
	token         string
	baseURL       string
	allowedOwner  int64
	allowedChatID int64
	httpClient    *http.Client
}

func New(token string, ownerID, chatID int64) *Client {
	return &Client{
		token:         strings.TrimSpace(token),
		baseURL:       defaultBaseURL,
		allowedOwner:  ownerID,
		allowedChatID: chatID,
		httpClient:    &http.Client{Timeout: 35 * time.Second},
	}
}

func (c *Client) WithBaseURL(baseURL string) *Client {
	c.baseURL = strings.TrimRight(baseURL, "/")
	return c
}

func (c *Client) Health(ctx context.Context) (provider.ProviderHealth, error) {
	health := provider.ProviderHealth{
		Provider:     providerName,
		Capabilities: map[string]bool{"bot_api": false},
		CheckedAt:    time.Now().UTC(),
	}

	if c.token == "" {
		health.Readiness = provider.ReadinessNotConfigured
		health.Message = "telegram bot token is not configured"
		return health, nil
	}

	if err := c.call(ctx, "getMe", nil, nil); err != nil {
		health.Readiness = provider.ReadinessDegraded
		health.Message = err.Error()
		return health, nil
	}

	health.Readiness = provider.ReadinessReady
	health.Capabilities["bot_api"] = true
	return health, nil
}

func (c *Client) SendMessage(ctx context.Context, text string, rows [][]InlineButton) error {
	if c.allowedChatID == 0 {
		return provider.NewError(providerName, provider.ErrInvalidInput, "allowed chat ID is not configured", nil)
	}

	payload := map[string]any{
		"chat_id": c.allowedChatID,
		"text":    text,
	}

	if len(rows) > 0 {
		payload["reply_markup"] = map[string]any{"inline_keyboard": rows}
	}

	return c.call(ctx, "sendMessage", payload, nil)
}

func (c *Client) SendPhoto(ctx context.Context, photoPath, caption string, rows [][]InlineButton) error {
	return c.sendMedia(ctx, "sendPhoto", "photo", photoPath, caption, rows)
}

func (c *Client) SendVideo(ctx context.Context, videoPath, caption string, rows [][]InlineButton) error {
	return c.sendMedia(ctx, "sendVideo", "video", videoPath, caption, rows)
}

func (c *Client) AnswerCallback(ctx context.Context, callbackID, text string) error {
	return c.call(ctx, "answerCallbackQuery", map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
	}, nil)
}

func (c *Client) GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]Update, error) {
	var out []Update
	payload := map[string]any{
		"offset":          offset,
		"timeout":         timeoutSec,
		"allowed_updates": []string{"callback_query", "message"},
	}

	if err := c.call(ctx, "getUpdates", payload, &out); err != nil {
		return nil, err
	}

	return out, nil
}

func (c *Client) ValidateCallback(cb *CallbackQuery) error {
	if cb == nil {
		return provider.NewError(providerName, provider.ErrInvalidInput, "callback query is nil", nil)
	}

	if c.allowedOwner == 0 || cb.From.ID != c.allowedOwner {
		return provider.NewError(providerName, provider.ErrPermissionDenied, "unauthorized telegram actor", nil)
	}

	if cb.Message != nil && c.allowedChatID != 0 && cb.Message.Chat.ID != c.allowedChatID {
		return provider.NewError(providerName, provider.ErrPermissionDenied, "unauthorized telegram chat", nil)
	}

	return nil
}

func (c *Client) ValidateMessage(msg *Message) error {
	if msg == nil {
		return provider.NewError(providerName, provider.ErrInvalidInput, "message is nil", nil)
	}

	if c.allowedOwner == 0 || msg.From.ID != c.allowedOwner {
		return provider.NewError(providerName, provider.ErrPermissionDenied, "unauthorized telegram actor", nil)
	}

	if c.allowedChatID != 0 && msg.Chat.ID != c.allowedChatID {
		return provider.NewError(providerName, provider.ErrPermissionDenied, "unauthorized telegram chat", nil)
	}

	return nil
}

func (c *Client) sendMedia(ctx context.Context, method, fieldName, mediaPath, caption string, rows [][]InlineButton) error {
	if c.token == "" {
		return provider.NewError(providerName, provider.ErrAuthRequired, "telegram bot token is required", nil)
	}

	if c.allowedChatID == 0 {
		return provider.NewError(providerName, provider.ErrInvalidInput, "allowed chat ID is not configured", nil)
	}

	file, err := os.Open(mediaPath)
	if err != nil {
		return provider.NewError(providerName, provider.ErrInvalidInput, "cannot open media file", err)
	}
	defer file.Close()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	_ = writer.WriteField("chat_id", strconv.FormatInt(c.allowedChatID, 10))
	if strings.TrimSpace(caption) != "" {
		_ = writer.WriteField("caption", caption)
	}

	if len(rows) > 0 {
		markup, err := json.Marshal(map[string]any{"inline_keyboard": rows})
		if err != nil {
			return err
		}
		_ = writer.WriteField("reply_markup", string(markup))
	}

	part, err := writer.CreateFormFile(fieldName, filepath.Base(mediaPath))
	if err != nil {
		return err
	}

	if _, err := io.Copy(part, file); err != nil {
		return err
	}

	if err := writer.Close(); err != nil {
		return err
	}

	endpoint := fmt.Sprintf("%s/bot%s/%s", c.baseURL, c.token, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "telegram media upload failed", err)
	}
	defer resp.Body.Close()

	return decodeEnvelope(resp.Body, nil)
}

func (c *Client) call(ctx context.Context, method string, reqBody any, out any) error {
	if c.token == "" {
		return provider.NewError(providerName, provider.ErrAuthRequired, "telegram bot token is required", nil)
	}

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}

	endpoint := fmt.Sprintf("%s/bot%s/%s", c.baseURL, c.token, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "telegram request failed", err)
	}
	defer resp.Body.Close()

	return decodeEnvelope(resp.Body, out)
}

func decodeEnvelope(r io.Reader, out any) error {
	rawResp, err := io.ReadAll(io.LimitReader(r, maxRespBytes))
	if err != nil {
		return provider.NewError(providerName, provider.ErrTemporary, "read telegram response failed", err)
	}

	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
	}

	if err := json.Unmarshal(rawResp, &envelope); err != nil {
		return provider.NewError(providerName, provider.ErrUpstreamChanged, "invalid telegram JSON", err)
	}

	if !envelope.OK {
		return classifyError(envelope.ErrorCode, envelope.Description)
	}

	if out != nil && len(envelope.Result) > 0 {
		return json.Unmarshal(envelope.Result, out)
	}

	return nil
}

func classifyError(code int, desc string) error {
	switch code {
	case http.StatusUnauthorized:
		return provider.NewError(providerName, provider.ErrAuthRequired, desc, nil)
	case http.StatusForbidden:
		return provider.NewError(providerName, provider.ErrPermissionDenied, desc, nil)
	case http.StatusTooManyRequests:
		return provider.NewError(providerName, provider.ErrRateLimited, desc, nil)
	default:
		return provider.NewError(providerName, provider.ErrTemporary, desc, nil)
	}
}

const maxDownloadBytes = 25 << 20 // 25 MB

// DownloadFile resolves a Telegram file_id via getFile and saves the file into destDir, returning the saved path.
func (c *Client) DownloadFile(ctx context.Context, fileID, destDir, namePrefix string) (string, error) {
	if strings.TrimSpace(fileID) == "" {
		return "", provider.NewError(providerName, provider.ErrInvalidInput, "file_id is required", nil)
	}

	var fileInfo struct {
		FilePath string `json:"file_path"`
	}
	if err := c.call(ctx, "getFile", map[string]any{"file_id": fileID}, &fileInfo); err != nil {
		return "", err
	}
	if strings.TrimSpace(fileInfo.FilePath) == "" {
		return "", provider.NewError(providerName, provider.ErrUpstreamChanged, "telegram getFile returned empty file_path", nil)
	}

	fileURL := fmt.Sprintf("%s/file/bot%s/%s", c.baseURL, c.token, strings.TrimLeft(fileInfo.FilePath, "/"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return "", err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", provider.NewError(providerName, provider.ErrTemporary, "download telegram file failed", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return "", provider.NewError(providerName, provider.ErrTemporary, fmt.Sprintf("telegram file download HTTP %d", resp.StatusCode), nil)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadBytes+1))
	if err != nil {
		return "", provider.NewError(providerName, provider.ErrTemporary, "read telegram file failed", err)
	}
	if len(data) == 0 || len(data) > maxDownloadBytes {
		return "", provider.NewError(providerName, provider.ErrInvalidInput, "telegram file size out of bounds", nil)
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("create reference dir: %w", err)
	}

	ext := strings.ToLower(filepath.Ext(fileInfo.FilePath))
	if ext == "" {
		ext = ".bin"
	}
	outPath := filepath.Join(destDir, fmt.Sprintf("%s_%d%s", namePrefix, time.Now().UTC().UnixNano(), ext))
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return "", fmt.Errorf("write telegram file: %w", err)
	}

	return outPath, nil
}
