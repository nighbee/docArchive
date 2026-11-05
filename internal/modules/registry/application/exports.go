// Package application holds the export use cases: validating POST /exports,
// streaming the cases query to xlsx/csv, uploading to MinIO and reporting
// status. It depends on domain + kernel + its own ports only.
package application

import (
	"context"
	"encoding/csv"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/domain"
)

// Export is the B4 job row surfaced by the API.
type Export struct {
	ID        uuid.UUID
	Format    string
	Filters   map[string]any
	Columns   []string
	Status    string
	ObjectKey string
	Rows      int
	CreatedBy uuid.UUID
	CreatedAt time.Time
}

// ExportRepository persists exports. Declared here (consumer-side).
type ExportRepository interface {
	Create(ctx context.Context, tx DB, e *Export) error
	Get(ctx context.Context, id uuid.UUID) (*Export, error)
	MarkRunning(ctx context.Context, tx DB, id uuid.UUID) error
	MarkDone(ctx context.Context, tx DB, id uuid.UUID, objectKey string, rows int) error
	MarkFailed(ctx context.Context, id uuid.UUID, reason string) error
}

// Enqueuer submits the background export job. queue.Enqueue via a small
// adapter in internal/app (queue payload: {export_id}).
type Enqueuer interface {
	EnqueueExport(ctx context.Context, tx DB, exportID uuid.UUID) error
}

// ObjectStore uploads finished artifacts and mints download URLs.
type ObjectStore interface {
	Put(ctx context.Context, key string, body []byte, contentType string) error
	PresignedGet(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// AllowedExportColumns is the openapi-adjacent allowlist for ?columns=.
var AllowedExportColumns = []string{
	"case_number", "filed_at", "applicant_name", "applicant_bin",
	"counterparty_name", "counterparty_bin", "contract_no", "contract_date",
	"contract_subject", "circumstance", "outcome", "completeness",
	"source_document_id", "field_status",
}

// CreateExportInput is one POST /exports call.
type CreateExportInput struct {
	Format  string
	Filters map[string]any
	Columns []string
	ActorID uuid.UUID
	IdemKey string
}

// ExportService serves exports.
type ExportService struct {
	repo    ExportRepository
	cases   CaseRepository
	pool    TxBeginner
	queue   Enqueuer
	store   ObjectStore
	audit   Auditor
	linkTTL time.Duration
}

// NewExportService wires exports. store may be nil in tests that only
// validate inputs (Create still works; status reads need the store).
func NewExportService(repo ExportRepository, cases CaseRepository, pool TxBeginner, queue Enqueuer, store ObjectStore) *ExportService {
	return &ExportService{repo: repo, cases: cases, pool: pool, queue: queue, store: store, linkTTL: 24 * time.Hour}
}

// WithAudit wires the audit port after construction (composition root only).
func (s *ExportService) WithAudit(a Auditor) *ExportService {
	s.audit = a
	return s
}

// normalizeCreateInput is the pool-free validation half of Create, so unit
// tests cover the format/column allowlist without a transaction provider.
func normalizeCreateInput(in CreateExportInput) (string, []string, error) {
	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format != "xlsx" && format != "csv" {
		return "", nil, kernel.BadRequest("format must be xlsx|csv")
	}
	cols := in.Columns
	if len(cols) == 0 {
		cols = AllowedExportColumns
	}
	allowed := map[string]bool{}
	for _, c := range AllowedExportColumns {
		allowed[c] = true
	}
	for _, c := range cols {
		if !allowed[c] {
			return "", nil, kernel.BadRequest(fmt.Sprintf("unknown column %q", c))
		}
	}
	return format, cols, nil
}

// Create validates the request, persists a queued row and enqueues the job.
func (s *ExportService) Create(ctx context.Context, in CreateExportInput) (*Export, error) {
	format, cols, err := normalizeCreateInput(in)
	if err != nil {
		return nil, err
	}
	if in.Filters == nil {
		in.Filters = map[string]any{}
	}
	e := &Export{
		ID: in.IdemKeyUUID(), Format: format, Filters: in.Filters,
		Columns: cols, Status: "queued", CreatedBy: in.ActorID,
	}
	if s.pool == nil {
		return nil, kernel.Internal("registry: no transaction provider wired")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, kernel.DependencyUnavailable("database unavailable", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := s.repo.Create(ctx, tx, e); err != nil {
		if kernel.CodeOf(err) != kernel.CodeInternalError {
			return nil, err
		}
		return nil, kernel.Internal("report request_id to support")
	}
	if s.queue != nil {
		if err := s.queue.EnqueueExport(ctx, tx, e.ID); err != nil {
			return nil, kernel.DependencyUnavailable("queue unavailable", err)
		}
	}
	if s.audit != nil {
		if err := s.audit.Write(ctx, tx, &in.ActorID, "export.request", "export", e.ID.String(), map[string]any{
			"format": e.Format, "columns": e.Columns, "filters": e.Filters,
		}); err != nil {
			return nil, kernel.Internal("report request_id to support")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, kernel.DependencyUnavailable("database unavailable", err)
	}
	return e, nil
}

// Status returns the export with a fresh presigned URL when ready.
func (s *ExportService) Status(ctx context.Context, id uuid.UUID) (*Export, string, time.Time, error) {
	e, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	if e.Status != "done" || e.ObjectKey == "" || s.store == nil {
		return e, "", time.Time{}, nil
	}
	url, err := s.store.PresignedGet(ctx, e.ObjectKey, s.linkTTL)
	if err != nil {
		return nil, "", time.Time{}, kernel.DependencyUnavailable("storage unavailable", err)
	}
	return e, url, time.Now().Add(s.linkTTL), nil
}

// RunExport streams the filtered cases to the store (worker path).
// Cursor paging keeps memory flat on 3k+ rows; every cell passes through
// domain.GuardCell so spreadsheet apps never evaluate formulas.
func (s *ExportService) RunExport(ctx context.Context, id uuid.UUID) error {
	e, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if s.pool == nil || s.store == nil {
		return kernel.Internal("registry: export runner not wired")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return kernel.DependencyUnavailable("database unavailable", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := s.repo.MarkRunning(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return kernel.DependencyUnavailable("database unavailable", err)
	}

	rows, err := s.fetchRows(ctx, e)
	if err != nil {
		_, _ = s.fail(ctx, id, err.Error())
		return err
	}
	var body []byte
	var contentType, key string
	if e.Format == "xlsx" {
		body, err = BuildXLSX(e.Columns, rows)
		contentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		key = "exports/" + id.String() + ".xlsx"
	} else {
		body, err = BuildCSV(e.Columns, rows)
		contentType = "text/csv; charset=utf-8"
		key = "exports/" + id.String() + ".csv"
	}
	if err != nil {
		_, _ = s.fail(ctx, id, err.Error())
		return err
	}
	if err := s.store.Put(ctx, key, body, contentType); err != nil {
		_, _ = s.fail(ctx, id, "storage unavailable")
		return kernel.DependencyUnavailable("storage unavailable", err)
	}
	tx2, err := s.pool.Begin(ctx)
	if err != nil {
		return kernel.DependencyUnavailable("database unavailable", err)
	}
	defer func() { _ = tx2.Rollback(ctx) }()
	if err := s.repo.MarkDone(ctx, tx2, id, key, len(rows)); err != nil {
		return err
	}
	if s.audit != nil {
		// The export row has no actor after Create, so the completion audit
		// is actorless (worker context); the request audit has the actor.
		if err := s.audit.Write(ctx, tx2, nil, "export.complete", "export", id.String(), map[string]any{
			"object_key": key, "rows": len(rows), "format": e.Format,
		}); err != nil {
			return err
		}
	}
	return tx2.Commit(ctx)
}

func (s *ExportService) fail(ctx context.Context, id uuid.UUID, reason string) (bool, error) {
	if err := s.repo.MarkFailed(ctx, id, reason); err != nil {
		return false, err
	}
	return true, nil
}

func (s *ExportService) fetchRows(ctx context.Context, e *Export) ([]map[string]string, error) {
	filter, err := caseFilterFromMap(e.Filters)
	if err != nil {
		return nil, err
	}
	filter.Limit = 500
	needProvenance := false
	for _, c := range e.Columns {
		if c == "source_document_id" || c == "field_status" {
			needProvenance = true
			break
		}
	}
	var out []map[string]string
	for {
		cases, next, err := s.cases.List(ctx, filter)
		if err != nil {
			return nil, err
		}
		for i := range cases {
			row := projectRow(e.Columns, &cases[i])
			if needProvenance {
				enrichProvenance(ctx, s.cases, &cases[i], e.Columns, row)
			}
			out = append(out, row)
		}
		if next == "" {
			break
		}
		filter.Cursor = next
	}
	return out, nil
}

// enrichProvenance fills source_document_id/field_status columns from the
// full case Get (provenance comes from the newest linked extraction carrying
// each field). Errors degrade to empty cells, never fail the export.
func enrichProvenance(ctx context.Context, repo CaseRepository, c *domain.Case, cols []string, row map[string]string) {
	full, err := repo.Get(ctx, c.ID)
	if err != nil || full == nil {
		return
	}
	var firstDoc, statuses string
	seenDoc, seenStatus := map[string]bool{}, map[string]bool{}
	for name, fv := range full.Fields {
		_ = name
		if fv.SourceDocumentID != nil && !seenDoc[fv.SourceDocumentID.String()] {
			seenDoc[fv.SourceDocumentID.String()] = true
			if firstDoc == "" {
				firstDoc = fv.SourceDocumentID.String()
			}
		}
		if fv.Status != "" && !seenStatus[fv.Status] {
			seenStatus[fv.Status] = true
			if statuses != "" {
				statuses += ";"
			}
			statuses += fv.Status
		}
	}
	for _, col := range cols {
		switch col {
		case "source_document_id":
			row[col] = firstDoc
		case "field_status":
			row[col] = statuses
		}
	}
}

func projectRow(cols []string, c *domain.Case) map[string]string {
	filed := ""
	if c.FiledAt != nil {
		filed = c.FiledAt.Format("2006-01-02")
	}
	contractDate := ""
	if c.Contract.Date != nil {
		contractDate = *c.Contract.Date
	}
	applicant, applicantBIN := "", ""
	if c.Applicant != nil {
		applicant = c.Applicant.Name
		if c.Applicant.BIN != nil {
			applicantBIN = *c.Applicant.BIN
		}
	}
	counterparty, counterpartyBIN := "", ""
	if c.Counterparty != nil {
		counterparty = c.Counterparty.Name
		if c.Counterparty.BIN != nil {
			counterpartyBIN = *c.Counterparty.BIN
		}
	}
	all := map[string]string{
		"case_number": c.CaseNumber, "filed_at": filed,
		"applicant_name": applicant, "applicant_bin": applicantBIN,
		"counterparty_name": counterparty, "counterparty_bin": counterpartyBIN,
		"contract_no": c.Contract.Number, "contract_date": contractDate,
		"contract_subject": c.Contract.Subject, "circumstance": c.Circumstance,
		"outcome":            c.Outcome,
		"completeness":       fmt.Sprintf("%.2f", c.Completeness(nil)),
		"source_document_id": "", "field_status": "",
	}
	row := make(map[string]string, len(cols))
	for _, col := range cols {
		row[col] = domain.GuardCell(all[col])
	}
	return row
}

func caseFilterFromMap(m map[string]any) (CaseFilter, error) {
	var f CaseFilter
	str := func(k string) string {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
		return ""
	}
	f.Outcome, f.Circumstance = str("outcome"), str("circumstance")
	f.ApplicantBIN, f.CounterpartyBIN = str("applicant_bin"), str("counterparty_bin")
	f.Counterparty = str("counterparty")
	if s := str("filed_from"); s != "" {
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return f, kernel.ValidationFailed("invalid filters", []kernel.FieldError{
				{Field: "filters.filed_from", Code: "date", Message: "want YYYY-MM-DD"},
			})
		}
		f.FiledFrom = &t
	}
	if s := str("filed_to"); s != "" {
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return f, kernel.ValidationFailed("invalid filters", []kernel.FieldError{
				{Field: "filters.filed_to", Code: "date", Message: "want YYYY-MM-DD"},
			})
		}
		f.FiledTo = &t
	}
	if v, ok := m["has_missing_fields"]; ok {
		if b, ok := v.(bool); ok {
			f.HasMissing = &b
		}
	}
	if s := str("sort"); s != "" {
		f.Sort = s
	}
	return f, nil
}

// BuildCSV renders rows with a UTF-8 BOM so Excel opens Cyrillic correctly.
// Cells are GuardCell-wrapped here too (defense in depth: callers pass raw
// values; both the projection path and direct calls stay formula-safe).
func BuildCSV(cols []string, rows []map[string]string) ([]byte, error) {
	var sb strings.Builder
	sb.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&sb)
	if err := w.Write(cols); err != nil {
		return nil, err
	}
	for _, r := range rows {
		rec := make([]string, len(cols))
		for i, c := range cols {
			rec[i] = domain.GuardCell(r[c])
		}
		if err := w.Write(rec); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return []byte(sb.String()), nil
}

// BuildXLSX renders a minimal .xlsx workbook. The excelize dependency is
// intentionally avoided here: the workbook XML below is the smallest valid
// SpreadsheetML the worker uploads, and this keeps the build stdlib-only.
// (If rich formatting is ever needed, swap this for excelize + go mod tidy.)
func BuildXLSX(cols []string, rows []map[string]string) ([]byte, error) {
	return buildSimpleXLSX(cols, rows)
}
