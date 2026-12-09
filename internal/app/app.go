package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tnqbao/mediaswarm/internal/approval"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/config"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/provider/muse"
	"github.com/tnqbao/mediaswarm/internal/provider/telegram"
	"github.com/tnqbao/mediaswarm/internal/server"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

type DoctorReport struct {
	DataDir    string `json:"data_dir"`
	DBPath     string `json:"db_path"`
	DBStatus   string `json:"db_status"`
	AgyBinary  string `json:"agy_binary"`
	FFmpegBin  string `json:"ffmpeg_binary"`
	FFprobeBin string `json:"ffprobe_binary"`
	ChromeBin  string `json:"chrome_binary,omitempty"`
}

func NewLogger(level string) *slog.Logger {
	var slogLevel slog.Level
	switch level {
	case "debug":
		slogLevel = slog.LevelDebug
	case "warn":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
	}

	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slogLevel}))
}

func Serve(cfg *config.Config, logger *slog.Logger) error {
	db, err := database.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if _, err := db.MigrateUp(ctx); err != nil {
		return fmt.Errorf("migrate up: %w", err)
	}

	compRepo := company.NewRepository(db.SQL())
	if err := compRepo.EnsureSeeded(ctx, cfg.InitialChannels...); err != nil {
		return fmt.Errorf("seed company: %w", err)
	}

	wfRepo := workflow.NewRepository(db.SQL())
	wfSvc := workflow.NewService(wfRepo)

	compCtrl := company.NewController(compRepo)
	wfCtrl := workflow.NewController(wfSvc)

	museCtrl, museDriver, err := buildMuse(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer museDriver.Shutdown()

	if cfg.TelegramBotToken != "" && cfg.TelegramMode == "polling" && cfg.TelegramOwner != 0 {
		tgClient := telegram.New(cfg.TelegramBotToken, cfg.TelegramOwner, cfg.TelegramChatID)
		apprSvc := approval.NewService(approval.NewRepository(db.SQL()), wfSvc, compRepo, tgClient, cfg.TelegramOwner, logger)
		go apprSvc.RunPoller(ctx)
	}

	srv := server.New(cfg.HTTPAddr, cfg.AdminToken, db, logger, compCtrl, wfCtrl)
	srv.MountAdmin(cfg.AdminToken, museCtrl)
	return srv.Start(ctx)
}

func buildMuse(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*muse.Controller, *muse.BrowserDriver, error) {
	key, err := muse.LoadOrCreateMasterKey(cfg.MasterKeyFile, cfg.DataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("muse master key: %w", err)
	}

	store, err := muse.NewEncryptedStore(filepath.Join(cfg.DataDir, "muse-sessions.enc"), key)
	if err != nil {
		return nil, nil, err
	}

	pool, err := muse.NewAccountPool(store)
	if err != nil {
		return nil, nil, fmt.Errorf("load muse sessions: %w", err)
	}

	validator := muse.NewSessionValidator(cfg.MuseSiteURL)
	driver, err := muse.NewBrowserDriver(muse.BrowserDriverConfig{
		DataDir:     cfg.DataDir,
		ChromeBin:   cfg.ChromeBin,
		SiteURL:     cfg.MuseSiteURL,
		CDPPort:     cfg.MuseCDPPort,
		Concurrency: cfg.MuseConcurrency,
		NoSandbox:   cfg.MuseNoSandbox,
	}, pool, validator, logger)
	if err != nil {
		return nil, nil, err
	}

	driver.StartKeepalive(ctx, 10*time.Minute)
	return muse.NewController(pool, validator, driver), driver, nil
}

func MigrateUp(cfg *config.Config, logger *slog.Logger) error {
	db, err := database.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	applied, err := db.MigrateUp(context.Background())
	if err != nil {
		return err
	}

	logger.Info("migrations completed", "applied", applied)
	return nil
}

func Doctor(cfg *config.Config) DoctorReport {
	dbStatus := "ok"
	db, err := database.Open(cfg.DBPath)
	if err != nil {
		dbStatus = err.Error()
	} else {
		if pingErr := db.Ping(context.Background()); pingErr != nil {
			dbStatus = pingErr.Error()
		}
		_ = db.Close()
	}

	return DoctorReport{
		DataDir:    cfg.DataDir,
		DBPath:     cfg.DBPath,
		DBStatus:   dbStatus,
		AgyBinary:  binaryStatus(cfg.AgyBin),
		FFmpegBin:  binaryStatus(cfg.FFmpegBin),
		FFprobeBin: binaryStatus(cfg.FFprobeBin),
		ChromeBin:  binaryStatus(cfg.ChromeBin),
	}
}

func binaryStatus(name string) string {
	if name == "" {
		return "not_configured"
	}

	resolved, err := exec.LookPath(name)
	if err != nil {
		return "missing"
	}

	return resolved
}
