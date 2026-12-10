package scheduler

import (
	"context"
	"database/sql"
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

	localDate := now.UTC().Format("2006-01-02")
	created := 0

	for _, ch := range channels {
		if !ch.Enabled || ch.DailyTarget < 1 {
			continue
		}

		runID, inserted, err := p.ensureDailyRun(ctx, ch.ID, localDate, ch.DailyTarget, now)
		if err != nil {
			return created, err
		}

		if !inserted {
			continue
		}

		for i := 0; i < ch.DailyTarget; i++ {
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

func (p *DailyPlanner) ensureDailyRun(ctx context.Context, channelID, localDate string, target int, now time.Time) (string, bool, error) {
	runID := uuid.NewString()
	res, err := p.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO daily_runs (id, channel_id, local_date, target, state, created_at) VALUES (?, ?, ?, ?, 'active', ?)`,
		runID, channelID, localDate, target, now.UTC().Format(time.RFC3339),
	)
	if err != nil {
		return "", false, fmt.Errorf("insert daily run: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return "", false, fmt.Errorf("daily run rows affected: %w", err)
	}

	return runID, affected > 0, nil
}
