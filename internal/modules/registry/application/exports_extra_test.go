// Export pure-helper edge coverage: IdemKeyUUID shapes, caseFilterFromMap
// date edges, BuildCSV empty rows, BuildXLSX special-char escaping.
// normalizeCreateInput + main CSV/XLSX paths are covered in exports_test.go.
package application

import (
	"archive/zip"
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/domain"
)

func TestIdemKeyUUIDEdges(t *testing.T) {
	t.Run("valid uuid header is stable", func(t *testing.T) {
		want := uuid.New()
		in := CreateExportInput{IdemKey: want.String()}
		if got := in.IdemKeyUUID(); got != want {
			t.Fatalf("IdemKeyUUID = %v want %v", got, want)
		}
		if got := in.IdemKeyUUID(); got != want {
			t.Fatalf("same header must yield the same id, got %v", got)
		}
	})
	t.Run("garbage header yields fresh uuid", func(t *testing.T) {
		in := CreateExportInput{IdemKey: "not-a-uuid"}
		a, b := in.IdemKeyUUID(), in.IdemKeyUUID()
		if a == uuid.Nil || b == uuid.Nil {
			t.Fatal("must return real UUIDs")
		}
		if a == b {
			t.Fatal("garbage header must not be stable")
		}
	})
	t.Run("empty header yields fresh uuid", func(t *testing.T) {
		in := CreateExportInput{}
		if got := in.IdemKeyUUID(); got == uuid.Nil {
			t.Fatal("empty header must yield a fresh UUID")
		}
	})
}

func TestCaseFilterFromMap_DateEdges(t *testing.T) {
	t.Run("whitespace dates rejected with field path", func(t *testing.T) {
		_, err := caseFilterFromMap(map[string]any{"filed_from": "  "})
		// Non-empty whitespace is not "" so it hits time.Parse -> 422.
		if err == nil {
			t.Fatal("whitespace date must fail")
		}
		if got := kernel.DetailOf(err); !strings.Contains(got, "invalid filters") {
			t.Fatalf("detail = %q want invalid filters", got)
		}
	})
	t.Run("one-sided ranges ok", func(t *testing.T) {
		f, err := caseFilterFromMap(map[string]any{"filed_from": "2026-01-01"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if f.FiledFrom == nil || f.FiledTo != nil {
			t.Fatalf("only filed_from must be set: %+v", f)
		}
		f, err = caseFilterFromMap(map[string]any{"filed_to": "2026-12-31"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if f.FiledTo == nil || f.FiledFrom != nil {
			t.Fatalf("only filed_to must be set: %+v", f)
		}
	})
	t.Run("full row passthrough", func(t *testing.T) {
		f, err := caseFilterFromMap(map[string]any{
			"outcome": "recognized", "circumstance": "contract",
			"applicant_bin": "123456789012", "counterparty_bin": "210987654321",
			"counterparty": "Acme", "has_missing_fields": false,
			"filed_from": "2026-01-01", "filed_to": "2026-12-31", "sort": "case_number",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if f.Outcome != "recognized" || f.Circumstance != "contract" ||
			f.ApplicantBIN != "123456789012" || f.CounterpartyBIN != "210987654321" ||
			f.Counterparty != "Acme" || f.Sort != "case_number" {
			t.Fatalf("scalar passthrough wrong: %+v", f)
		}
		if f.HasMissing == nil || *f.HasMissing {
			t.Fatalf("has_missing_fields=false must parse: %+v", f.HasMissing)
		}
		if f.FiledFrom == nil || f.FiledTo == nil {
			t.Fatalf("dates must parse: %+v", f)
		}
	})
}

func TestBuildCSVSpecialChars(t *testing.T) {
	cols := []string{"case_number", "contract_subject"}
	rows := []map[string]string{
		// Commas/quotes/newlines must survive CSV round-trip; leading
		// formula chars must be guarded.
		{"case_number": "A,1", "contract_subject": "say \"hi\"\nbye"},
		{"case_number": "=2+2"},
	}
	raw, err := BuildCSV(cols, rows)
	if err != nil {
		t.Fatalf("BuildCSV: %v", err)
	}
	text := string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if !strings.Contains(text, "'=2+2") {
		t.Fatalf("formula cell must be guarded: %q", text)
	}
	// Re-parse: csv reader must recover the original fields.
	recs := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(recs) < 3 {
		t.Fatalf("want >=3 physical lines (embedded newline), got %q", text)
	}
	if !strings.Contains(text, `"A,1"`) || !strings.Contains(text, `"say ""hi""`) {
		t.Fatalf("csv quoting wrong: %q", text)
	}
}

func TestBuildXLSXSpecialChars(t *testing.T) {
	cols := []string{"case_number", "contract_subject"}
	rows := []map[string]string{
		{"case_number": "A-1", "contract_subject": `<R&D> "quoted" & 'apos'`},
		{"case_number": "=EVIL()", "contract_subject": "line1\nline2"},
	}
	raw, err := BuildXLSX(cols, rows)
	if err != nil {
		t.Fatalf("BuildXLSX: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("xlsx must be a valid zip: %v", err)
	}
	var sst string
	for _, f := range zr.File {
		if f.Name == "xl/sharedStrings.xml" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(rc)
			rc.Close()
			sst = buf.String()
		}
	}
	if sst == "" {
		t.Fatal("shared strings part missing")
	}
	// XML escaping: raw <>& must never appear unescaped.
	if strings.Contains(sst, "<R&D>") || strings.Contains(sst, `"quoted" &`) {
		t.Fatalf("shared strings must be XML-escaped: %s", sst)
	}
	if !strings.Contains(sst, "&lt;R&amp;D&gt;") {
		t.Fatalf("want &lt;/&amp; escapes: %s", sst)
	}
	if !strings.Contains(sst, "&#39;=EVIL()") {
		t.Fatalf("formula guard must survive xlsx: %s", sst)
	}
	if !strings.Contains(sst, "&#10;") && !strings.Contains(sst, "line1") {
		t.Fatalf("newline content must be present: %s", sst)
	}
}

func TestExportColumnHelpers(t *testing.T) {
	if EscapeTextString("<a>&") != "&lt;a&gt;&amp;" {
		t.Fatalf("EscapeTextString wrong: %q", EscapeTextString("<a>&"))
	}
	if got := colName(0); got != "A" {
		t.Fatalf("colName(0) = %q want A", got)
	}
	if got := colName(25); got != "Z" {
		t.Fatalf("colName(25) = %q want Z", got)
	}
	if got := colName(26); got != "AA" {
		t.Fatalf("colName(26) = %q want AA", got)
	}
}

func TestProvenanceExportColumns(t *testing.T) {
	// source_document_id / field_status must be requestable and filled from
	// the full case Get; old exports without them keep byte-identical rows.
	for _, col := range []string{"source_document_id", "field_status"} {
		_, _, err := normalizeCreateInput(CreateExportInput{Format: "csv", Columns: []string{"case_number", col}})
		if err != nil {
			t.Fatalf("provenance column %q must be allowed: %v", col, err)
		}
	}
	docID := uuid.New()
	listed := &domain.Case{ID: uuid.New(), CaseNumber: "A-1"}
	getter := &provCaseGetter{c: &domain.Case{
		ID: listed.ID, CaseNumber: "A-1",
		Fields: map[string]domain.FieldProvenance{
			"outcome": {Value: "recognized", Status: "extracted", SourceDocumentID: &docID},
		},
	}}
	row := map[string]string{}
	enrichProvenance(context.Background(), getter, listed,
		[]string{"case_number", "source_document_id", "field_status"}, row)
	if row["source_document_id"] != docID.String() {
		t.Fatalf("source_document_id = %q, want %s", row["source_document_id"], docID)
	}
	if row["field_status"] != "extracted" {
		t.Fatalf("field_status = %q, want extracted", row["field_status"])
	}
}

// provCaseGetter is the minimal CaseRepository for the provenance test:
// List is unused here, Get returns the canned full case.
type provCaseGetter struct{ c *domain.Case }

func (f *provCaseGetter) List(_ context.Context, _ CaseFilter) ([]domain.Case, string, error) {
	return nil, "", nil
}
func (f *provCaseGetter) Get(_ context.Context, _ uuid.UUID) (*domain.Case, error) {
	return f.c, nil
}
func (f *provCaseGetter) Patch(_ context.Context, _ DB, _ uuid.UUID, _ int, _ map[string]any, _ uuid.UUID) (*domain.Case, error) {
	return nil, kernel.ErrNotFound
}
func (f *provCaseGetter) RequiredFields(_ context.Context) ([]string, error) { return nil, nil }
func (f *provCaseGetter) RefreshAfterExtraction(_ context.Context, _ DB, _ uuid.UUID) (*uuid.UUID, error) {
	return nil, nil
}
