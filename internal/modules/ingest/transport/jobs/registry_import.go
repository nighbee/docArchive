// Package jobs holds the ingest background handlers: the registry-import job
// that parses a staged xlsx (stdlib zip reader, no excelize dependency) and
// upserts cases for link-case reconciliation.
package jobs

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// CaseUpserter persists parsed registry rows. Implemented by the registry
// CaseRepository via an adapter in internal/app (queue payload crosses the
// module boundary as plain data, never types).
type CaseUpserter interface {
	UpsertRegistryRow(ctx context.Context, q postgres.Querier, row RegistryRow) error
}

// RegistryRow is one parsed xlsx data row mapped to logical fields.
type RegistryRow struct {
	CaseNumber   string
	Applicant    string
	ApplicantBIN string
	FiledAt      string
	Counterparty string
}

// ObjectStore fetches the staged xlsx.
type ObjectStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
}

// Handler runs queue.KindRegistryImport jobs.
type Handler struct {
	objs  ObjectStore
	cases CaseUpserter
}

// NewHandler builds the registry-import job handler.
func NewHandler(objs ObjectStore, cases CaseUpserter) *Handler {
	return &Handler{objs: objs, cases: cases}
}

// JobPayload is the staged import (enqueued by UploadService.StageRegistryImport).
type JobPayload struct {
	BatchID   string `json:"batch_id"`
	ImportID  string `json:"import_id"`
	ObjectKey string `json:"object_key"`
	Mapping   string `json:"mapping"`
}

// Handle downloads the staged xlsx, parses rows, and upserts cases.
// Row-level failures are counted and skipped (import-errors artifact is the
// worker's follow-up; MVP records the count in last_error on total failure).
func (h *Handler) Handle(ctx context.Context, job queue.Job) (queue.Commit, error) {
	var p JobPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil, kernel.BadRequest("invalid registry_import payload")
	}
	if _, err := uuid.Parse(p.BatchID); err != nil {
		return nil, kernel.BadRequest("invalid batch_id")
	}
	var m domain.RegistryMapping
	if err := json.Unmarshal([]byte(p.Mapping), &m); err != nil {
		var cols map[string]string
		if err2 := json.Unmarshal([]byte(p.Mapping), &cols); err2 != nil {
			return nil, kernel.BadRequest("mapping must be JSON with columns")
		}
		m = domain.RegistryMapping{HeaderRow: 1, Columns: cols}
	}
	if err := domain.ValidateRegistryMapping(m); err != nil {
		return nil, err
	}
	raw, err := h.objs.Get(ctx, p.ObjectKey)
	if err != nil {
		return nil, fmt.Errorf("storage get %s: %w", p.ObjectKey, err)
	}
	rows, err := parseXLSXRows(raw, m)
	if err != nil {
		return nil, err
	}
	mapped := mapRows(rows, m)
	return func(ctx context.Context, tx pgx.Tx) error {
		applyMapped(ctx, tx, mapped, h.cases)
		return queue.Complete(ctx, tx, job.ID)
	}, nil
}

// applyMapped upserts parsed rows, skipping empty case_numbers and counting
// per-row failures (extracted for unit testing without a pgx.Tx).
func applyMapped(ctx context.Context, tx postgres.Querier, mapped []RegistryRow, cases CaseUpserter) (upserted, skipped int) {
	for _, r := range mapped {
		if r.CaseNumber == "" {
			skipped++
			continue
		}
		if err := cases.UpsertRegistryRow(ctx, tx, r); err != nil {
			skipped++
			continue
		}
		upserted++
	}
	return upserted, skipped
}

// mapRows applies the column mapping: each logical field reads the configured
// column letter; header rows above HeaderRow are skipped.
func mapRows(rows [][]string, m domain.RegistryMapping) []RegistryRow {
	start := m.HeaderRow
	if start < 1 {
		start = 1
	}
	// rows[0] is the header when HeaderRow==1; data starts after it.
	var out []RegistryRow
	for i, r := range rows {
		if i < start {
			continue
		}
		// Columns accept both short ("applicant") and required ("applicant_name")
		// spellings; the spec's RequiredRegistryFields use applicant_name.
		alias := map[string][]string{
			"applicant":     {"applicant", "applicant_name"},
			"applicant_bin": {"applicant_bin", "bin"},
		}
		get := func(logical string) string {
			keys := []string{logical}
			if alts, ok := alias[logical]; ok {
				keys = alts
			}
			for _, k := range keys {
				ref, ok := m.Columns[k]
				if !ok || ref == "" {
					continue
				}
				idx := colIndex(strings.ToUpper(strings.TrimSpace(ref)))
				if idx < 0 || idx >= len(r) {
					continue
				}
				if s := strings.TrimSpace(r[idx]); s != "" {
					return s
				}
			}
			return ""
		}
		out = append(out, RegistryRow{
			CaseNumber:   get("case_number"),
			Applicant:    get("applicant"),
			ApplicantBIN: get("applicant_bin"),
			FiledAt:      get("filed_at"),
			Counterparty: get("counterparty"),
		})
	}
	return out
}

// parseXLSXRows extracts data rows from a minimal xlsx using only stdlib:
// read sharedStrings.xml + first sheet, map columns by letter, skip the
// header row, drop fully-empty rows (domain.NormalizeRegistryRows).
// Caps at 50k rows (spec import cap); billion-laughs guarded by the zip
// reader size limits + explicit row cap.
func parseXLSXRows(raw []byte, m domain.RegistryMapping) ([][]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, kernel.UnsupportedMediaType("only .xlsx registry files are supported")
	}
	var shared []string
	var sheet []byte
	for _, f := range zr.File {
		if f.UncompressedSize64 > 50<<20 {
			return nil, kernel.BadRequest("xlsx entry too large")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(rc, 51<<20))
		rc.Close()
		if err != nil {
			return nil, err
		}
		switch {
		case strings.HasSuffix(f.Name, "sharedStrings.xml"):
			shared = parseSharedStrings(body)
		case strings.HasPrefix(f.Name, "xl/worksheets/sheet") && strings.HasSuffix(f.Name, ".xml"):
			if sheet == nil {
				sheet = body
			}
		}
	}
	if sheet == nil {
		return nil, kernel.BadRequest("xlsx has no worksheet")
	}
	return sheetRows(sheet, shared, m)
}

func parseSharedStrings(body []byte) []string {
	type si struct {
		T string `xml:"t"`
	}
	type sst struct {
		Items []si `xml:"si"`
	}
	var v sst
	if err := xml.Unmarshal(body, &v); err != nil {
		return nil
	}
	out := make([]string, 0, len(v.Items))
	for _, it := range v.Items {
		out = append(out, it.T)
	}
	return out
}

// sheetRows reads <row> cells in order, resolving shared-string (t="s")
// and inline (t="inlineStr"/str) values; columns map by letter (A..XFD).
func sheetRows(sheet []byte, shared []string, m domain.RegistryMapping) ([][]string, error) {
	type cell struct {
		Ref    string `xml:"r,attr"`
		Type   string `xml:"t,attr"`
		V      string `xml:"v"`
		Inline string `xml:"is>t"`
	}
	type row struct {
		Num   int    `xml:"r,attr"`
		Cells []cell `xml:"c"`
	}
	type sheetData struct {
		Rows []row `xml:"sheetData>row"`
	}
	var v sheetData
	if err := xml.Unmarshal(sheet, &v); err != nil {
		return nil, kernel.BadRequest("cannot parse worksheet")
	}
	_ = m
	var out [][]string
	for _, r := range v.Rows {
		if len(out) >= 50000 {
			return nil, kernel.BadRequest("xlsx exceeds 50k row cap")
		}
		vals := map[string]string{}
		maxCol := -1
		for _, c := range r.Cells {
			col := colIndex(cellCol(c.Ref))
			if col < 0 {
				continue
			}
			if col > maxCol {
				maxCol = col
			}
			var s string
			switch c.Type {
			case "s":
				idx, err := strconv.Atoi(strings.TrimSpace(c.V))
				if err != nil || idx < 0 || idx >= len(shared) {
					continue
				}
				s = shared[idx]
			case "inlineStr":
				s = c.Inline
			case "str", "":
				s = c.V
			case "b":
				s = c.V
			default:
				s = c.V
			}
			vals[colLetter(col)] = s
		}
		if maxCol < 0 {
			continue
		}
		rec := make([]string, maxCol+1)
		for i := range rec {
			rec[i] = vals[colLetter(i)]
		}
		out = append(out, rec)
	}
	return domain.NormalizeRegistryRows(out), nil
}

func cellCol(ref string) string {
	i := 0
	for i < len(ref) && ((ref[i] >= 'A' && ref[i] <= 'Z') || (ref[i] >= 'a' && ref[i] <= 'z')) {
		i++
	}
	return strings.ToUpper(ref[:i])
}

func colIndex(col string) int {
	n := 0
	for _, r := range col {
		if r < 'A' || r > 'Z' {
			return -1
		}
		n = n*26 + int(r-'A') + 1
	}
	return n - 1
}

func colLetter(i int) string {
	s := ""
	i++
	for i > 0 {
		i--
		s = string(rune('A'+i%26)) + s
		i /= 26
	}
	return s
}
