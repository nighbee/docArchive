package application

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"strings"
	"testing"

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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := normalizeCreateInput(CreateExportInput{Format: tt.format, Columns: tt.columns})
			if (err != nil) != tt.wantErr {
				t.Fatalf("normalizeCreateInput() err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
