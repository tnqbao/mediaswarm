package app

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tnqbao/mediaswarm/internal/agent"
	"github.com/tnqbao/mediaswarm/internal/analytics"
	"github.com/tnqbao/mediaswarm/internal/approval"
	"github.com/tnqbao/mediaswarm/internal/budget"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/config"
	"github.com/tnqbao/mediaswarm/internal/database"
	"github.com/tnqbao/mediaswarm/internal/media/ffmpeg"
	"github.com/tnqbao/mediaswarm/internal/ops"
	"github.com/tnqbao/mediaswarm/internal/production"
	"github.com/tnqbao/mediaswarm/internal/provider/antigravity"
	"github.com/tnqbao/mediaswarm/internal/provider/facebook"
	"github.com/tnqbao/mediaswarm/internal/provider/muse"
	"github.com/tnqbao/mediaswarm/internal/provider/news"
	"github.com/tnqbao/mediaswarm/internal/provider/telegram"
	"github.com/tnqbao/mediaswarm/internal/publishing"
	"github.com/tnqbao/mediaswarm/internal/reporting"
	"github.com/tnqbao/mediaswarm/internal/research"
	"github.com/tnqbao/mediaswarm/internal/scheduler"
	"github.com/tnqbao/mediaswarm/internal/server"
	"github.com/tnqbao/mediaswarm/internal/task"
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

	comp, err := compRepo.GetCompany(ctx)
	if err != nil {
		return fmt.Errorf("load company: %w", err)
	}

	agentRepo := agent.NewRepository(db.SQL())
	if err := agentRepo.EnsureSeeded(ctx, comp.ID); err != nil {
		return fmt.Errorf("seed logical agents: %w", err)
	}
	if err := agentRepo.EnsureDefaultPrompts(ctx); err != nil {
		return fmt.Errorf("seed default prompts: %w", err)
	}

	budgetRepo := budget.NewRepository(db.SQL())
	if err := budgetRepo.EnsureDefaultLimits(ctx, comp.ID); err != nil {
		return fmt.Errorf("seed default budget limits: %w", err)
	}

	wfRepo := workflow.NewRepository(db.SQL())
	wfSvc := workflow.NewService(wfRepo)

	masterKey, err := muse.LoadOrCreateMasterKey(cfg.MasterKeyFile, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("master key: %w", err)
	}

	pubRepo, err := publishing.NewRepository(db.SQL(), masterKey)
	if err != nil {
		return fmt.Errorf("publishing repo: %w", err)
	}
	fbClient := facebook.New(cfg.MetaAPIVersion)
	pubSvc := publishing.NewService(pubRepo, wfSvc, fbClient)

	compCtrl := company.NewController(compRepo)
	wfCtrl := workflow.NewController(wfSvc)
	pubCtrl := publishing.NewController(pubSvc)

	museCtrl, museDriver, err := buildMuse(ctx, cfg, masterKey, logger)
	if err != nil {
		return err
	}
	defer museDriver.Shutdown()

	agyClient := antigravity.New(cfg.AgyBin, 2*time.Minute).WithModel(cfg.AgyModel).WithEffort(cfg.AgyEffort)
	newsClient := news.New()
	museClient := muse.New(museDriver, nil)
	resSvc := research.NewService(research.NewRepository(db.SQL()), wfSvc, newsClient)
	prodSvc := production.NewService(
		production.NewRepository(db.SQL()),
		wfSvc,
		museClient,
		ffmpeg.New(cfg.FFmpegBin, cfg.FFprobeBin),
		cfg.DataDir,
	)

	taskQueue := task.NewQueue(db.SQL())

	var tgClient *telegram.Client
	var apprSvc *approval.Service
	if cfg.TelegramBotToken != "" && cfg.TelegramMode == "polling" && cfg.TelegramOwner != 0 {
		tgClient = telegram.New(cfg.TelegramBotToken, cfg.TelegramOwner, cfg.TelegramChatID)
		apprSvc = approval.NewService(approval.NewRepository(db.SQL()), wfSvc, compRepo, tgClient, cfg.TelegramOwner, logger)
	}

	repSvc := reporting.NewService(db.SQL(), compRepo)
	var bgWG sync.WaitGroup
	pipeline := scheduler.NewPipeline(db.SQL(), compRepo, wfSvc, resSvc, agyClient, prodSvc, apprSvc, pubSvc, taskQueue, nil).WithAgents(agentRepo).WithBudgets(budgetRepo)
	if apprSvc != nil {
		apprSvc.WithChannelOnboarding(fbClient, pubSvc)
		apprSvc.WithFacebookOAuth(cfg.MetaAppID, cfg.MetaAppSecret, cfg.PublicURL, fbClient)
		apprSvc.WithMediaStorage(cfg.DataDir, cfg.FFmpegBin)
		apprSvc.WithDailyReportProvider(func(rctx context.Context) (string, error) {
			rep, rerr := repSvc.BuildDailyReport(rctx, reporting.ReportTypeDailySummary, "", "")
			if rerr != nil {
				return "", rerr
			}
			saved, serr := repSvc.PersistSnapshot(rctx, rep)
			if serr == nil {
				rep = saved
			}
			return reporting.FormatTelegramSummary(rep), nil
		})
		apprSvc.WithQuotaProvider(func(qctx context.Context) (string, error) {
			return formatQuotaSummary(qctx, agyClient, budgetRepo)
		})
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			apprSvc.RunPoller(ctx)
		}()
	}

	schedRunner := scheduler.NewRunner(taskQueue, compRepo, pipeline.Handlers(), scheduler.Config{
		Workers:     cfg.MuseConcurrency,
		MaxAttempts: cfg.MaxStageAttempts,
	}, logger)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		schedRunner.Start(ctx)
	}()

	planner := scheduler.NewDailyPlanner(db.SQL(), compRepo, wfSvc, taskQueue, logger)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		planner.Start(ctx, 5*time.Minute)
	}()

	checkers := []ops.HealthChecker{agyClient, museClient}
	if tgClient != nil {
		checkers = append(checkers, tgClient)
	}
	opsCtrl := ops.NewController(db.SQL(), compRepo, checkers...)
	agentCtrl := agent.NewController(agentRepo, compRepo)
	budgetCtrl := budget.NewController(budgetRepo)
	repCtrl := reporting.NewController(repSvc)
	analyticsSvc := analytics.NewService(db.SQL(), compRepo, agentRepo, budgetRepo, agyClient)
	analyticsCtrl := analytics.NewController(analyticsSvc)

	srv := server.New(cfg.HTTPAddr, cfg.AdminToken, db, logger, compCtrl, wfCtrl, pubCtrl, opsCtrl, agentCtrl, budgetCtrl, repCtrl, analyticsCtrl)
	srv.MountAdmin(cfg.AdminToken, museCtrl)
	if apprSvc != nil {
		srv.MountPublicAPI(apprSvc)
	}
	serveErr := srv.Start(ctx)

	stop()
	bgWG.Wait()
	return serveErr
}

func buildMuse(ctx context.Context, cfg *config.Config, key []byte, logger *slog.Logger) (*muse.Controller, *muse.BrowserDriver, error) {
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

func formatQuotaSummary(ctx context.Context, agyClient *antigravity.Client, budgetRepo *budget.Repository) (string, error) {
	snap, err := agyClient.Quota(ctx)
	if err != nil {
		return "", err
	}

	vnLoc, locErr := time.LoadLocation("Asia/Ho_Chi_Minh")
	if locErr != nil {
		vnLoc = time.FixedZone("UTC+7", 7*3600)
	}

	var b strings.Builder
	b.WriteString("💰 NGÂN SÁCH & QUOTA ANTIGRAVITY\n")

	if len(snap.Groups) == 0 {
		b.WriteString("\n(Không có dữ liệu quota từ Antigravity CLI.)")
	}

	for _, g := range snap.Groups {
		fmt.Fprintf(&b, "\n🤖 %s", g.Name)
		for _, bk := range g.Buckets {
			pct := int(math.Round(bk.RemainingFraction * 100))
			winLabel := bk.Name
			switch strings.ToLower(bk.Window) {
			case "5h":
				winLabel = "Giới hạn 5 giờ"
			case "weekly":
				winLabel = "Giới hạn tuần"
			}
			resetNote := ""
			if strings.TrimSpace(bk.ResetTime) != "" {
				if ts, pErr := time.Parse(time.RFC3339, bk.ResetTime); pErr == nil {
					resetNote = fmt.Sprintf(" (làm mới %s)", ts.In(vnLoc).Format("15:04 02/01"))
				}
			}
			fmt.Fprintf(&b, "\n• %s: %d%% còn lại%s", winLabel, pct, resetNote)
		}
		b.WriteString("\n")
	}

	if budgetRepo != nil {
		nowUTC := time.Now().UTC()
		startDay := nowUTC.Format("2006-01-02") + "T00:00:00Z"
		endDay := nowUTC.Add(24*time.Hour).Format("2006-01-02") + "T00:00:00Z"
		if recs, uErr := budgetRepo.QueryUsage(ctx, startDay, endDay, ""); uErr == nil {
			var agyCalls, agyTokens, museJobs float64
			for _, rec := range recs {
				if rec.ObservedAmount == nil {
					continue
				}
				switch {
				case rec.Provider == "antigravity" && rec.UsageType == "agent_call":
					agyCalls += *rec.ObservedAmount
				case rec.Provider == "antigravity" && rec.UsageType == "total_tokens":
					agyTokens += *rec.ObservedAmount
				case rec.Provider == "muse":
					museJobs += *rec.ObservedAmount
				}
			}
			fmt.Fprintf(&b, "\n📊 Mức dùng hôm nay (UTC):\n• Antigravity: %.0f lượt gọi (%.0f tokens)\n• Muse: %.0f ảnh/video", agyCalls, agyTokens, museJobs)
		}
	}

	return strings.TrimSpace(b.String()), nil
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

func Backup(cfg *config.Config, destPath string) (ops.BackupManifest, error) {
	db, err := database.Open(cfg.DBPath)
	if err != nil {
		return ops.BackupManifest{}, err
	}
	defer func() { _ = db.Close() }()

	return ops.CreateBackup(context.Background(), db.SQL(), ops.BackupOptions{
		DBPath:        cfg.DBPath,
		DataDir:       cfg.DataDir,
		MasterKeyFile: cfg.MasterKeyFile,
		DestPath:      destPath,
	})
}

func Restore(cfg *config.Config, srcPath string, dryRun bool) (ops.RestoreResult, error) {
	return ops.RestoreBackup(srcPath, cfg.DataDir, dryRun)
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
