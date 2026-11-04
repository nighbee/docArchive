//go:build integration

package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/platform/queue"
	"docarchive/test/integration/support"
)

func TestQueue_EnqueueDedup(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()

	dedup := "integ-" + uuid.NewString()
	payload := map[string]string{"document_id": uuid.NewString()}
	if err := queue.Enqueue(ctx, pool, queue.KindOCR, payload, dedup); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	// Same dedup key is a no-op (ON CONFLICT DO NOTHING).
	if err := queue.Enqueue(ctx, pool, queue.KindOCR, payload, dedup); err != nil {
		t.Fatalf("Enqueue dup: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE dedup_key = $1`, dedup)
	})

	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE dedup_key = $1`, dedup).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("rows with dedup_key = %d, want 1", n)
	}
}

func TestQueue_ClaimComplete(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	q := queue.New(pool, 5)

	dedup := "integ-" + uuid.NewString()
	docID := uuid.NewString()
	if err := queue.Enqueue(ctx, pool, queue.KindExtract, map[string]string{"document_id": docID}, dedup); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE dedup_key = $1`, dedup)
	})

	job, err := q.Claim(ctx, queue.KindExtract, "worker-1")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if job == nil {
		t.Fatal("Claim returned nil, want a job")
	}
	if job.Kind != queue.KindExtract || job.Attempts != 1 {
		t.Fatalf("job = %+v, want kind extract attempts 1", job)
	}

	// Nothing left queued -> second claim returns (nil, nil).
	again, err := q.Claim(ctx, queue.KindExtract, "worker-2")
	if err != nil {
		t.Fatalf("second Claim: %v", err)
	}
	if again != nil {
		t.Fatalf("second Claim = %+v, want nil (job is running)", again)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE id = $1`, again.ID)
		})
	}

	// Complete inside a tx.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := queue.Complete(ctx, tx, job.ID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("Complete: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, job.ID).Scan(&status); err != nil {
		t.Fatalf("status: %v", err)
	}
	if status != "done" {
		t.Fatalf("status = %q, want done", status)
	}
}

func TestQueue_FailBackoffAndDead(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	q := queue.New(pool, 5)

	enqueueClaim := func(dedup string) *queue.Job {
		t.Helper()
		if err := queue.Enqueue(ctx, pool, queue.KindClassify, map[string]string{"n": dedup}, dedup); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE dedup_key = $1`, dedup)
		})
		job, err := q.Claim(ctx, queue.KindClassify, "w-fail")
		if err != nil || job == nil {
			t.Fatalf("Claim = %v,%v", job, err)
		}
		return job
	}

	t.Run("fail schedules retry in future", func(t *testing.T) {
		job := enqueueClaim("integ-" + uuid.NewString())
		before := time.Now().UTC()
		dead, err := q.Fail(ctx, job, errors.New("boom"))
		if err != nil {
			t.Fatalf("Fail: %v", err)
		}
		if dead {
			t.Fatal("first failure must not be dead (maxAttempts=5)")
		}
		var status string
		var attempts int
		var runAfter time.Time
		if err := pool.QueryRow(ctx, `SELECT status, attempts, run_after FROM jobs WHERE id = $1`, job.ID).
			Scan(&status, &attempts, &runAfter); err != nil {
			t.Fatalf("row: %v", err)
		}
		if status != "queued" {
			t.Fatalf("status = %q, want queued (retry)", status)
		}
		if attempts != job.Attempts {
			t.Fatalf("attempts = %d, want %d", attempts, job.Attempts)
		}
		if !runAfter.After(before) {
			t.Fatalf("run_after = %v, want after %v (backoff in future)", runAfter, before)
		}
	})

	t.Run("fail x5 exhausts to dead", func(t *testing.T) {
		dedup := "integ-" + uuid.NewString()
		if err := queue.Enqueue(ctx, pool, queue.KindClassify, map[string]string{"n": "dead"}, dedup); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE dedup_key = $1`, dedup)
		})
		var last *queue.Job
		for i := 0; i < 5; i++ {
			// Force due (Fail sets run_after in future).
			_, _ = pool.Exec(ctx, `UPDATE jobs SET status='queued', run_after=now() WHERE dedup_key=$1`, dedup)
			job, err := q.Claim(ctx, queue.KindClassify, "w-dead")
			if err != nil || job == nil {
				t.Fatalf("iter %d: Claim = %v,%v", i, job, err)
			}
			last = job
			dead, err := q.Fail(ctx, job, errors.New("boom"))
			if err != nil {
				t.Fatalf("iter %d: Fail: %v", i, err)
			}
			if i < 4 && dead {
				t.Fatalf("iter %d: premature dead (attempts=%d)", i, job.Attempts)
			}
			if i == 4 && !dead {
				t.Fatalf("iter 4: want dead at attempts=%d", job.Attempts)
			}
		}
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, last.ID).Scan(&status); err != nil {
			t.Fatalf("status: %v", err)
		}
		if status != "dead" {
			t.Fatalf("status = %q, want dead", status)
		}
	})
}

func TestQueue_ReclaimStuck(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	q := queue.New(pool, 5)

	dedup := "integ-" + uuid.NewString()
	if err := queue.Enqueue(ctx, pool, queue.KindPreprocess, map[string]string{"n": "stuck"}, dedup); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE dedup_key = $1`, dedup)
	})
	job, err := q.Claim(ctx, queue.KindPreprocess, "dead-worker")
	if err != nil || job == nil {
		t.Fatalf("Claim = %v,%v", job, err)
	}
	// Simulate a worker that died 10 minutes ago.
	if _, err := pool.Exec(ctx, `UPDATE jobs SET locked_at = now() - interval '10 minutes' WHERE id = $1`, job.ID); err != nil {
		t.Fatalf("age lock: %v", err)
	}

	n, err := q.ReclaimStuck(ctx, queue.KindPreprocess, time.Minute)
	if err != nil {
		t.Fatalf("ReclaimStuck: %v", err)
	}
	if n != 1 {
		t.Fatalf("reclaimed = %d, want 1", n)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, job.ID).Scan(&status); err != nil {
		t.Fatalf("status: %v", err)
	}
	if status != "queued" {
		t.Fatalf("status = %q, want queued", status)
	}
	// Fresh lock must not be reclaimed.
	n, err = q.ReclaimStuck(ctx, queue.KindPreprocess, time.Hour)
	if err != nil {
		t.Fatalf("ReclaimStuck fresh: %v", err)
	}
	if n != 0 {
		t.Fatalf("reclaimed fresh = %d, want 0", n)
	}
}
