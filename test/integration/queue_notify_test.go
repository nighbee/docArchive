//go:build integration

package integration_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/platform/queue"
	"docarchive/test/integration/support"
)

// Enqueue -> NOTIFY -> idle runner claims the job well under the (deliberately
// huge) poll interval, proving the wake-up path rather than polling.
func TestQueue_NotifyWakeLatency(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	q := queue.New(pool, 5)

	const kind = queue.KindLinkCase
	_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE kind = $1`, string(kind))

	r := queue.NewRunner(pool, q, slog.New(slog.NewTextHandler(io.Discard, nil)), 2, time.Hour)
	r.SetListenFallback(time.Hour)
	got := make(chan time.Time, 1)
	r.Handle(kind, func(ctx context.Context, job queue.Job) (queue.Commit, error) {
		select {
		case got <- time.Now():
		default:
		}
		return nil, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = r.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// Wait for LISTEN to be established and verified: with a 1h poll the first
	// job below can only be processed through NOTIFY.
	time.Sleep(1500 * time.Millisecond)

	dedup := "integ-" + uuid.NewString()
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE dedup_key = $1`, dedup) })
	start := time.Now()
	if err := queue.Enqueue(context.Background(), pool, kind, map[string]string{"n": "latency"}, dedup); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	select {
	case at := <-got:
		if d := at.Sub(start); d > 300*time.Millisecond {
			t.Fatalf("wake-up latency %v, want < 300ms", d)
		} else {
			t.Logf("wake-up latency %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("job was not picked up via NOTIFY within 5s")
	}
}

// 8 concurrent claimers draining 200 jobs with mixed batch sizes: every job is
// handed out exactly once (SKIP LOCKED), attempts == 1.
func TestQueue_ClaimBatchNoDoubleClaim(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	q := queue.New(pool, 5)

	const kind = queue.KindRegistryImport
	const total = 200
	prefix := "integ-" + uuid.NewString() + "-"
	_, _ = pool.Exec(ctx, `DELETE FROM jobs WHERE kind = $1`, string(kind))
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE dedup_key LIKE $1`, prefix+"%") })
	for i := 0; i < total; i++ {
		if err := queue.Enqueue(ctx, pool, kind, map[string]int{"i": i}, prefix+uuid.NewString()); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
	}

	var mu sync.Mutex
	seen := map[int64]int{}
	var claims atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := 1 + w%5 // batch sizes 1..5
			for {
				jobs, err := q.ClaimBatch(ctx, kind, "claimer", n)
				if err != nil {
					t.Errorf("ClaimBatch: %v", err)
					return
				}
				if len(jobs) == 0 {
					return
				}
				if len(jobs) > n {
					t.Errorf("claimed %d > n=%d", len(jobs), n)
				}
				mu.Lock()
				for _, j := range jobs {
					seen[j.ID]++
					if j.Attempts != 1 {
						t.Errorf("job %d attempts=%d, want 1", j.ID, j.Attempts)
					}
				}
				mu.Unlock()
				claims.Add(int64(len(jobs)))
			}
		}()
	}
	wg.Wait()

	if claims.Load() != total || len(seen) != total {
		t.Fatalf("claimed=%d distinct=%d, want %d", claims.Load(), len(seen), total)
	}
	for id, c := range seen {
		if c != 1 {
			t.Fatalf("job %d claimed %d times", id, c)
		}
	}
	var running int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE dedup_key LIKE $1 AND status='running'`, prefix+"%").Scan(&running); err != nil {
		t.Fatal(err)
	}
	if running != total {
		t.Fatalf("running rows = %d, want %d", running, total)
	}
}
