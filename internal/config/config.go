package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	HTTPAddr         string
	PublicURL        string
	AdminToken       string
	DataDir          string
	DBPath           string
	MasterKeyFile    string
	AgyBin           string
	AgyModel         string
	AgyEffort        string
	ChromeBin        string
	FFmpegBin        string
	FFprobeBin       string
	MetaAPIVersion   string
	MetaAppID        string
	MetaAppSecret    string
	TelegramBotToken string
	TelegramMode     string
	TelegramOwner    int64
	TelegramChatID   int64
	InitialChannels  []string
	AgyConcurrency   int
	MuseConcurrency  int
	MuseSiteURL      string
	MuseCDPPort      int
	MuseNoSandbox    bool
	MaxStageAttempts int
	MaxQCRevisions   int
	LogLevel         string
}

func Load() (*Config, error) {
	dataDir := envString("MEDIASWARM_DATA_DIR", "/var/lib/mediaswarm")

	tgOwner, err := envInt64("MEDIASWARM_TELEGRAM_OWNER_ID", 0)
	if err != nil {
		return nil, err
	}

	tgChat, err := envInt64("MEDIASWARM_TELEGRAM_CHAT_ID", 0)
	if err != nil {
		return nil, err
	}

	agyConc, err := envInt("MEDIASWARM_AGY_CONCURRENCY", 1)
	if err != nil {
		return nil, err
	}

	museConc, err := envInt("MEDIASWARM_MUSE_CONCURRENCY", 1)
	if err != nil {
		return nil, err
	}

	museCDPPort, err := envInt("MEDIASWARM_MUSE_CDP_PORT", 19210)
	if err != nil {
		return nil, err
	}

	museNoSandbox, err := envBool("MEDIASWARM_MUSE_NO_SANDBOX", false)
	if err != nil {
		return nil, err
	}

	maxAttempts, err := envInt("MEDIASWARM_MAX_STAGE_ATTEMPTS", 3)
	if err != nil {
		return nil, err
	}

	maxRevisions, err := envInt("MEDIASWARM_MAX_QC_REVISIONS", 2)
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		HTTPAddr:         envString("MEDIASWARM_HTTP_ADDR", "127.0.0.1:8080"),
		PublicURL:        envString("MEDIASWARM_PUBLIC_URL", ""),
		AdminToken:       envString("MEDIASWARM_ADMIN_TOKEN", ""),
		DataDir:          dataDir,
		DBPath:           envString("MEDIASWARM_DB_PATH", filepath.Join(dataDir, "mediaswarm.db")),
		MasterKeyFile:    envString("MEDIASWARM_MASTER_KEY_FILE", ""),
		AgyBin:           envString("MEDIASWARM_AGY_BIN", "agy"),
		AgyModel:         envString("MEDIASWARM_AGY_MODEL", ""),
		AgyEffort:        strings.ToLower(envString("MEDIASWARM_AGY_EFFORT", "")),
		ChromeBin:        envString("MEDIASWARM_CHROME_BIN", ""),
		FFmpegBin:        envString("MEDIASWARM_FFMPEG_BIN", "ffmpeg"),
		FFprobeBin:       envString("MEDIASWARM_FFPROBE_BIN", "ffprobe"),
		MetaAPIVersion:   envString("MEDIASWARM_META_API_VERSION", "v27.0"),
		MetaAppID:        envString("MEDIASWARM_META_APP_ID", ""),
		MetaAppSecret:    envString("MEDIASWARM_META_APP_SECRET", ""),
		TelegramBotToken: envString("MEDIASWARM_TELEGRAM_BOT_TOKEN", ""),
		TelegramMode:     strings.ToLower(envString("MEDIASWARM_TELEGRAM_MODE", "polling")),
		TelegramOwner:    tgOwner,
		TelegramChatID:   tgChat,
		InitialChannels:  parseCSV(envString("MEDIASWARM_INITIAL_CHANNELS", "main")),
		AgyConcurrency:   agyConc,
		MuseConcurrency:  museConc,
		MuseSiteURL:      envString("MEDIASWARM_MUSE_SITE_URL", "https://muse.ai"),
		MuseCDPPort:      museCDPPort,
		MuseNoSandbox:    museNoSandbox,
		MaxStageAttempts: maxAttempts,
		MaxQCRevisions:   maxRevisions,
		LogLevel:         strings.ToLower(envString("MEDIASWARM_LOG_LEVEL", "info")),
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (c *Config) Validate() error {
	if c.HTTPAddr == "" {
		return fmt.Errorf("MEDIASWARM_HTTP_ADDR is required")
	}

	if c.DataDir == "" || c.DBPath == "" {
		return fmt.Errorf("MEDIASWARM_DATA_DIR and MEDIASWARM_DB_PATH are required")
	}

	if c.TelegramMode != "polling" && c.TelegramMode != "webhook" {
		return fmt.Errorf("MEDIASWARM_TELEGRAM_MODE must be polling or webhook")
	}

	if c.AgyConcurrency < 1 || c.MuseConcurrency < 1 {
		return fmt.Errorf("provider concurrency must be at least 1")
	}

	if c.MuseCDPPort < 1024 || c.MuseCDPPort > 65535 {
		return fmt.Errorf("MEDIASWARM_MUSE_CDP_PORT must be between 1024 and 65535")
	}

	if !strings.HasPrefix(c.MuseSiteURL, "https://") {
		return fmt.Errorf("MEDIASWARM_MUSE_SITE_URL must start with https://")
	}

	if c.MaxStageAttempts < 1 || c.MaxQCRevisions < 1 {
		return fmt.Errorf("retry and revision limits must be at least 1")
	}

	switch c.AgyEffort {
	case "", "none", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("MEDIASWARM_AGY_EFFORT must be one of none, low, medium, high, xhigh, max")
	}

	return nil
}

func envString(key, fallback string) string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}

	return val
}

func parseCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}

	return out
}

func envInt(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}

	val, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid integer for %s: %w", key, err)
	}

	return val, nil
}

func envBool(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}

	val, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("invalid boolean for %s: %w", key, err)
	}

	return val, nil
}

func envInt64(key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}

	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid integer for %s: %w", key, err)
	}

	return val, nil
}
