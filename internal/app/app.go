// Package app is the composition root: it builds platform dependencies, wires
// the modules and runs the process in one of its modes. Nothing else in the
// codebase constructs concrete adapters.
package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/platform/config"
	"docarchive/internal/platform/httpserver"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
	"docarchive/internal/platform/storage"
)

// Mode is how the single binary runs; each mode scales as a separate process.
type Mode string

const (
	ModeAPI       Mode = "api"
	ModeWorkerOCR Mode = "worker-ocr"
	ModeWorkerLLM Mode = "worker-llm"
	ModeScheduler Mode = "scheduler"
	ModeMigrate   Mode = "migrate"
	ModeAll       Mode = "all" // dev only: every mode in one process
)

// Deps are the shared platform dependencies handed to modules.
type Deps struct {
	Cfg     config.Config
	Log     *slog.Logger
	Pool    *pgxpool.Pool
	Storage *storage.Client
	Queue   *queue.Queue
}

func Run(ctx context.Context, mode Mode, cfg config.Config, log *slog.Logger) error {
	pool, err := postgres.Connect(ctx, cfg.Postgres.URL, cfg.Postgres.MaxConns)
	if err != nil {
		return err
	}
	defer pool.Close()

	if mode == ModeMigrate || cfg.Postgres.MigrateOnStart && (mode == ModeAPI || mode == ModeAll) {
		if err := postgres.Migrate(ctx, pool); err != nil {
			return err
		}
		log.Info("migrations applied")
		if mode == ModeMigrate {
			return nil
		}
	}

	st, err := storage.New(cfg.S3)
	if err != nil {
		return err
	}
	d := Deps{Cfg: cfg, Log: log, Pool: pool, Storage: st, Queue: queue.New(pool, cfg.Worker.MaxAttempts)}

	// Queue metrics were never reported before: nothing installed the hooks.
	queue.SetHooks(queue.Hooks{
		Enqueued:  httpserver.ObserveEnqueue,
		Claimed:   httpserver.ObserveClaim,
		JobDone:   httpserver.ObserveJobDone,
		JobDead:   httpserver.ObserveJobDead,
		Reclaimed: httpserver.ObserveReclaimed,
	})

	switch mode {
	case ModeAPI:
		return runAPI(ctx, d)
	case ModeWorkerOCR, ModeWorkerLLM, ModeScheduler:
		// These modes have no HTTP API; expose /metrics for Prometheus.
		go func() {
			if err := httpserver.ServeMetrics(ctx, cfg.HTTP.Addr); err != nil {
				log.Error("metrics server stopped", "err", err)
			}
		}()
		if mode == ModeScheduler {
			return runScheduler(ctx, d)
		}
		return runWorker(ctx, d, mode)
	case ModeAll:
		return runAll(ctx, d)
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
}

func runAll(ctx context.Context, d Deps) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 4)
	go func() { errc <- runAPI(ctx, d) }()
	go func() { errc <- runWorker(ctx, d, ModeWorkerOCR) }()
	go func() { errc <- runWorker(ctx, d, ModeWorkerLLM) }()
	go func() { errc <- runScheduler(ctx, d) }()
	err := <-errc
	cancel()
	return err
}
