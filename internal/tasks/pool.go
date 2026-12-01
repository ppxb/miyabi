package tasks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"
)

var poolRetryDelay = 200 * time.Millisecond

// finishAttempts bounds completion retries so a permanent error, such as a
// missing row or an undecodable payload in the completion hook, cannot pin a
// worker forever.
const finishAttempts = 3

// PoolQueue defines the queue operations required by the worker Pool.
type PoolQueue interface {
	Recover(context.Context, []Kind) error
	Claim(context.Context, []Kind) (*Job, error)
	Finish(context.Context, int, error) error
	Fail(context.Context, int, error) error
	NextRetry(context.Context, []Kind) (time.Time, error)
}

// PoolBus defines the notification wake operations required by the worker Pool.
type PoolBus interface {
	SubscribePool(...Kind) (<-chan struct{}, func())
}

// Pool coordinates concurrent background workers executing registered task handlers.
type Pool struct {
	queue    PoolQueue
	bus      PoolBus
	registry *Registry
	kinds    []Kind
	size     int
	logger   *slog.Logger
}

// NewPool initializes a worker pool that only recovers and claims the given kinds.
func NewPool(queue PoolQueue, bus PoolBus, registry *Registry, kinds []Kind, size int, logger *slog.Logger) *Pool {
	return &Pool{
		queue:    queue,
		bus:      bus,
		registry: registry,
		kinds:    slices.Clone(kinds),
		size:     size,
		logger:   logger,
	}
}

// Run starts the worker goroutines and waits for context cancellation.
func (pool *Pool) Run(ctx context.Context) error {
	// Subscribe before recovery and claiming so an enqueue cannot be missed.
	// Each worker gets a wakeup so a coalesced batch can fill the pool without
	// claims broadcasting another event to every pool.
	pending := make([]<-chan struct{}, pool.size)
	for i := range pending {
		updates, unsubscribe := pool.bus.SubscribePool(pool.kinds...)
		pending[i] = updates
		defer unsubscribe()
	}
	if err := pool.queue.Recover(ctx, pool.kinds); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	group, ctx := errgroup.WithContext(ctx)
	for _, updates := range pending {
		group.Go(func() error { return pool.runWorker(ctx, updates) })
	}
	return group.Wait()
}

func (pool *Pool) runWorker(ctx context.Context, pending <-chan struct{}) error {
	for ctx.Err() == nil {
		job, err := pool.queue.Claim(ctx, pool.kinds)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			pool.logger.ErrorContext(ctx, "failed to claim task, retrying", "error", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(poolRetryDelay):
			}
			continue
		}
		if job == nil {
			next, err := pool.queue.NextRetry(ctx, pool.kinds)
			if err != nil {
				next = time.Now().Add(poolRetryDelay)
			}
			var timer *time.Timer
			var due <-chan time.Time
			if !next.IsZero() {
				timer = time.NewTimer(time.Until(next))
				due = timer.C
			}
			select {
			case <-ctx.Done():
			case <-pending:
			case <-due:
			}
			if timer != nil {
				timer.Stop()
			}
			continue
		}
		handler, ok := pool.registry.Get(job.Type)
		if !ok {
			// A stale or unknown task type must not stop the pool or block the
			// other queued tasks: record the failure and keep serving.
			runError := fmt.Errorf("no handler registered for task type %s", job.Type)
			pool.logger.ErrorContext(ctx, "task type has no registered handler", "task_id", job.ID, "type", string(job.Type))
			if _, keep := pool.finish(ctx, job, runError); !keep {
				return nil
			}
			continue
		}
		pool.logger.InfoContext(ctx, "task started", "task_id", job.ID, "type", string(job.Type))
		runError := handler.Handle(ctx, *job)
		if ctx.Err() != nil {
			// Keep running state for startup recovery, rather than reporting a
			// service shutdown as a failed user task.
			return nil
		}
		recorded, keep := pool.finish(ctx, job, runError)
		if !keep {
			return nil
		}
		if !recorded {
			continue
		}
		if errors.Is(runError, ErrPaused) {
			pool.logger.InfoContext(ctx, "task paused", "task_id", job.ID, "type", string(job.Type))
		} else if runError != nil {
			pool.logger.WarnContext(ctx, "task attempt failed", "task_id", job.ID, "type", string(job.Type), "error", runError)
		} else {
			pool.logger.InfoContext(ctx, "task completed", "task_id", job.ID, "type", string(job.Type))
		}
	}
	return nil
}

// finish records the job outcome, retrying transient database errors. It
// reports whether the outcome was recorded and whether the worker should keep
// running; a task whose completion keeps failing is marked failed directly.
func (pool *Pool) finish(ctx context.Context, job *Job, runError error) (recorded, keep bool) {
	var lastErr error
	for attempt := 1; ; attempt++ {
		err := pool.queue.Finish(ctx, job.ID, runError)
		if err == nil {
			return true, true
		}
		if ctx.Err() != nil {
			return false, false
		}
		lastErr = err
		if attempt >= finishAttempts {
			break
		}
		pool.logger.ErrorContext(ctx, "failed to finish task, retrying", "task_id", job.ID, "type", string(job.Type), "error", err)
		select {
		case <-ctx.Done():
			return false, false
		case <-time.After(poolRetryDelay):
		}
	}
	if errors.Is(runError, ErrPaused) {
		// A pause is not a failure: leave the task running and let startup
		// recovery requeue it once the database is available again.
		pool.logger.WarnContext(ctx, "pause could not be recorded; task will be requeued on restart", "task_id", job.ID, "type", string(job.Type), "error", lastErr)
		return false, true
	}
	pool.logger.ErrorContext(ctx, "task outcome could not be recorded, marking it failed", "task_id", job.ID, "type", string(job.Type), "run_error", runError, "finish_error", lastErr)
	cause := lastErr
	if runError != nil {
		cause = errors.Join(runError, lastErr)
	}
	if err := pool.queue.Fail(ctx, job.ID, cause); err != nil && ctx.Err() == nil {
		pool.logger.ErrorContext(ctx, "failed to mark task failed", "task_id", job.ID, "type", string(job.Type), "error", err)
	}
	return false, true
}
