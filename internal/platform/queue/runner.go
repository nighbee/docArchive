package queue

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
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

// Runner dispatches jobs of the registered kinds to handlers. Per kind, one
// dispatcher claims up to "free concurrency slots" jobs per round-trip and runs
// each in its own goroutine, so at most `concurrency` jobs of a kind run at once.
//
// Idle dispatchers are woken by LISTEN/NOTIFY (see notify.go) and otherwise
// poll: every pollInterval while LISTEN is unavailable (or unverified), every
// listenFallback while it is healthy.
type Runner struct {
	pool         *pgxpool.Pool
	queue        *Queue
	log          *slog.Logger
	handlers     map[Kind]Handler
	concurrency  int
	pollInterval time.Duration

	listenEnabled  bool
	listenFallback time.Duration // slow poll while LISTEN is healthy
	listenDSN      string        // optional direct (non-PgBouncer) DSN for LISTEN
	backoffMin     time.Duration
	backoffMax     time.Duration

	hub     wakeHub
	healthy atomic.Bool

	// seams (defaults wired in NewRunner; tests replace them)
	claim    func(ctx context.Context, kind Kind, workerID string, n int) ([]Job, error)
	run      func(ctx context.Context, h Handler, job *Job)
	listenFn func(ctx context.Context, s listenSink) error
}

func NewRunner(pool *pgxpool.Pool, q *Queue, log *slog.Logger, concurrency int, poll time.Duration) *Runner {
	r := &Runner{
		pool: pool, queue: q, log: log, handlers: map[Kind]Handler{}, concurrency: concurrency, pollInterval: poll,
		listenEnabled: true, listenFallback: DefaultListenFallback,
		backoffMin: time.Second, backoffMax: 30 * time.Second,
	}
	r.claim = q.ClaimBatch
	r.run = r.process
	r.listenFn = r.listenOnce
	return r
}

// SetListen turns the LISTEN/NOTIFY wake-up on or off (default on). Off means
// pure polling every pollInterval, the pre-NOTIFY behaviour.
func (r *Runner) SetListen(enabled bool) { r.listenEnabled = enabled }

// SetListenFallback sets the slow poll interval used while LISTEN is healthy
// (default DefaultListenFallback). It is never shorter than the poll interval.
func (r *Runner) SetListenFallback(d time.Duration) {
	if d > 0 {
		r.listenFallback = d
	}
}

// SetListenDSN makes the LISTEN connection use dsn instead of the pool's. Use it
// when the pool goes through PgBouncer in transaction mode (LISTEN needs a
// session-level connection straight to PostgreSQL).
func (r *Runner) SetListenDSN(dsn string) { r.listenDSN = dsn }

// idleWait is how long an idle dispatcher sleeps before polling anyway.
func (r *Runner) idleWait() time.Duration {
	if r.healthy.Load() && r.listenFallback > r.pollInterval {
		return r.listenFallback
	}
	return r.pollInterval
}

// Handle registers the handler for a job kind. Modules call it from their transport/jobs package.
func (r *Runner) Handle(kind Kind, h Handler) { r.handlers[kind] = h }

// Run starts one dispatcher per registered kind (plus the LISTEN connection) and
// blocks until ctx is cancelled and in-flight jobs finished.
func (r *Runner) Run(ctx context.Context) error {
	if len(r.handlers) == 0 {
		r.log.Warn("worker has no job handlers registered yet; idling")
		<-ctx.Done()
		return nil
	}
	host, _ := os.Hostname()
	var wg sync.WaitGroup
	if r.listenEnabled && (r.pool != nil || r.listenDSN != "") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.listenLoop(ctx)
		}()
	}
	for kind, h := range r.handlers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.dispatch(ctx, kind, h, fmt.Sprintf("%s/%d/%s", host, os.Getpid(), kind))
		}()
	}
	r.log.Info("worker started", "kinds", len(r.handlers), "concurrency", r.concurrency,
		"listen", r.listenEnabled, "poll", r.pollInterval, "listen_fallback", r.listenFallback)
	wg.Wait()
	return nil
}

func (r *Runner) dispatch(ctx context.Context, kind Kind, h Handler, workerID string) {
	slots := max(r.concurrency, 1)
	sem := make(chan struct{}, slots)
	var running sync.WaitGroup
	defer running.Wait()

	for ctx.Err() == nil {
		// Take one slot (blocking) plus every other free slot: that is the batch size.
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		n := 1
	grab:
		for n < slots {
			select {
			case sem <- struct{}{}:
				n++
			default:
				break grab
			}
		}

		// Grab the wake channel BEFORE claiming so a notify during the claim is not lost.
		wake := r.hub.channel(kind)
		jobs, err := r.claim(ctx, kind, workerID, n)
		if err != nil && ctx.Err() == nil {
			r.log.Error("claim failed", "kind", kind, "err", err)
		}
		if len(jobs) > n { // defensive: never exceed the slots we hold
			jobs = jobs[:n]
		}
		for range n - len(jobs) {
			<-sem
		}
		for i := range jobs {
			running.Add(1)
			go func() {
				defer running.Done()
				defer func() { <-sem }()
				r.run(ctx, h, &jobs[i])
			}()
		}
		if err == nil && len(jobs) == n {
			continue // batch was full: more work is probably queued
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(r.idleWait()):
		}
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
