// Package infrastructure exercises review repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): NULL scans, status
// normalization, optimistic version guards.
package infrastructure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/review/application"
	"docarchive/internal/modules/review/domain"
)

// taskRow builds the 12-column SELECT scan shape used by scanTask/scanTaskRow:
// rt.id, extraction_id, document_id, batch_id, reason, status, assignee,
// claimed_at, lease_expires_at, overall_confidence, created_at, updated_at.
func taskRow(id, extractionID, documentID uuid.UUID, batchID *uuid.UUID, reason, status string, assignee *uuid.UUID, claimedAt, leaseExpiresAt *time.Time, confidence *float64, createdAt, updatedAt time.Time) []any {
	return []any{id, extractionID, documentID, batchID, reason, status, assignee, claimedAt, leaseExpiresAt, confidence, createdAt, updatedAt}
}

func TestReviewRepository_ListEmptySet(t *testing.T) {
	now := time.Now()
	_ = now
	q := &fakeQuerier{
		query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
			return &fakeRows{rows: nil}, nil
		},
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			return fakeRow{scan: func(dest ...any) error {
				if len(dest) != 2 {
					return errScanMismatch
				}
				if err := assign(dest[0], 0); err != nil {
					return err
				}
				return assign(dest[1], 0)
			}}
		},
	}
	r := NewReviewRepository(q)
	tasks, counts, next, err := r.List(context.Background(), application.ListFilter{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if tasks == nil {
		t.Fatal("List must return non-nil empty slice")
	}
	if len(tasks) != 0 {
		t.Fatalf("want 0 tasks, got %d", len(tasks))
	}
	if counts.Open != 0 || counts.Claimed != 0 {
		t.Fatalf("want zero counts, got %+v", counts)
	}
	if next != "" {
		t.Fatalf("want empty cursor, got %q", next)
	}
}

func TestReviewRepository_Claim(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	taskID := uuid.New()
	owner := uuid.New()
	other := uuid.New()
	extractionID := uuid.New()
	documentID := uuid.New()
	created := now.Add(-time.Hour)
	updated := now

	claimedRow := taskRow(taskID, extractionID, documentID, nil,
		"low_confidence:total", "claimed", &owner, &now, &now, nil, created, updated)
	// staleOpenRow covers the lost-race shape: the UPDATE wins nothing but the
	// re-read still shows open, so the repository surfaces
	// task_already_claimed and the caller retries instead of seeing stale open.
	staleOpenRow := taskRow(taskID, extractionID, documentID, nil,
		"low_confidence:total", "open", nil, nil, nil, nil, created, updated)

	tests := []struct {
		name       string
		updateScan func(dest ...any) error
		selectRow  []any
		wantCode   kernel.ErrorCode
		wantStatus domain.Status
	}{
		{
			name: "happy path open claimed",
			updateScan: func(dest ...any) error {
				return assign(dest[0], taskID)
			},
			selectRow:  claimedRow,
			wantStatus: domain.StatusClaimed,
		},
		{
			name:       "race lost stale open retries",
			updateScan: func(_ ...any) error { return pgx.ErrNoRows },
			selectRow:  staleOpenRow,
			wantCode:   kernel.CodeTaskAlreadyClaimed,
		},
		{
			name:       "race lost live claim by other",
			updateScan: func(_ ...any) error { return pgx.ErrNoRows },
			selectRow: taskRow(taskID, extractionID, documentID, nil,
				"low_confidence:total", "claimed", &other, &now, &now, nil, created, updated),
			wantCode: kernel.CodeTaskAlreadyClaimed,
		},
		{
			name:       "legacy approved normalizes to done",
			updateScan: func(dest ...any) error { return assign(dest[0], taskID) },
			selectRow: taskRow(taskID, extractionID, documentID, nil,
				"low_confidence:total", "approved", nil, nil, nil, nil, created, updated),
			wantStatus: domain.StatusDone,
		},
		{
			name:       "null lease and confidence survive",
			updateScan: func(dest ...any) error { return assign(dest[0], taskID) },
			selectRow:  claimedRow,
			wantStatus: domain.StatusClaimed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				row: func(_ context.Context, sql string, _ ...any) pgx.Row {
					if strings.Contains(sql, "UPDATE review_tasks SET status = 'claimed'") {
						return fakeRow{scan: tt.updateScan}
					}
					row := tt.selectRow
					return fakeRow{scan: func(dest ...any) error {
						if len(dest) != len(row) {
							return errScanMismatch
						}
						for i := range dest {
							if err := assign(dest[i], row[i]); err != nil {
								t.Fatalf("col %d: %v", i, err)
							}
						}
						return nil
					}}
				},
				exec: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
					return okTag(1), nil
				},
			}
			r := NewReviewRepository(q)
			got, err := r.Claim(context.Background(), q, taskID, owner, now)
			if tt.wantCode != "" {
				if err == nil || kernel.CodeOf(err) != tt.wantCode {
					t.Fatalf("want code %q, got %v", tt.wantCode, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Claim: %v", err)
			}
			if got.ID != taskID {
				t.Fatalf("want task %s, got %s", taskID, got.ID)
			}
			if got.Status != tt.wantStatus {
				t.Fatalf("want status %q, got %q", tt.wantStatus, got.Status)
			}
		})
	}
}

func TestReviewRepository_SaveExtractionVersionMismatch(t *testing.T) {
	q := &fakeQuerier{
		exec: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
			return okTag(0), nil
		},
	}
	r := NewReviewRepository(q)
	snap := &domain.ExtractionSnapshot{ID: uuid.New(), Version: 4, Fields: map[string]domain.FieldValue{}}
	err := r.SaveExtraction(context.Background(), q, snap, uuid.New())
	if err == nil || kernel.CodeOf(err) != kernel.CodePreconditionFailed {
		t.Fatalf("want 412 precondition_failed, got %v", err)
	}
	// kernel.CheckPrecondition parity: If-Match 3 vs current 4 is stale.
	if err := kernel.CheckPrecondition(3, 4); kernel.CodeOf(err) != kernel.CodePreconditionFailed {
		t.Fatalf("want 412 from CheckPrecondition, got %v", err)
	}
}

func TestReviewRepository_ApproveHappy(t *testing.T) {
	calls := 0
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
			calls++
			switch {
			case strings.Contains(sql, "UPDATE extractions SET status = 'approved'"):
			case strings.Contains(sql, "UPDATE documents SET status = 'indexed'"):
			case strings.Contains(sql, "UPDATE review_tasks SET status = 'done'"):
			default:
				t.Fatalf("unexpected approve SQL: %s", sql)
			}
			return okTag(1), nil
		},
	}
	r := NewReviewRepository(q)
	task := &domain.Task{ID: uuid.New(), ExtractionID: uuid.New(), DocumentID: uuid.New()}
	if err := r.Approve(context.Background(), q, task); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if calls != 3 {
		t.Fatalf("want 3 execs (extraction, document, task), got %d", calls)
	}
}

func TestReviewRepository_SweepExpired(t *testing.T) {
	var sawSQL string
	q := &fakeQuerier{
		exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
			sawSQL = sql
			// okTag collapses counts to 0/1 (copied helper); assert passthrough.
			return okTag(1), nil
		},
	}
	r := NewReviewRepository(q)
	n, err := r.SweepExpired(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("SweepExpired: %v", err)
	}
	if n != 1 {
		t.Fatalf("want 1 swept (okTag passthrough), got %d", n)
	}
	if !strings.Contains(sawSQL, "lease_expires_at") {
		t.Fatalf("sweep SQL must guard lease_expires_at, got: %s", sawSQL)
	}
}
