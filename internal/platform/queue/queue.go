// Package queue is the PostgreSQL job queue (SELECT ... FOR UPDATE SKIP LOCKED)
// that drives the processing pipeline. See the "Обработка задач" section of the spec.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/platform/postgres"
)

// NotifyChannel is the LISTEN/NOTIFY channel Enqueue signals on; the payload is
// the job kind (an empty payload is the runner's own LISTEN health probe).
const NotifyChannel = "jobs"

type Kind string

const (
	KindPreprocess     Kind = "preprocess"
	KindOCR            Kind = "ocr"
	KindClassify       Kind = "classify"
	KindExtract        Kind = "extract"
	KindLinkCase       Kind = "link_case"
	KindExport         Kind = "export"
	KindRegistryImport Kind = "registry_import"
)

type Job struct {
	ID       int64
	Kind     Kind
	Payload  json.RawMessage
	Attempts int
}

type Queue struct {
	pool        *pgxpool.Pool
	maxAttempts int
}

func New(pool *pgxpool.Pool, maxAttempts int) *Queue {
	return &Queue{pool: pool, maxAttempts: maxAttempts}
}

// Enqueue adds a job. A repeated dedupKey (kind:document_id:schema_version) is a
// no-op, which keeps the pipeline idempotent. Pass a pgx.Tx to enqueue atomically
// with the writes of the step that produced it. On success it reports
// docarchive_jobs_queued_total{kind} (see httpserver metrics).
//
// The insert and a pg_notify(NotifyChannel, kind) are ONE statement, so the
// wake-up is delivered on commit of the caller's transaction (never before the
// row is visible) and only when a row was actually inserted (a dedup no-op
// notifies nobody). Workers that cannot LISTEN simply fall back to polling.
func Enqueue(ctx context.Context, q postgres.Querier, kind Kind, payload any, dedupKey string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("queue: marshal payload: %w", err)
	}
	tag, err := q.Exec(ctx, `
		WITH ins AS (
			INSERT INTO jobs (kind, payload, dedup_key) VALUES ($1, $2, NULLIF($3, ''))
			ON CONFLICT (dedup_key) DO NOTHING
			RETURNING kind
		)
		SELECT pg_notify('`+NotifyChannel+`', kind) FROM ins`, kind, body, dedupKey)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		observeEnqueue(string(kind))
	}
	return nil
}

// Claim locks the next due job of the given kind for workerID. It returns
// (nil, nil) when nothing is queued.
func (q *Queue) Claim(ctx context.Context, kind Kind, workerID string) (*Job, error) {
	j := Job{Kind: kind}
	err := q.pool.QueryRow(ctx, `
		UPDATE jobs SET status = 'running', locked_by = $1, locked_at = now(), attempts = attempts + 1
		WHERE id = (
			SELECT id FROM jobs
			WHERE kind = $2 AND status = 'queued' AND run_after <= now()
			ORDER BY priority DESC, run_after
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING id, payload, attempts`, workerID, kind).Scan(&j.ID, &j.Payload, &j.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	observeClaim(string(kind))
	return &j, nil
}

// ClaimBatch locks up to n due jobs of the given kind for workerID in a single
// round-trip (UPDATE ... WHERE id IN (SELECT ... FOR UPDATE SKIP LOCKED LIMIT n)),
// returned in priority order. SKIP LOCKED guarantees concurrent claimers never
// receive the same job. n <= 0 claims nothing.
func (q *Queue) ClaimBatch(ctx context.Context, kind Kind, workerID string, n int) ([]Job, error) {
	if n <= 0 {
		return nil, nil
	}
	rows, err := q.pool.Query(ctx, `
		UPDATE jobs SET status = 'running', locked_by = $1, locked_at = now(), attempts = attempts + 1
		WHERE id IN (
			SELECT id FROM jobs
			WHERE kind = $2 AND status = 'queued' AND run_after <= now()
			ORDER BY priority DESC, run_after
			FOR UPDATE SKIP LOCKED
			LIMIT $3
		)
		RETURNING id, payload, attempts, priority, run_after`, workerID, kind, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type claimed struct {
		job      Job
		priority int16
		runAfter time.Time
	}
	var got []claimed
	for rows.Next() {
		c := claimed{job: Job{Kind: kind}}
		if err := rows.Scan(&c.job.ID, &c.job.Payload, &c.job.Attempts, &c.priority, &c.runAfter); err != nil {
			return nil, err
		}
		got = append(got, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// RETURNING order is unspecified: restore the queue's priority order.
	sort.SliceStable(got, func(i, j int) bool {
		if got[i].priority != got[j].priority {
			return got[i].priority > got[j].priority
		}
		return got[i].runAfter.Before(got[j].runAfter)
	})
	jobs := make([]Job, len(got))
	for i, c := range got {
		jobs[i] = c.job
		observeClaim(string(kind))
	}
	return jobs, nil
}

// Complete marks the job done inside tx, so the step's results, the next
// step's job and the completion commit together.
func Complete(ctx context.Context, tx postgres.Querier, jobID int64) error {
	_, err := tx.Exec(ctx, `UPDATE jobs SET status = 'done', locked_by = NULL, finished_at = now() WHERE id = $1`, jobID)
	return err
}

// Fail schedules a retry with exponential backoff (2^attempts * 30s) or, after
// maxAttempts, moves the job to 'dead'. It reports whether the job is dead.
func (q *Queue) Fail(ctx context.Context, job *Job, cause error) (dead bool, err error) {
	dead = job.Attempts >= q.maxAttempts
	status := "queued"
	if dead {
		status = "dead"
	}
	backoff := time.Duration(1<<min(job.Attempts, 10)) * 30 * time.Second
	_, err = q.pool.Exec(ctx, `
		UPDATE jobs SET status = $2, locked_by = NULL, locked_at = NULL,
		       run_after = now() + make_interval(secs => $3), last_error = $4
		WHERE id = $1`, job.ID, status, backoff.Seconds(), cause.Error())
	return dead, err
}

// ReclaimStuck returns jobs whose worker died (locked longer than timeout) to the queue.
func (q *Queue) ReclaimStuck(ctx context.Context, kind Kind, timeout time.Duration) (int64, error) {
	tag, err := q.pool.Exec(ctx, `
		UPDATE jobs SET status = 'queued', locked_by = NULL, locked_at = NULL
		WHERE kind = $1 AND status = 'running' AND locked_at < now() - make_interval(secs => $2)`, kind, timeout.Seconds())
	return tag.RowsAffected(), err
}
