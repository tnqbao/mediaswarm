package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/tnqbao/mediaswarm/internal/app"
	"github.com/tnqbao/mediaswarm/internal/config"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "mediaswarm: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := app.NewLogger(cfg.LogLevel)
	command := "serve"
	if len(args) > 0 {
		command = args[0]
	}

	switch command {
	case "serve":
		return app.Serve(cfg, logger)
	case "migrate":
		return runMigrate(args[1:], cfg, logger)
	case "doctor":
		report := app.Doctor(cfg)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	case "backup":
		return runBackup(args[1:], cfg)
	case "restore":
		return runRestore(args[1:], cfg)
	default:
		return fmt.Errorf("unknown command %q (supported: serve, migrate up, doctor, backup, restore)", command)
	}
}

func runBackup(args []string, cfg *config.Config) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: mediaswarm backup <dest.tar.gz>")
	}

	manifest, err := app.Backup(cfg, args[0])
	if err != nil {
		return err
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(manifest)
}

func runRestore(args []string, cfg *config.Config) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: mediaswarm restore <src.tar.gz> [--verify]")
	}

	dryRun := len(args) > 1 && (args[1] == "--verify" || args[1] == "--dry-run")
	res, err := app.Restore(cfg, args[0], dryRun)
	if err != nil {
		return err
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}

func runMigrate(args []string, cfg *config.Config, logger interface{ Info(string, ...any) }) error {
	if len(args) == 0 || args[0] != "up" {
		return fmt.Errorf("usage: mediaswarm migrate up")
	}

	_ = logger
	return app.MigrateUp(cfg, app.NewLogger(cfg.LogLevel))
}
