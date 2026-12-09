package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	HTTPAddr       string
	PublicURL      string
	DataDir        string
	DBPath         string
	MasterKeyFile  string
	AgyBin         string
	ChromeBin      string
	FFmpegBin      string
	FFprobeBin     string
	MetaAPIVersion string
	TelegramMode   string
	TelegramOwner  int64
	TelegramChatID int64
	AgyConcurrency int
	MuseConcurrency int
	MaxStageAttempts int
	MaxQCRevisions int
	LogLevel       string
}

func Load() (*Config, error) {
	dataDir := envString("MEDIASWARM_DATA_DIR", "/var/lib/mediaswarm")

	cfg := &Config{
		HTTPAddr:         envString("MEDIASWARM_HTTP_ADDR", "0.0.0.0:8080"),
		PublicURL:        envString("MEDIASWARM_PUBLIC_URL", ""),
		DataDir:          dataDir,
		DBPath:           envString("MEDIASWARM_DB_PATH", filepath.Join(dataDir, "mediaswarm.db")),
		MasterKeyFile:    envString("MEDIASWARM_MASTER_KEY_FILE", ""),
		AgyBin:           envString("MEDIASWARM_AGY_BIN", "agy"),
		ChromeBin:        envString("MEDIASWARM_CHROME_BIN", ""),
		FFmpegBin:        envString("MEDIASWARM_FFMPEG_BIN", "ffmpeg"),
		FFprobeBin:       envString("MEDIASWARM_FFPROBE_BIN", "ffprobe"),
		MetaAPIVersion:   envString("MEDIASWARM_META_API_VERSION", "v21.0"),
		TelegramMode:     strings.ToLower(envString("MEDIASWARM_TELEGRAM_MODE", "polling")),
		TelegramOwner:    envInt64("MEDIASWARM_TELEGRAM_OWNER_ID", 0),
		TelegramChatID:   envInt64("MEDIASWARM_TELEGRAM_CHAT_ID", 0),
		AgyConcurrency:   envInt("MEDIASWARM_AGY_CONCURRENCY", 1),
		MuseConcurrency:  envInt("MEDIASWARM_MUSE_CONCURRENCY", 1),
		MaxStageAttempts: envInt("MEDIASWARM_MAX_STAGE_ATTEMPTS", 3),
		MaxQCRevisions:   envInt("MEDIASWARM_MAX_QC_REVISIONS", 2),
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

	if c.MaxStageAttempts < 1 || c.MaxQCRevisions < 1 {
		return fmt.Errorf("retry and revision limits must be at least 1")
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

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}

	val, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}

	return val
}

func envInt64(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}

	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fallback
	}

	return val
}
