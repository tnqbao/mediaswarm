package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/task"
	"github.com/tnqbao/mediaswarm/internal/workflow"
)

// DailyPlanner creates deduplicated daily runs and initial research tasks for enabled channels.
type DailyPlanner struct {
	db        *sql.DB
	companies *company.Repository
	workflows *workflow.Service
	queue     *task.Queue
	logger    *slog.Logger
}

func NewDailyPlanner(db *sql.DB, companies *company.Repository, workflows *workflow.Service, queue *task.Queue, logger *slog.Logger) *DailyPlanner {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &DailyPlanner{
		db:        db,
		companies: companies,
		workflows: workflows,
		queue:     queue,
		logger:    logger,
	}
}

// PlanDate ensures each enabled channel has at most one daily_run for localDate and enqueues its target workflows.
func (p *DailyPlanner) PlanDate(ctx context.Context, now time.Time) (int, error) {
	comp, err := p.companies.GetCompany(ctx)
	if err != nil {
		return 0, err
	}

	if comp.Status != "running" {
		return 0, nil
	}

	channels, err := p.companies.ListChannels(ctx)
	if err != nil {
		return 0, err
	}

	created := 0

	for _, ch := range channels {
		if !ch.Enabled || ch.DailyTarget < 1 {
			continue
		}

		localDate := p.channelLocalDate(ctx, ch.ID, now)
		runID, err := p.ensureDailyRun(ctx, ch.ID, localDate, ch.DailyTarget, now)
		if err != nil {
			return created, err
		}

		existing, err := p.countRunWorkflows(ctx, runID)
		if err != nil {
			return created, err
		}

		for i := existing; i < ch.DailyTarget; i++ {
			wf, err := p.workflows.CreateWorkflow(ctx, ch.ID, &runID)
			if err != nil {
				return created, err
			}

			if _, err := p.queue.Enqueue(ctx, wf.ID, nil, "research", 5, now); err != nil {
				return created, err
			}

			created++
		}
	}

	return created, nil
}

func (p *DailyPlanner) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := p.PlanDate(ctx, time.Now().UTC()); err != nil {
				p.logger.Warn("daily planner tick failed", "error", err)
			} else if n > 0 {
				p.logger.Info("daily planner created workflows", "count", n)
			}
		}
	}
}

func (p *DailyPlanner) channelLocalDate(ctx context.Context, channelID string, now time.Time) string {
	var schedRaw string
	_ = p.db.QueryRowContext(ctx, `SELECT schedule_config FROM channels WHERE id = ?`, channelID).Scan(&schedRaw)

	var sched struct {
		Timezone string `json:"timezone"`
	}
	_ = json.Unmarshal([]byte(schedRaw), &sched)

	if sched.Timezone != "" {
		if loc, err := time.LoadLocation(sched.Timezone); err == nil {
			return now.In(loc).Format("2006-01-02")
		}
	}

	return now.UTC().Format("2006-01-02")
}

func (p *DailyPlanner) ensureDailyRun(ctx context.Context, channelID, localDate string, target int, now time.Time) (string, error) {
	runID := uuid.NewString()
	_, err := p.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO daily_runs (id, channel_id, local_date, target, state, created_at) VALUES (?, ?, ?, ?, 'active', ?)`,
		runID, channelID, localDate, target, now.UTC().Format(time.RFC3339),
	)
	if err != nil {
		return "", fmt.Errorf("insert daily run: %w", err)
	}

	var storedID string
	if err := p.db.QueryRowContext(ctx, `SELECT id FROM daily_runs WHERE channel_id = ? AND local_date = ?`, channelID, localDate).Scan(&storedID); err != nil {
		return "", fmt.Errorf("lookup daily run: %w", err)
	}

	return storedID, nil
}

func (p *DailyPlanner) countRunWorkflows(ctx context.Context, dailyRunID string) (int, error) {
	var count int
	if err := p.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM workflows WHERE daily_run_id = ?`, dailyRunID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count daily run workflows: %w", err)
	}

	return count, nil
}
