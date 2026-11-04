// Package application tests the registry cases/search/stats use cases with
// in-memory fakes (no Docker, no pgxpool). TxBeginner is satisfied by a stub
// returning an embedded postgres.Tx; only Commit/Rollback run.
package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
)

// --- fakes (usecase-layer ports, in-memory) ---

type casesFakeRepo struct {
	listOut   []domain.Case
	listNext  string
	listErr   error
	gotFilter CaseFilter
	listCalls int

	getOut *domain.Case
	getErr error
	getAsk uuid.UUID

	patchOut *domain.Case
	patchErr error
	patchAsk PatchCaseInput
	gotTx    DB

	requiredOut []string
}

func (f *casesFakeRepo) List(_ context.Context, flt CaseFilter) ([]domain.Case, string, error) {
	f.listCalls++
	f.gotFilter = flt
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	return append([]domain.Case(nil), f.listOut...), f.listNext, nil
}

func (f *casesFakeRepo) Get(_ context.Context, id uuid.UUID) (*domain.Case, error) {
	f.getAsk = id
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.getOut, nil
}

func (f *casesFakeRepo) Patch(_ context.Context, tx DB, id uuid.UUID, _ int, fields map[string]any, actorID uuid.UUID) (*domain.Case, error) {
	f.gotTx = tx
	f.patchAsk = PatchCaseInput{CaseID: id, Fields: fields, ActorID: actorID}
	if f.patchErr != nil {
		return nil, f.patchErr
	}
	return f.patchOut, nil
}

func (f *casesFakeRepo) RequiredFields(context.Context) ([]string, error) {
	return append([]string(nil), f.requiredOut...), nil
}

func (f *casesFakeRepo) RefreshAfterExtraction(_ context.Context, _ DB, _ uuid.UUID) (*uuid.UUID, error) {
	return nil, nil
}

// casesFakeTx satisfies postgres.Tx via embedding; Patch only needs Commit/Rollback.
type casesFakeTx struct {
	postgres.Tx
	commitErr error
	committed int
}

func (f *casesFakeTx) Commit(context.Context) error {
	f.committed++
	return f.commitErr
}

func (f *casesFakeTx) Rollback(context.Context) error { return nil }

type casesFakePool struct {
	tx       *casesFakeTx
	beginErr error
	calls    int
}

func (f *casesFakePool) Begin(context.Context) (postgres.Tx, error) {
	f.calls++
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return f.tx, nil
}

func newCaseHarness(repo *casesFakeRepo) (*CaseService, *casesFakePool) {
	pool := &casesFakePool{tx: &casesFakeTx{}}
	return NewCaseService(repo, pool, nil), pool
}

type casesFakeSearch struct {
	hits     []Hit
	total    int
	err      error
	gotQ     string
	gotScope domain.SearchScope
	gotLimit int
}

func (f *casesFakeSearch) Search(_ context.Context, scope domain.SearchScope, q string, limit int) ([]Hit, int, error) {
	f.gotQ, f.gotScope, f.gotLimit = q, scope, limit
	if f.err != nil {
		return nil, 0, f.err
	}
	return append([]Hit(nil), f.hits...), f.total, nil
}

type casesFakeStats struct {
	sum      StatsSummary
	pipeline map[string]int
	sumErr   error
	pipeErr  error
	sumCalls int
	gotGroup string
}

func (f *casesFakeStats) Summary(_ context.Context, _, _ *time.Time, groupBy string) (StatsSummary, error) {
	f.sumCalls++
	f.gotGroup = groupBy
	if f.sumErr != nil {
		return StatsSummary{}, f.sumErr
	}
	return f.sum, nil
}

func (f *casesFakeStats) Pipeline(context.Context) (map[string]int, error) {
	if f.pipeErr != nil {
		return nil, f.pipeErr
	}
	return f.pipeline, nil
}

// --- List ---

func TestCaseListValidation(t *testing.T) {
	ctx := context.Background()
	from := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		filter CaseFilter
		code   kernel.ErrorCode
		status int
	}{
		{name: "bad outcome 400", filter: CaseFilter{Outcome: "maybe"}, code: kernel.CodeBadRequest, status: 400},
		{name: "bad sort 400", filter: CaseFilter{Sort: "random"}, code: kernel.CodeBadRequest, status: 400},
		{name: "filed_from after filed_to 400", filter: CaseFilter{FiledFrom: &from, FiledTo: &to}, code: kernel.CodeBadRequest, status: 400},
		{name: "bad applicant BIN 422", filter: CaseFilter{ApplicantBIN: "123"}, code: kernel.CodeValidationFailed, status: 422},
		{name: "bad counterparty BIN 422", filter: CaseFilter{CounterpartyBIN: "abc"}, code: kernel.CodeValidationFailed, status: 422},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &casesFakeRepo{}
			svc, _ := newCaseHarness(repo)
			if _, _, err := svc.List(ctx, tt.filter); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			} else if kernel.StatusOf(err) != tt.status {
				t.Fatalf("status = %d, want %d", kernel.StatusOf(err), tt.status)
			}
			if repo.listCalls != 0 {
				t.Fatalf("repo.List calls = %d, want 0 (validation precedes DB)", repo.listCalls)
			}
		})
	}
}

func TestCaseListDefaultsAndPassthrough(t *testing.T) {
	ctx := context.Background()
	repo := &casesFakeRepo{listOut: []domain.Case{{CaseNumber: "A-1"}}, listNext: "next"}
	svc, _ := newCaseHarness(repo)
	got, next, err := svc.List(ctx, CaseFilter{Outcome: "recognized", ApplicantBIN: "123456789012"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || next != "next" {
		t.Fatalf("got %+v next %q", got, next)
	}
	if repo.gotFilter.Sort != "filed_at" {
		t.Fatalf("sort = %q, want default filed_at", repo.gotFilter.Sort)
	}
	if repo.gotFilter.Limit != kernel.DefaultPageLimit {
		t.Fatalf("limit = %d, want clamp to %d", repo.gotFilter.Limit, kernel.DefaultPageLimit)
	}
}

func TestCaseListNilBecomesEmpty(t *testing.T) {
	repo := &casesFakeRepo{} // listOut nil
	svc, _ := newCaseHarness(repo)
	got, _, err := svc.List(context.Background(), CaseFilter{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("nil repo output must become empty slice, got %#v", got)
	}
}

func TestCaseListRepoError(t *testing.T) {
	repo := &casesFakeRepo{listErr: errors.New("db down")}
	svc, _ := newCaseHarness(repo)
	if _, _, err := svc.List(context.Background(), CaseFilter{Sort: "case_number"}); err == nil {
		t.Fatal("want repo error")
	}
}

// --- Get ---

func TestCaseGetPassthrough(t *testing.T) {
	ctx := context.Background()
	want := &domain.Case{CaseNumber: "A-9"}
	repo := &casesFakeRepo{getOut: want}
	svc, _ := newCaseHarness(repo)
	got, err := svc.Get(ctx, uuid.New())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != want {
		t.Fatal("must return the repo case as-is")
	}
}

func TestCaseGetNotFound(t *testing.T) {
	repo := &casesFakeRepo{getErr: kernel.ErrNotFound}
	svc, _ := newCaseHarness(repo)
	if _, err := svc.Get(context.Background(), uuid.New()); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("want not_found passthrough, got %v", err)
	}
}

// --- Patch ---

func TestCasePatchValidation(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		fields map[string]any
		code   kernel.ErrorCode
	}{
		{name: "empty fields 422", fields: map[string]any{}, code: kernel.CodeValidationFailed},
		{name: "nil fields 422", fields: nil, code: kernel.CodeValidationFailed},
		{name: "bad BIN value 422", fields: map[string]any{"applicant_bin": "123"}, code: kernel.CodeValidationFailed},
		{name: "bad outcome value 422", fields: map[string]any{"outcome": "maybe"}, code: kernel.CodeValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &casesFakeRepo{}
			svc, pool := newCaseHarness(repo)
			in := PatchCaseInput{CaseID: uuid.New(), IfMatch: 1, ActorID: uuid.New(), Fields: tt.fields}
			if _, err := svc.Patch(ctx, in); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			}
			if pool.calls != 0 {
				t.Fatalf("pool.Begin calls = %d, want 0 (validation precedes tx)", pool.calls)
			}
		})
	}
}

func TestCasePatchEmptyOutcomeAllowed(t *testing.T) {
	// Registry allows clearing outcome to unset; the empty string must not
	// trip validation — it reaches the repository.
	repo := &casesFakeRepo{patchOut: &domain.Case{CaseNumber: "A-1"}}
	svc, _ := newCaseHarness(repo)
	_, err := svc.Patch(context.Background(), PatchCaseInput{
		CaseID: uuid.New(), IfMatch: 1, ActorID: uuid.New(),
		Fields: map[string]any{"outcome": ""},
	})
	if err != nil {
		t.Fatalf("empty outcome must clear, not fail: %v", err)
	}
}

func TestCasePatchHappy(t *testing.T) {
	ctx := context.Background()
	actor, id := uuid.New(), uuid.New()
	want := &domain.Case{CaseNumber: "A-1", Version: 2}
	repo := &casesFakeRepo{patchOut: want}
	svc, pool := newCaseHarness(repo)
	got, err := svc.Patch(ctx, PatchCaseInput{
		CaseID: id, IfMatch: 1, ActorID: actor,
		Fields: map[string]any{"circumstance": "паводок"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != want {
		t.Fatal("must return the patched case")
	}
	if repo.patchAsk.CaseID != id || repo.patchAsk.ActorID != actor {
		t.Fatalf("repo got %+v", repo.patchAsk)
	}
	if pool.tx.committed != 1 {
		t.Fatalf("commits = %d, want 1", pool.tx.committed)
	}
}

func TestCasePatchRepoErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("kernel error passes through", func(t *testing.T) {
		repo := &casesFakeRepo{patchErr: kernel.ErrNotFound}
		svc, _ := newCaseHarness(repo)
		_, err := svc.Patch(ctx, PatchCaseInput{CaseID: uuid.New(), Fields: map[string]any{"circumstance": "x"}})
		if kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want not_found, got %v", err)
		}
	})
	t.Run("raw error becomes 500", func(t *testing.T) {
		repo := &casesFakeRepo{patchErr: errors.New("sql: scan")}
		svc, _ := newCaseHarness(repo)
		_, err := svc.Patch(ctx, PatchCaseInput{CaseID: uuid.New(), Fields: map[string]any{"circumstance": "x"}})
		if kernel.CodeOf(err) != kernel.CodeInternalError {
			t.Fatalf("want internal_error, got %v", err)
		}
	})
	t.Run("begin fails 503", func(t *testing.T) {
		repo := &casesFakeRepo{patchOut: &domain.Case{}}
		pool := &casesFakePool{tx: &casesFakeTx{}, beginErr: errors.New("conn refused")}
		svc := NewCaseService(repo, pool, nil)
		_, err := svc.Patch(ctx, PatchCaseInput{CaseID: uuid.New(), Fields: map[string]any{"circumstance": "x"}})
		if kernel.CodeOf(err) != kernel.CodeDependencyUnavailable {
			t.Fatalf("want dependency_unavailable, got %v", err)
		}
	})
	t.Run("no pool 500", func(t *testing.T) {
		svc := NewCaseService(&casesFakeRepo{}, nil, nil)
		_, err := svc.Patch(ctx, PatchCaseInput{CaseID: uuid.New(), Fields: map[string]any{"circumstance": "x"}})
		if kernel.CodeOf(err) != kernel.CodeInternalError {
			t.Fatalf("want internal_error, got %v", err)
		}
	})
}

// --- Search ---

func TestCaseSearchValidation(t *testing.T) {
	ctx := context.Background()
	svc := NewSearchService(&casesFakeSearch{})
	tests := []struct {
		name  string
		q     string
		scope domain.SearchScope
		code  kernel.ErrorCode
	}{
		{name: "single char 400", q: "a", scope: domain.ScopeAll, code: kernel.CodeBadRequest},
		{name: "blank 400", q: "  ", scope: domain.ScopeAll, code: kernel.CodeBadRequest},
		{name: "bad scope 400", q: "договор", scope: domain.SearchScope("everywhere"), code: kernel.CodeBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := svc.Search(ctx, tt.q, tt.scope, 10); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			}
		})
	}
}

func TestCaseSearchScopeDefaultAndPassthrough(t *testing.T) {
	ctx := context.Background()
	repo := &casesFakeSearch{hits: []Hit{{Type: "case", Score: 1}}, total: 1}
	svc := NewSearchService(repo)
	hits, total, err := svc.Search(ctx, "договор", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hits) != 1 || total != 1 {
		t.Fatalf("hits = %+v total = %d", hits, total)
	}
	if repo.gotScope != domain.ScopeAll {
		t.Fatalf("empty scope must default to all, got %q", repo.gotScope)
	}
	if repo.gotLimit != kernel.DefaultPageLimit {
		t.Fatalf("limit = %d, want clamp to %d", repo.gotLimit, kernel.DefaultPageLimit)
	}
}

func TestCaseSearchNilBecomesEmpty(t *testing.T) {
	svc := NewSearchService(&casesFakeSearch{})
	hits, total, err := svc.Search(context.Background(), "цессия", domain.ScopeCases, 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if hits == nil || len(hits) != 0 || total != 0 {
		t.Fatalf("nil repo output must become empty slice, got %#v", hits)
	}
}

func TestCaseSearchRepoError(t *testing.T) {
	svc := NewSearchService(&casesFakeSearch{err: errors.New("fts down")})
	if _, _, err := svc.Search(context.Background(), "цессия", domain.ScopePages, 10); err == nil {
		t.Fatal("want repo error")
	}
}

// --- Stats ---

func TestStatsSummaryValidation(t *testing.T) {
	svc := NewStatsService(&casesFakeStats{})
	if _, err := svc.Summary(context.Background(), nil, nil, "fortnight"); kernel.CodeOf(err) != kernel.CodeBadRequest {
		t.Fatalf("want bad_request for group_by, got %v", err)
	}
}

func TestStatsSummaryCacheHit(t *testing.T) {
	ctx := context.Background()
	repo := &casesFakeStats{
		sum:      StatsSummary{Totals: map[string]int{"cases": 7}},
		pipeline: map[string]int{"ocr_done": 2},
	}
	svc := NewStatsService(repo)
	first, err := svc.Summary(ctx, nil, nil, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first.Totals["cases"] != 7 || first.Pipeline["ocr_done"] != 2 {
		t.Fatalf("bad summary: %+v", first)
	}
	if repo.gotGroup != "year" {
		t.Fatalf("empty group_by must default to year, got %q", repo.gotGroup)
	}
	second, err := svc.Summary(ctx, nil, nil, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if second.Totals["cases"] != 7 {
		t.Fatalf("cached summary wrong: %+v", second)
	}
	if repo.sumCalls != 1 {
		t.Fatalf("repo.Summary calls = %d, want 1 (second call must hit cache)", repo.sumCalls)
	}
	svc.Invalidate()
	if _, err := svc.Summary(ctx, nil, nil, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.sumCalls != 2 {
		t.Fatalf("repo.Summary calls = %d, want 2 after invalidate", repo.sumCalls)
	}
}

func TestStatsSummaryRepoErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("summary error", func(t *testing.T) {
		svc := NewStatsService(&casesFakeStats{sumErr: errors.New("agg down")})
		if _, err := svc.Summary(ctx, nil, nil, "month"); err == nil {
			t.Fatal("want repo error")
		}
	})
	t.Run("pipeline error", func(t *testing.T) {
		svc := NewStatsService(&casesFakeStats{sum: StatsSummary{}, pipeErr: errors.New("pipe down")})
		if _, err := svc.Summary(ctx, nil, nil, "month"); err == nil {
			t.Fatal("want pipeline error")
		}
	})
}
