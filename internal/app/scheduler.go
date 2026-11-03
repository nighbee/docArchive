package app

import (
	"context"
	"time"

	"docarchive/internal/platform/queue"
)

// stepTimeouts: a job locked longer than this is assumed lost and re-queued.
var stepTimeouts = map[queue.Kind]time.Duration{
	queue.KindPreprocess: 5 * time.Minute,
	queue.KindOCR:        5 * time.Minute,
	queue.KindClassify:   3 * time.Minute,
	queue.KindExtract:    3 * time.Minute,
	queue.KindLinkCase:   3 * time.Minute,
	queue.KindExport:     10 * time.Minute,
}

func runScheduler(ctx context.Context, d Deps) error {
	log := d.Log.With("mode", ModeScheduler)
	return queue.RunAsLeader(ctx, d.Pool, 30*time.Second, func(ctx context.Context) error {
		log.Info("scheduler is leader")
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			for kind, timeout := range stepTimeouts {
				if n, err := d.Queue.ReclaimStuck(ctx, kind, timeout); err != nil && ctx.Err() == nil {
					log.Error("reclaim stuck jobs", "kind", kind, "err", err)
				} else if n > 0 {
					log.Warn("re-queued stuck jobs", "kind", kind, "count", n)
				}
			}
			if _, err := d.Pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE created_at < now() - interval '24 hours'`); err != nil && ctx.Err() == nil {
				log.Error("purge idempotency keys", "err", err)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
			}
		}
	})
}
