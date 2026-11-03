// Package application holds the registry use cases: cases list/get/patch,
// full-text search, stats summary and exports. It depends on domain + kernel
// + its own ports only.
package application

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
)

// DB is the query surface repositories need (pool or tx).
type DB = postgres.Querier

// TxBeginner starts a unit-of-work transaction.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Auditor appends audit rows in the caller's transaction (wired in app).
type Auditor interface {
	Write(ctx context.Context, tx DB, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error
}

// CaseRepository persists registry cases. Declared here (consumer-side).
type CaseRepository interface {
	List(ctx context.Context, f CaseFilter) ([]domain.Case, string, error)
	Get(ctx context.Context, id uuid.UUID) (*domain.Case, error)
	Patch(ctx context.Context, tx DB, id uuid.UUID, expectedVersion int, fields map[string]any, actorID uuid.UUID) (*domain.Case, error)
	RequiredFields(ctx context.Context) ([]string, error)
	// RefreshAfterExtraction recomputes denormalized case columns from the
	// extraction row after review approval. The registry owns its table;
	// review calls this through its own CaseRefresher interface (same
	// signature) so modules never import each other. The full link_case
	// recompute lands with B3; this MVP updates outcome/circumstance and
	// completeness-relevant columns from the extraction fields so approved
	// reviews are immediately visible.
	RefreshAfterExtraction(ctx context.Context, tx DB, extractionID uuid.UUID) (*uuid.UUID, error)
}

// CaseFilter scopes GET /cases.
type CaseFilter struct {
	Outcome         string
	Circumstance    string
	ApplicantBIN    string
	CounterpartyBIN string
	Counterparty    string
	FiledFrom       *time.Time
	FiledTo         *time.Time
	HasMissing      *bool
	Sort            string
	Limit           int
	Cursor          string
}

// PatchCaseInput is one PATCH /cases/{id} call.
type PatchCaseInput struct {
	CaseID    uuid.UUID
	IfMatch   int
	ActorID   uuid.UUID
	Fields    map[string]any
}

// CaseService serves cases list/get/patch + completeness.
type CaseService struct {
	repo CaseRepository
	pool TxBeginner
	audit Auditor
}

// NewCaseService wires the cases use cases.
func NewCaseService(repo CaseRepository, pool TxBeginner, audit Auditor) *CaseService {
	return &CaseService{repo: repo, pool: pool, audit: audit}
}

// List returns filtered, sorted cases with keyset pagination.
func (s *CaseService) List(ctx context.Context, f CaseFilter) ([]domain.Case, string, error) {
	f.Limit = kernel.ClampLimit(f.Limit)
	if f.Sort == "" {
		f.Sort = "filed_at"
	}
	switch f.Sort {
	case "filed_at", "-filed_at", "case_number":
	default:
		return nil, "", kernel.BadRequest("sort must be filed_at|-filed_at|case_number")
	}
	if f.Outcome != "" {
		switch f.Outcome {
		case "recognized", "rejected", "not_considered", "other":
		default:
			return nil, "", kernel.BadRequest("unknown outcome")
		}
	}
	for _, b := range []struct {
		name, val string
	}{{"applicant_bin", f.ApplicantBIN}, {"counterparty_bin", f.CounterpartyBIN}} {
		if b.val != "" {
			if err := domain.ValidatePatchValue(b.name, b.val); err != nil {
				return nil, "", err
			}
		}
	}
	if f.FiledFrom != nil && f.FiledTo != nil && f.FiledFrom.After(*f.FiledTo) {
		return nil, "", kernel.BadRequest("filed_from must not be after filed_to")
	}
	cases, next, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("registry: list cases: %w", err)
	}
	if cases == nil {
		cases = []domain.Case{}
	}
	return cases, next, nil
}

// Get returns one case with provenance + documents.
func (s *CaseService) Get(ctx context.Context, id uuid.UUID) (*domain.Case, error) {
	c, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Patch applies a manual correction under If-Match, audited.
func (s *CaseService) Patch(ctx context.Context, in PatchCaseInput) (*domain.Case, error) {
	if len(in.Fields) == 0 {
		return nil, kernel.ValidationFailed("fields is required", []kernel.FieldError{
			{Field: "fields", Code: "required", Message: "at least one field"},
		})
	}
	for name, v := range in.Fields {
		if err := domain.ValidatePatchValue(name, v); err != nil {
			return nil, err
		}
	}
	if s.pool == nil {
		return nil, kernel.Internal("registry: no transaction provider wired")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, kernel.DependencyUnavailable("database unavailable", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	updated, err := s.repo.Patch(ctx, tx, in.CaseID, in.IfMatch, in.Fields, in.ActorID)
	if err != nil {
		if kernel.CodeOf(err) != kernel.CodeInternalError {
			return nil, err
		}
		return nil, kernel.Internal("report request_id to support")
	}
	if s.audit != nil {
		diff := map[string]any{}
		for k, v := range in.Fields {
			diff[k] = map[string]any{"new": v}
		}
		if err := s.audit.Write(ctx, tx, &in.ActorID, "case.correct", "case", in.CaseID.String(), diff); err != nil {
			return nil, kernel.Internal("report request_id to support")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, kernel.DependencyUnavailable("database unavailable", err)
	}
	return updated, nil
}

// ---- search ----

// Hit is one GET /search row.
type Hit struct {
	Type       string  `json:"type"`
	CaseID     string  `json:"case_id,omitempty"`
	DocumentID string  `json:"document_id,omitempty"`
	PageNo     *int    `json:"page_no,omitempty"`
	Score      float64 `json:"score"`
	Highlight  string  `json:"highlight"`
}

// SearchRepository runs the FTS queries. Declared here (consumer-side).
type SearchRepository interface {
	Search(ctx context.Context, q domain.SearchScope, query string, limit int) ([]Hit, int, error)
}

// SearchService validates and delegates to the FTS repository.
type SearchService struct {
	repo SearchRepository
}

// NewSearchService wires search.
func NewSearchService(repo SearchRepository) *SearchService {
	return &SearchService{repo: repo}
}

// Search validates q/scope and delegates. min length 2 per openapi.
func (s *SearchService) Search(ctx context.Context, rawQ string, scope domain.SearchScope, limit int) ([]Hit, int, error) {
	q := strings.TrimSpace(rawQ)
	if len([]rune(q)) < 2 {
		return nil, 0, kernel.BadRequest("q must be at least 2 characters")
	}
	switch scope {
	case domain.ScopeCases, domain.ScopePages, domain.ScopeAll, "":
		if scope == "" {
			scope = domain.ScopeAll
		}
	default:
		return nil, 0, kernel.BadRequest("scope must be cases|pages|all")
	}
	hits, total, err := s.repo.Search(ctx, scope, q, kernel.ClampLimit(limit))
	if err != nil {
		return nil, 0, fmt.Errorf("registry: search: %w", err)
	}
	if hits == nil {
		hits = []Hit{}
	}
	return hits, total, nil
}

// ---- stats ----

// StatsService serves the cached summary.
type StatsService struct {
	repo  StatsRepository
	cache *statsCache
}

// StatsRepository runs the aggregation SQL.
type StatsRepository interface {
	Summary(ctx context.Context, from, to *time.Time, groupBy string) (StatsSummary, error)
	Pipeline(ctx context.Context) (map[string]int, error)
}

// StatsSummary mirrors openapi StatsSummary.
type StatsSummary struct {
	Period          map[string]string `json:"period"`
	Totals          map[string]int    `json:"totals"`
	ByPeriod        []map[string]any  `json:"by_period"`
	TopCounterparties []map[string]any `json:"top_counterparties"`
	TopCircumstances  []map[string]any `json:"top_circumstances"`
	Pipeline        map[string]int    `json:"pipeline"`
}

// NewStatsService wires stats with a 60s in-memory cache.
func NewStatsService(repo StatsRepository) *StatsService {
	return &StatsService{repo: repo, cache: &statsCache{}}
}

// Summary returns the cached summary (60s TTL), recomputed on miss/expiry.
// Cache key includes the exact query params; Invalidate clears everything
// and is called after every review approval.
func (s *StatsService) Summary(ctx context.Context, from, to *time.Time, groupBy string) (StatsSummary, error) {
	switch groupBy {
	case "", "month", "quarter", "year":
		if groupBy == "" {
			groupBy = "year"
		}
	default:
		return StatsSummary{}, kernel.BadRequest("group_by must be month|quarter|year")
	}
	key := statsKey(from, to, groupBy)
	if v, ok := s.cache.get(key); ok {
		return v, nil
	}
	sum, err := s.repo.Summary(ctx, from, to, groupBy)
	if err != nil {
		return StatsSummary{}, fmt.Errorf("registry: stats: %w", err)
	}
	pipe, err := s.repo.Pipeline(ctx)
	if err != nil {
		return StatsSummary{}, fmt.Errorf("registry: stats: %w", err)
	}
	sum.Pipeline = pipe
	s.cache.set(key, sum)
	return sum, nil
}

// Invalidate clears the stats cache (called after review approval).
func (s *StatsService) Invalidate() { s.cache.clear() }

type statsCache struct {
	mu   sync.RWMutex
	vals map[string]cachedStats
}

type cachedStats struct {
	sum StatsSummary
	exp time.Time
}

func (c *statsCache) get(key string) (StatsSummary, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.vals[key]
	if !ok || time.Now().After(v.exp) {
		return StatsSummary{}, false
	}
	return v.sum, true
}

func (c *statsCache) set(key string, sum StatsSummary) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.vals == nil {
		c.vals = map[string]cachedStats{}
	}
	c.vals[key] = cachedStats{sum: sum, exp: time.Now().Add(60 * time.Second)}
}

func (c *statsCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals = nil
}

func statsKey(from, to *time.Time, groupBy string) string {
	f, t := "", ""
	if from != nil {
		f = from.Format("2006-01-02")
	}
	if to != nil {
		t = to.Format("2006-01-02")
	}
	return f + "|" + t + "|" + groupBy
}
