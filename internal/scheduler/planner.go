package scheduler

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"strings"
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
	if err := p.RecoverMissingReconcileTasks(ctx, now); err != nil {
		return 0, err
	}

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

		cfg := ch.Config.WithDefaults()
		localDate, loc := resolveChannelDate(cfg.Timezone, now)
		runID, err := p.ensureDailyRun(ctx, ch.ID, localDate, ch.DailyTarget, now)
		if err != nil {
			return created, err
		}

		if err := p.recoverMissingResearchTasks(ctx, runID, now); err != nil {
			return created, err
		}

		existing, err := p.countRunWorkflows(ctx, runID)
		if err != nil {
			return created, err
		}

		for i := existing; i < ch.DailyTarget; i++ {
			var schedAt *time.Time
			if s, ok := computeScheduledSlotUTC(cfg, localDate, loc, i); ok {
				schedAt = &s
			}

			if err := p.createPlannedWorkflowTx(ctx, ch.ID, runID, schedAt, now); err != nil {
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

func resolveChannelDate(tz string, now time.Time) (string, *time.Location) {
	if strings.TrimSpace(tz) != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return now.In(loc).Format("2006-01-02"), loc
		}
	}

	return now.UTC().Format("2006-01-02"), time.UTC
}

func computeScheduledSlotUTC(cfg company.ChannelConfig, localDate string, loc *time.Location, index int) (time.Time, bool) {
	if cfg.PublishingMode != company.PublishingModeScheduled || len(cfg.PostingTimes) == 0 {
		return time.Time{}, false
	}

	slot := strings.TrimSpace(cfg.PostingTimes[index%len(cfg.PostingTimes)])
	t, err := time.ParseInLocation("2006-01-02 15:04", localDate+" "+slot, loc)
	if err != nil {
		return time.Time{}, false
	}

	return t.UTC(), true
}

func (p *DailyPlanner) createPlannedWorkflowTx(ctx context.Context, channelID, dailyRunID string, schedAt *time.Time, now time.Time) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin planned workflow tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	wfID := uuid.NewString()
	nowStr := now.UTC().Format(time.RFC3339)

	var nextAction any
	if schedAt != nil {
		nextAction = schedAt.UTC().Format(time.RFC3339)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO workflows (id, daily_run_id, channel_id, state, version, next_action_at, created_at, updated_at)
		 VALUES (?, ?, ?, 'PLANNED', 1, ?, ?, ?)`,
		wfID, dailyRunID, channelID, nextAction, nowStr, nowStr,
	)
	if err != nil {
		return fmt.Errorf("insert planned workflow: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO tasks (id, workflow_id, agent_id, type, status, priority, attempts, run_after, created_at, updated_at)
		 VALUES (?, ?, NULL, 'research', 'queued', 5, 0, ?, ?, ?)`,
		uuid.NewString(), wfID, nowStr, nowStr, nowStr,
	)
	if err != nil {
		return fmt.Errorf("enqueue planned research task: %w", err)
	}

	return tx.Commit()
}

func (p *DailyPlanner) recoverMissingResearchTasks(ctx context.Context, dailyRunID string, now time.Time) error {
	rows, err := p.db.QueryContext(
		ctx,
		`SELECT w.id FROM workflows w
		 WHERE w.daily_run_id = ? AND w.state = 'PLANNED'
		 AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.workflow_id = w.id AND t.type = 'research')`,
		dailyRunID,
	)
	if err != nil {
		return fmt.Errorf("query planned workflows missing research task: %w", err)
	}
	defer rows.Close()

	var missing []string
	for rows.Next() {
		var wfID string
		if err := rows.Scan(&wfID); err != nil {
			return fmt.Errorf("scan missing workflow id: %w", err)
		}
		missing = append(missing, wfID)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, wfID := range missing {
		if _, err := p.queue.Enqueue(ctx, wfID, nil, "research", 5, now); err != nil {
			return fmt.Errorf("recover research task for workflow %s: %w", wfID, err)
		}
	}

	return nil
}

// RecoverMissingReconcileTasks re-enqueues deduplicated reconcile tasks for any
// in-flight processing publication that lost its pending reconcile task after a crash.
func (p *DailyPlanner) RecoverMissingReconcileTasks(ctx context.Context, now time.Time) error {
	rows, err := p.db.QueryContext(
		ctx,
		`SELECT DISTINCT p.workflow_id FROM publications p
		 WHERE p.state = 'processing'
		 AND NOT EXISTS (
		   SELECT 1 FROM tasks t
		   WHERE t.workflow_id = p.workflow_id AND t.type = 'reconcile' AND t.status IN ('queued', 'running')
		 )`,
	)
	if err != nil {
		return fmt.Errorf("query processing publications missing reconcile task: %w", err)
	}
	defer rows.Close()

	var missing []string
	for rows.Next() {
		var wfID string
		if err := rows.Scan(&wfID); err != nil {
			return fmt.Errorf("scan missing reconcile workflow id: %w", err)
		}
		missing = append(missing, wfID)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, wfID := range missing {
		if _, err := p.queue.Enqueue(ctx, wfID, nil, "reconcile", 5, now); err != nil {
			return fmt.Errorf("recover reconcile task for workflow %s: %w", wfID, err)
		}
	}

	return p.recoverAbandonedPublishingIntents(ctx, now)
}

func (p *DailyPlanner) recoverAbandonedPublishingIntents(ctx context.Context, now time.Time) error {
	rows, err := p.db.QueryContext(
		ctx,
		`SELECT p.id, p.workflow_id, p.remote_ids_json FROM publications p
		 WHERE p.state = 'publishing'
		 AND NOT EXISTS (
		   SELECT 1 FROM tasks t
		   WHERE t.workflow_id = p.workflow_id AND t.type IN ('publish', 'reconcile') AND t.status IN ('queued', 'running')
		 )`,
	)
	if err != nil {
		return fmt.Errorf("query abandoned publishing intents: %w", err)
	}
	defer rows.Close()

	type abandoned struct {
		pubID     string
		wfID      string
		remoteRaw string
	}
	var list []abandoned
	for rows.Next() {
		var a abandoned
		if err := rows.Scan(&a.pubID, &a.wfID, &a.remoteRaw); err != nil {
			return fmt.Errorf("scan abandoned publishing intent: %w", err)
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	nowStr := now.UTC().Format(time.RFC3339)
	for _, a := range list {
		if strings.Contains(a.remoteRaw, `"remote_id":"`) && !strings.Contains(a.remoteRaw, `"remote_id":""`) {
			if _, err := p.queue.Enqueue(ctx, a.wfID, nil, "reconcile", 5, now); err != nil {
				return fmt.Errorf("enqueue reconcile for abandoned publishing %s: %w", a.wfID, err)
			}
			continue
		}

		tx, err := p.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin abandon mark tx: %w", err)
		}
		_, _ = tx.ExecContext(ctx, `UPDATE publications SET state = 'unknown' WHERE id = ? AND state = 'publishing'`, a.pubID)
		_, _ = tx.ExecContext(ctx, `UPDATE workflows SET state = 'PUBLISH_UNKNOWN', version = version + 1, updated_at = ? WHERE id = ? AND state = 'PUBLISHING'`, nowStr, a.wfID)
		if err := tx.Commit(); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("commit abandoned publishing unknown mark: %w", err)
		}
	}

	return nil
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
