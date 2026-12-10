package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/tnqbao/mediaswarm/internal/company"
	"github.com/tnqbao/mediaswarm/internal/provider"
	"github.com/tnqbao/mediaswarm/internal/task"
)

type TaskHandler func(ctx context.Context, t task.Task) error

type Config struct {
	Workers      int
	PollInterval time.Duration
	LeaseTTL     time.Duration
	MaxAttempts  int
	RetryDelay   time.Duration
}

type Runner struct {
	queue     *task.Queue
	companies *company.Repository
	handlers  map[string]TaskHandler
	cfg       Config
	logger    *slog.Logger
}

func NewRunner(queue *task.Queue, companies *company.Repository, handlers map[string]TaskHandler, cfg Config, logger *slog.Logger) *Runner {
	if cfg.Workers < 1 {
		cfg.Workers = 1
	}

	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 2 * time.Second
	}

	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = 2 * time.Minute
	}

	if cfg.MaxAttempts < 1 {
		cfg.MaxAttempts = 3
	}

	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = 30 * time.Second
	}

	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &Runner{
		queue:     queue,
		companies: companies,
		handlers:  handlers,
		cfg:       cfg,
		logger:    logger,
	}
}

func (r *Runner) SchedulePublication(ctx context.Context, workflowID string, publishAt time.Time) (task.Task, error) {
	if publishAt.IsZero() {
		publishAt = time.Now().UTC()
	}

	return r.queue.Enqueue(ctx, workflowID, nil, "publish", 10, publishAt)
}

func (r *Runner) Start(ctx context.Context) {
	var wg sync.WaitGroup
	for i := 0; i < r.cfg.Workers; i++ {
		workerID := fmt.Sprintf("worker-%d", i+1)
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			r.workerLoop(ctx, id)
		}(workerID)
	}

	go r.recoveryLoop(ctx)
	r.logger.Info("persistent scheduler and workers started", "workers", r.cfg.Workers)

	<-ctx.Done()
	wg.Wait()
}

func (r *Runner) RunOnce(ctx context.Context, workerID string) (bool, error) {
	if _, err := r.queue.RecoverExpiredLeases(ctx); err != nil {
		return false, err
	}

	comp, err := r.companies.GetCompany(ctx)
	if err != nil {
		return false, err
	}

	var claimed *task.Task
	if comp.Status != "running" {
		claimed, err = r.queue.ClaimByType(ctx, workerID, r.cfg.LeaseTTL, "reconcile")
	}
	if comp.Status == "running" {
		claimed, err = r.queue.Claim(ctx, workerID, r.cfg.LeaseTTL)
	}
	if err != nil || claimed == nil {
		return false, err
	}

	handler, ok := r.handlers[claimed.Type]
	if !ok {
		_ = r.queue.Fail(ctx, claimed.ID, workerID, 1, r.cfg.RetryDelay)
		return true, fmt.Errorf("no handler registered for task type %q", claimed.Type)
	}

	execCtx, cancelExec := context.WithCancel(ctx)
	go r.heartbeatLoop(execCtx, cancelExec, claimed.ID, workerID)
	execErr := handler(execCtx, *claimed)
	cancelExec()

	if execErr != nil {
		maxAttempts := r.cfg.MaxAttempts
		if !isRetryableError(execErr) {
			maxAttempts = 1
		}
		_ = r.queue.Fail(ctx, claimed.ID, workerID, maxAttempts, r.cfg.RetryDelay)
		return true, execErr
	}

	if err := r.queue.Complete(ctx, claimed.ID, workerID); err != nil {
		return true, err
	}

	return true, nil
}

func (r *Runner) workerLoop(ctx context.Context, workerID string) {
	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := r.RunOnce(ctx, workerID); err != nil && ctx.Err() == nil {
				r.logger.Warn("worker task execution error", "worker", workerID, "error", err)
			}
		}
	}
}

func (r *Runner) recoveryLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if recovered, err := r.queue.RecoverExpiredLeases(ctx); err == nil && recovered > 0 {
				r.logger.Info("recovered expired task leases", "count", recovered)
			}
		}
	}
}

func (r *Runner) heartbeatLoop(ctx context.Context, cancel context.CancelFunc, taskID, workerID string) {
	interval := r.cfg.LeaseTTL / 2
	if interval < time.Second {
		interval = time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.queue.Heartbeat(ctx, taskID, workerID, r.cfg.LeaseTTL); errors.Is(err, task.ErrNotOwned) {
				cancel()
				return
			}
		}
	}
}

func isRetryableError(err error) bool {
	var pErr *provider.ProviderError
	if !errors.As(err, &pErr) {
		return true
	}

	switch pErr.Class {
	case provider.ErrTemporary, provider.ErrRateLimited:
		return true
	default:
		return false
	}
}
