package queue

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/platform/postgres"
)

// Commit persists a step's results. It runs in the same transaction that marks
// the job done, and is where the handler enqueues the next pipeline step.
// The tx is the postgres.Tx port so handlers never import the driver.
type Commit func(ctx context.Context, tx postgres.Tx) error

// Handler does the slow work (OCR, LLM call) outside any transaction and
// returns a Commit for the fast, transactional part. A nil Commit is allowed.
type Handler func(ctx context.Context, job Job) (Commit, error)

// Runner polls jobs of the registered kinds and dispatches them to handlers.
type Runner struct {
	pool         *pgxpool.Pool
	queue        *Queue
	log          *slog.Logger
	handlers     map[Kind]Handler
	concurrency  int
	pollInterval time.Duration
}

func NewRunner(pool *pgxpool.Pool, q *Queue, log *slog.Logger, concurrency int, poll time.Duration) *Runner {
	return &Runner{pool: pool, queue: q, log: log, handlers: map[Kind]Handler{}, concurrency: concurrency, pollInterval: poll}
}

// Handle registers the handler for a job kind. Modules call it from their transport/jobs package.
func (r *Runner) Handle(kind Kind, h Handler) { r.handlers[kind] = h }

// Run starts `concurrency` loops per registered kind and blocks until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	if len(r.handlers) == 0 {
		r.log.Warn("worker has no job handlers registered yet; idling")
		<-ctx.Done()
		return nil
	}
	host, _ := os.Hostname()
	var wg sync.WaitGroup
	for kind, h := range r.handlers {
		for i := range r.concurrency {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.loop(ctx, kind, h, fmt.Sprintf("%s/%d/%s/%d", host, os.Getpid(), kind, i))
			}()
		}
	}
	r.log.Info("worker started", "kinds", len(r.handlers), "concurrency", r.concurrency)
	wg.Wait()
	return nil
}

func (r *Runner) loop(ctx context.Context, kind Kind, h Handler, workerID string) {
	for ctx.Err() == nil {
		job, err := r.queue.Claim(ctx, kind, workerID)
		if err != nil && ctx.Err() == nil {
			r.log.Error("claim failed", "kind", kind, "err", err)
		}
		if job == nil {
			select {
			case <-ctx.Done():
			case <-time.After(r.pollInterval):
			}
			continue
		}
		r.process(ctx, h, job)
	}
}

func (r *Runner) process(ctx context.Context, h Handler, job *Job) {
	log := r.log.With("job_id", job.ID, "kind", job.Kind, "attempt", job.Attempts)
	start := time.Now()

	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("panic: %v", p)
			}
		}()
		commit, err := h(ctx, *job)
		if err != nil {
			return err
		}
		return postgres.WithTx(ctx, postgres.BeginPool(r.pool), func(tx postgres.Tx) error {
			if commit != nil {
				if err := commit(ctx, tx); err != nil {
					return err
				}
			}
			return Complete(ctx, tx, job.ID)
		})
	}()
	if err == nil {
		log.Debug("job done", "duration", time.Since(start))
		return
	}

	// Use a fresh context: the job must be released even during shutdown.
	failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	dead, ferr := r.queue.Fail(failCtx, job, err)
	if ferr != nil {
		log.Error("could not record job failure", "err", ferr)
	}
	log.Warn("job failed", "err", err, "dead", dead)
}
