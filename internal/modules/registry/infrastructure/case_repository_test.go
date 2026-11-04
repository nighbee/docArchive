// Package infrastructure exercises registry repository SQL mapping with the
// in-memory fake postgres.Querier (no Docker): NULL scans for nullable
// columns, outcome passthrough, insert-vs-merge branching.
package infrastructure

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/application"
)

// caseListRow builds the 12-column List scan shape:
// id, case_number, applicant, counterparty, contract_no, contract_date,
// contract_subject, circumstance, outcome, decision_basis, filed_at, updated_at.
func caseListRow(id uuid.UUID, caseNumber sql.NullString, applicantRaw, counterpartyRaw []byte, contractNo *string, contractDate *time.Time, subject, circumstance, outcome, basis *string, filedAt *time.Time, updatedAt time.Time) []any {
	return []any{id, caseNumber, applicantRaw, counterpartyRaw, contractNo, contractDate, subject, circumstance, outcome, basis, filedAt, updatedAt}
}

// caseGetRow builds the 11-column Get scan shape:
// id, case_number, applicant, counterparty, contract_no, contract_date,
// contract_subject, circumstance, outcome, filed_at, updated_at.
func caseGetRow(id uuid.UUID, caseNumber sql.NullString, applicantRaw, counterpartyRaw []byte, contractNo *string, contractDate *time.Time, subject, circumstance, outcome *string, filedAt *time.Time, updatedAt time.Time) []any {
	return []any{id, caseNumber, applicantRaw, counterpartyRaw, contractNo, contractDate, subject, circumstance, outcome, filedAt, updatedAt}
}

func scanCaseGetShape(want int) func(dest ...any) error {
	return func(dest ...any) error {
		if len(dest) != want {
			return errScanMismatch
		}
		return nil
	}
}

func TestCaseRepository_GetNullCaseNumber(t *testing.T) {
	id, now := uuid.New(), time.Now().Truncate(time.Millisecond)
	applicant := []byte(`{"name":"Acme","bin":"123"}`)
	counterparty := []byte(`{"name":"Beta"}`)
	row := caseGetRow(id, sql.NullString{String: "", Valid: false}, applicant, counterparty,
		nil, nil, nil, nil, nil, nil, now)
	q := &fakeQuerier{
		row: func(_ context.Context, sql string, _ ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM cases WHERE id"):
				r := row
				return fakeRow{scan: func(dest ...any) error {
					if len(dest) != len(r) {
						return errScanMismatch
					}
					for i := range dest {
						if err := assign(dest[i], r[i]); err != nil {
							t.Fatalf("col %d: %v", i, err)
						}
					}
					return nil
				}}
			default:
				// provenance + linkedDocuments sub-queries: empty sets.
				return fakeRow{scan: func(dest ...any) error { return pgx.ErrNoRows }}
			}
		},
		query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
			return &fakeRows{rows: nil}, nil
		},
	}
	r := NewCaseRepository(q)
	got, err := r.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != id {
		t.Fatalf("want id %s, got %s", id, got.ID)
	}
	if got.CaseNumber != "" {
		t.Fatalf("NULL case_number must map to empty string, got %q", got.CaseNumber)
	}
	if got.Applicant == nil || got.Applicant.Name != "Acme" {
		t.Fatalf("applicant not decoded: %+v", got.Applicant)
	}
	if got.Counterparty == nil || got.Counterparty.Name != "Beta" {
		t.Fatalf("counterparty not decoded: %+v", got.Counterparty)
	}
	if got.Outcome != "" {
		t.Fatalf("NULL outcome must map to empty string, got %q", got.Outcome)
	}
}

func TestCaseRepository_ListNullOutcome(t *testing.T) {
	id, batch := uuid.New(), uuid.New()
	now := time.Now().Truncate(time.Millisecond)
	filed := now.Add(-24 * time.Hour)
	contractNo := "C-1"
	row := caseListRow(id, sql.NullString{String: "K-1", Valid: true},
		[]byte(`{"name":"Acme"}`), []byte(`{"name":"Beta"}`),
		&contractNo, &filed, nil, nil, nil, nil, nil, now)
	_ = batch
	q := &fakeQuerier{
		query: func(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
			return &fakeRows{rows: [][]any{row}}, nil
		},
	}
	r := NewCaseRepository(q)
	out, next, err := r.List(context.Background(), application.CaseFilter{Limit: 50})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("want 1 case, got %d", len(out))
	}
	if out[0].Outcome != "" {
		t.Fatalf("NULL outcome must map to empty string, got %q", out[0].Outcome)
	}
	if out[0].CaseNumber != "K-1" {
		t.Fatalf("case_number = %q, want K-1", out[0].CaseNumber)
	}
	if out[0].Contract.Number != "C-1" {
		t.Fatalf("contract number = %q, want C-1", out[0].Contract.Number)
	}
	if next != "" {
		t.Fatalf("single row under limit must have no cursor, got %q", next)
	}
}

func TestCaseRepository_CreateReturnsID(t *testing.T) {
	id := uuid.New()
	q := &fakeQuerier{
		row: func(_ context.Context, _ string, _ ...any) pgx.Row {
			return fakeRow{scan: func(dest ...any) error {
				return assign(dest[0], id)
			}}
		},
	}
	r := NewCaseRepository(q)
	got, err := r.Create(context.Background(), q, application.CaseRow{CaseNumber: "K-9"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got != id {
		t.Fatalf("want id %s, got %s", id, got)
	}
}

func TestCaseRepository_RefreshAfterExtraction(t *testing.T) {
	docID := uuid.New()
	caseID := uuid.New()
	now := time.Now().Truncate(time.Millisecond)
	_ = now
	fields := []byte(`{"outcome":{"value":"recognized"},"contract_no":{"value":"C-7"}}`)
	var sawUpdate bool
	call := 0
	q := &fakeQuerier{
		row: func(_ context.Context, sql string, _ ...any) pgx.Row {
			call++
			switch {
			case strings.Contains(sql, "FROM extractions WHERE id"):
				return fakeRow{scan: func(dest ...any) error {
					if err := assign(dest[0], docID); err != nil {
						return err
					}
					return assign(dest[1], fields)
				}}
			case strings.Contains(sql, "SELECT case_id FROM documents"):
				return fakeRow{scan: func(dest ...any) error {
					return assign(dest[0], &caseID)
				}}
			default:
				return fakeRow{scan: func(_ ...any) error { return pgx.ErrNoRows }}
			}
		},
		exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
			if strings.Contains(sql, "UPDATE cases SET") {
				sawUpdate = true
			}
			return okTag(1), nil
		},
	}
	r := NewCaseRepository(q)
	got, err := r.RefreshAfterExtraction(context.Background(), q, uuid.New())
	if err != nil {
		t.Fatalf("RefreshAfterExtraction: %v", err)
	}
	if got == nil || *got != caseID {
		t.Fatalf("want case %s, got %v", caseID, got)
	}
	if !sawUpdate {
		t.Fatal("RefreshAfterExtraction must run the denormalized UPDATE")
	}
	_ = kernel.ErrNotFound
}

func TestCaseRepository_UpsertRegistryRow(t *testing.T) {
	tests := []struct {
		name       string
		selectScan func(dest ...any) error
		wantInsert bool
		wantMerge  bool
	}{
		{
			name:       "insert path on ErrNoRows",
			selectScan: func(_ ...any) error { return pgx.ErrNoRows },
			wantInsert: true,
		},
		{
			name: "merge path on existing id",
			selectScan: func(dest ...any) error {
				return assign(dest[0], uuid.New())
			},
			wantMerge: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sawInsert, sawMerge bool
			q := &fakeQuerier{
				row: func(_ context.Context, _ string, _ ...any) pgx.Row {
					return fakeRow{scan: tt.selectScan}
				},
				exec: func(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
					switch {
					case strings.Contains(sql, "INSERT INTO cases (case_number"):
						sawInsert = true
					case strings.Contains(sql, "UPDATE cases SET"):
						sawMerge = true
					}
					return okTag(1), nil
				},
			}
			r := NewCaseRepository(q)
			if err := r.UpsertRegistryRow(context.Background(), q, "K-1", "Acme", "", "2024-01-02", "Beta"); err != nil {
				t.Fatalf("UpsertRegistryRow: %v", err)
			}
			if sawInsert != tt.wantInsert {
				t.Fatalf("insert = %v, want %v", sawInsert, tt.wantInsert)
			}
			if sawMerge != tt.wantMerge {
				t.Fatalf("merge = %v, want %v", sawMerge, tt.wantMerge)
			}
		})
	}
}
