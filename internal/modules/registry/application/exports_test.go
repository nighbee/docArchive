package application

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"strings"
	"testing"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/domain"
)

func TestGuardCellFormulaEscape(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "equals", in: "=HYPERLINK(\"http://evil\")", want: "'=HYPERLINK(\"http://evil\")"},
		{name: "plus", in: "+1+1", want: "'+1+1"},
		{name: "minus", in: "-2+3", want: "'-2+3"},
		{name: "at", in: "@SUM(A1)", want: "'@SUM(A1)"},
		{name: "plain", in: "ТОО Ромашка", want: "ТОО Ромашка"},
		{name: "date", in: "2024-01-01", want: "2024-01-01"},
		{name: "empty", in: "", want: ""},
		{name: "leading space then formula is safe", in: " =1+1", want: " =1+1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := domain.GuardCell(tt.in); got != tt.want {
				t.Fatalf("GuardCell(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestBuildCSV(t *testing.T) {
	cols := []string{"case_number", "counterparty_name"}
	rows := []map[string]string{
		{"case_number": "A-1", "counterparty_name": "=EVIL()"},
		{"case_number": "A-2", "counterparty_name": "ТОО Ромашка"},
	}
	raw, err := BuildCSV(cols, rows)
	if err != nil {
		t.Fatalf("BuildCSV error = %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		t.Fatalf("CSV must start with UTF-8 BOM for Excel")
	}
	recs, err := csv.NewReader(strings.NewReader(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))).ReadAll()
	if err != nil {
		t.Fatalf("CSV parse error = %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("CSV rows = %d, want 3 (header + 2)", len(recs))
	}
	if recs[1][1] != "'=EVIL()" {
		t.Fatalf("formula cell = %q, want quoted guard", recs[1][1])
	}
}

func TestBuildXLSX(t *testing.T) {
	cols := []string{"case_number", "outcome"}
	rows := []map[string]string{
		{"case_number": "A-1", "outcome": "=EVIL()"},
	}
	raw, err := BuildXLSX(cols, rows)
	if err != nil {
		t.Fatalf("BuildXLSX error = %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("xlsx is not a valid zip: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(rc)
		rc.Close()
		if f.Name == "xl/sharedStrings.xml" && !strings.Contains(buf.String(), "&#39;=EVIL()") {
			t.Fatalf("guarded formula missing from shared strings")
		}
	}
	for _, want := range []string{"[Content_Types].xml", "xl/workbook.xml", "xl/worksheets/sheet1.xml", "xl/sharedStrings.xml"} {
		if !names[want] {
			t.Fatalf("xlsx missing part %s", want)
		}
	}
}

func TestPhraseDetection(t *testing.T) {
	tests := []struct {
		name     string
		q        string
		isPhrase bool
	}{
		{name: "plain words", q: "договор цессии", isPhrase: false},
		{name: "quoted phrase", q: `"форс мажор"`, isPhrase: true},
		{name: "short plain", q: "ак", isPhrase: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := domain.IsPhrase(tt.q); got != tt.isPhrase {
				t.Fatalf("IsPhrase(%q) = %v, want %v", tt.q, got, tt.isPhrase)
			}
		})
	}
}

func TestExportInputValidation(t *testing.T) {
	tests := []struct {
		name    string
		format  string
		columns []string
		wantErr bool
	}{
		{name: "xlsx ok", format: "xlsx", wantErr: false},
		{name: "csv ok", format: "csv", wantErr: false},
		{name: "bad format", format: "pdf", wantErr: true},
		{name: "unknown column", format: "csv", columns: []string{"case_number", "nope"}, wantErr: true},
		{name: "upper + padded csv ok", format: "  CSV ", columns: []string{"case_number"}, wantErr: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			format, cols, err := normalizeCreateInput(CreateExportInput{Format: tt.format, Columns: tt.columns})
			if (err != nil) != tt.wantErr {
				t.Fatalf("normalizeCreateInput() err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if len(tt.columns) == 0 && len(cols) != len(AllowedExportColumns) {
				t.Fatalf("empty columns must default to allowlist (%d), got %d", len(AllowedExportColumns), len(cols))
			}
			if format == "" {
				t.Fatal("format must be normalized non-empty")
			}
		})
	}
}

func TestNormalizeCreateInputEdgeCases(t *testing.T) {
	t.Run("blank format 400", func(t *testing.T) {
		if _, _, err := normalizeCreateInput(CreateExportInput{}); kernel.CodeOf(err) != kernel.CodeBadRequest {
			t.Fatalf("want bad_request, got %v", err)
		}
	})
	t.Run("first unknown column reported", func(t *testing.T) {
		_, _, err := normalizeCreateInput(CreateExportInput{Format: "csv", Columns: []string{"case_number", "hack", "nope"}})
		if kernel.CodeOf(err) != kernel.CodeBadRequest {
			t.Fatalf("want bad_request, got %v", err)
		}
		if got := kernel.DetailOf(err); !strings.Contains(got, `"hack"`) {
			t.Fatalf("detail must name the offending column, got %q", got)
		}
	})
	t.Run("allowlist is the default column set", func(t *testing.T) {
		_, cols, err := normalizeCreateInput(CreateExportInput{Format: "xlsx"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cols) != len(AllowedExportColumns) {
			t.Fatalf("cols = %v, want allowlist", cols)
		}
		for i, c := range cols {
			if c != AllowedExportColumns[i] {
				t.Fatalf("cols[%d] = %q, want %q", i, c, AllowedExportColumns[i])
			}
		}
	})
}

func TestCaseFilterFromMap(t *testing.T) {
	tests := []struct {
		name    string
		filters map[string]any
		wantErr bool
		check   func(t *testing.T, f CaseFilter)
	}{
		{
			name:    "empty map ok",
			filters: map[string]any{},
		},
		{
			name:    "nil map ok",
			filters: nil,
		},
		{
			name: "dates parsed",
			filters: map[string]any{
				"filed_from": "2026-01-01", "filed_to": "2026-02-01",
				"outcome": "recognized", "sort": "case_number",
			},
			check: func(t *testing.T, f CaseFilter) {
				t.Helper()
				if f.Outcome != "recognized" || f.Sort != "case_number" {
					t.Fatalf("bad passthrough: %+v", f)
				}
				if f.FiledFrom == nil || f.FiledTo == nil {
					t.Fatalf("dates must parse: %+v", f)
				}
			},
		},
		{
			name:    "bad filed_from 422",
			filters: map[string]any{"filed_from": "yesterday"},
			wantErr: true,
		},
		{
			name:    "bad filed_to 422",
			filters: map[string]any{"filed_to": "01.01.2026"},
			wantErr: true,
		},
		{
			name:    "non-string ignored",
			filters: map[string]any{"outcome": 42, "sort": true, "filed_from": 7},
		},
		{
			name:    "bool flag",
			filters: map[string]any{"has_missing_fields": true},
			check: func(t *testing.T, f CaseFilter) {
				t.Helper()
				if f.HasMissing == nil || !*f.HasMissing {
					t.Fatalf("has_missing must be true: %+v", f)
				}
			},
		},
		{
			name:    "non-bool flag ignored",
			filters: map[string]any{"has_missing_fields": "yes"},
			check: func(t *testing.T, f CaseFilter) {
				t.Helper()
				if f.HasMissing != nil {
					t.Fatalf("non-bool flag must be ignored: %+v", f)
				}
			},
		},
		{
			name:    "bad sort passes through to List validation",
			filters: map[string]any{"sort": "bogus"},
			check: func(t *testing.T, f CaseFilter) {
				t.Helper()
				if f.Sort != "bogus" {
					t.Fatalf("sort must pass through raw: %+v", f)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := caseFilterFromMap(tt.filters)
			if (err != nil) != tt.wantErr {
				t.Fatalf("caseFilterFromMap() err = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && tt.check != nil {
				tt.check(t, got)
			}
		})
	}
}

func TestBuildCSVBOMAndFormulaGuard(t *testing.T) {
	cols := []string{"case_number", "counterparty_name"}
	rows := []map[string]string{
		{"case_number": "A-1", "counterparty_name": "=EVIL()"},
		{"case_number": "A-2", "counterparty_name": "@SUM(A1)"},
		{"case_number": "A-3"}, // missing cell renders empty
	}
	raw, err := BuildCSV(cols, rows)
	if err != nil {
		t.Fatalf("BuildCSV error = %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		t.Fatalf("CSV must start with UTF-8 BOM for Excel")
	}
	recs, err := csv.NewReader(strings.NewReader(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))).ReadAll()
	if err != nil {
		t.Fatalf("CSV parse error = %v", err)
	}
	if len(recs) != 4 {
		t.Fatalf("CSV rows = %d, want 4 (header + 3)", len(recs))
	}
	if recs[1][1] != "'=EVIL()" {
		t.Fatalf("equals formula cell = %q, want quoted guard", recs[1][1])
	}
	if recs[2][1] != "'@SUM(A1)" {
		t.Fatalf("at formula cell = %q, want quoted guard", recs[2][1])
	}
	if recs[3][1] != "" {
		t.Fatalf("missing cell = %q, want empty", recs[3][1])
	}
}

func TestBuildCSVNoRowsStillHasHeader(t *testing.T) {
	raw, err := BuildCSV([]string{"case_number"}, nil)
	if err != nil {
		t.Fatalf("BuildCSV error = %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		t.Fatal("empty CSV must still start with BOM")
	}
	recs, err := csv.NewReader(strings.NewReader(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))).ReadAll()
	if err != nil {
		t.Fatalf("CSV parse error = %v", err)
	}
	if len(recs) != 1 || recs[0][0] != "case_number" {
		t.Fatalf("empty CSV must be header-only, got %v", recs)
	}
}
