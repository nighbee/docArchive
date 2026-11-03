// Command docarchive is the single backend binary. The first argument selects
// the run mode: api | worker-ocr | worker-llm | scheduler | migrate | all.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"docarchive/internal/app"
	"docarchive/internal/platform/config"
	"docarchive/internal/platform/logger"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: docarchive <api|worker-ocr|worker-llm|scheduler|migrate|all>")
		os.Exit(2)
	}
	mode := app.Mode(os.Args[1])

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	log := logger.New(cfg.LogLevel, cfg.LogJSON).With("mode", mode, "version", version)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx, mode, cfg, log); err != nil {
		log.Error("exited with error", "err", err)
		os.Exit(1)
	}
}
