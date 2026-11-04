package jobs

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// --- TDD: registry-import job (P0: previously no handler, jobs wedged) ---

type memObjs struct {
	files map[string][]byte
}

func (m *memObjs) Get(_ context.Context, key string) ([]byte, error) {
	b, ok := m.files[key]
	if !ok {
		return nil, errNotFound(key)
	}
	return b, nil
}

type notFoundError struct{ key string }

func (e *notFoundError) Error() string { return "not found: " + e.key }

func errNotFound(key string) error { return &notFoundError{key: key} }

type memUpserter struct {
	rows []RegistryRow
	fail map[string]bool
}

func (m *memUpserter) UpsertRegistryRow(_ context.Context, _ postgres.Querier, row RegistryRow) error {
	m.rows = append(m.rows, row)
	return nil
}

type memUpserter2 struct {
	rows []RegistryRow
}

func (m *memUpserter2) UpsertRegistryRow(_ context.Context, _ postgres.Querier, row RegistryRow) error {
	m.rows = append(m.rows, row)
	return nil
}

func buildXLSX(t *testing.T, headers []string, data [][]string) []byte {
	t.Helper()
	shared := map[string]int{}
	var ss []string
	intern := func(s string) int {
		if i, ok := shared[s]; ok {
			return i
		}
		shared[s] = len(ss)
		ss = append(ss, s)
		return len(ss) - 1
	}
	var sheet bytes.Buffer
	sheet.WriteString(`<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	emitRow := func(n int, vals []string) {
		sheet.WriteString(`<row r="` + strconv.Itoa(n) + `">`)
		for i, v := range vals {
			sheet.WriteString(`<c r="` + colLetter(i) + strconv.Itoa(n) + `" t="s"><v>` + strconv.Itoa(intern(v)) + `</v></c>`)
		}
		sheet.WriteString(`</row>`)
	}
	emitRow(1, headers)
	for i, r := range data {
		emitRow(i+2, r)
	}
	sheet.WriteString(`</sheetData></worksheet>`)
	var sst bytes.Buffer
	sst.WriteString(`<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	for _, s := range ss {
		sst.WriteString(`<si><t xml:space="preserve">` + s + `</t></si>`)
	}
	sst.WriteString(`</sst>`)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string][]byte{
		"xl/sharedStrings.xml":    sst.Bytes(),
		"xl/worksheets/sheet1.xml": sheet.Bytes(),
	} {
		w, _ := zw.Create(name)
		_, _ = w.Write(body)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func validMapping() string {
	m, _ := json.Marshal(map[string]any{
		"sheet":      "Reestr",
		"header_row": 1,
		"columns": map[string]string{
			"case_number": "A", "applicant": "B", "filed_at": "C",
		},
	})
	return string(m)
}

func TestHandle_InvalidPayload(t *testing.T) {
	h := NewHandler(&memObjs{}, &memUpserter{})
	if _, err := h.Handle(context.Background(), queue.Job{Payload: json.RawMessage(`{bad`)}); err == nil {
		t.Fatal("bad JSON must fail")
	}
	if _, err := h.Handle(context.Background(), queue.Job{Payload: json.RawMessage(`{"batch_id":"nope"}`)}); err == nil {
		t.Fatal("bad batch UUID must fail")
	}
}

func TestHandle_BadMapping(t *testing.T) {
	h := NewHandler(&memObjs{}, &memUpserter{})
	payload, _ := json.Marshal(JobPayload{BatchID: uuid.NewString(), ImportID: "imp_1", ObjectKey: "k", Mapping: `{"nope"}`})
	if _, err := h.Handle(context.Background(), queue.Job{Payload: payload}); err == nil {
		t.Fatal("bad mapping must fail")
	}
}

func TestMapRows_HeaderSkipAndLetters(t *testing.T) {
	rows := [][]string{
		{"H1", "H2", "H3"},
		{"FM-1", "Alpha", "2021-01-01"},
		{"FM-2", "Beta", "2021-02-02"},
	}
	var m domain.RegistryMapping
	m.HeaderRow = 1
	m.Columns = map[string]string{"case_number": "A", "applicant": "B", "filed_at": "C"}
	out := mapRows(rows, m)
	if len(out) != 2 {
		t.Fatalf("want 2 data rows, got %d", len(out))
	}
	if out[0].CaseNumber != "FM-1" || out[1].Applicant != "Beta" {
		t.Fatalf("column mapping wrong: %+v", out)
	}
}

func TestHandle_HappyPathUpsertsRows(t *testing.T) {
	xlsx := buildXLSX(t,
		[]string{"Номер", "Заявитель", "Дата"},
		[][]string{
			{"FM-1", "Alpha", "2021-01-01"},
			{"", "NoCase", "2021-01-02"},
			{"FM-2", "Beta", "bad-date"},
		},
	)
	t.Logf("xlsx bytes: %d", len(xlsx))
	objs := &memObjs{files: map[string][]byte{"imports/b/imp_1.xlsx": xlsx}}
	up := &memUpserter{}
	h := NewHandler(objs, up)
	mapping, _ := json.Marshal(map[string]any{
		"sheet": "Reestr", "header_row": 1,
		"columns": map[string]string{"case_number": "A", "applicant_name": "B", "filed_at": "C"},
	})
	var mm domain.RegistryMapping
	_ = json.Unmarshal(mapping, &mm)
	batch := uuid.New()
	payload, _ := json.Marshal(JobPayload{BatchID: batch.String(), ImportID: "imp_1", ObjectKey: "imports/b/imp_1.xlsx", Mapping: string(mapping)})
	commit, err := h.Handle(context.Background(), queue.Job{ID: 7, Payload: payload})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if commit == nil {
		t.Fatal("want commit func")
	}
	// The commit closure needs a pgx.Tx (integration); unit-test the mapped
	// application instead: re-parse and apply with a stub upserter.
	var mm2 domain.RegistryMapping
	_ = json.Unmarshal(mapping, &mm2)
	rawRows2, _ := parseXLSXRows(xlsx, mm2)
	mapped := mapRows(rawRows2, mm2)
	up2 := &memUpserter2{}
	gotUp, gotSkip := applyMapped(context.Background(), nil, mapped, up2)
	if gotUp != 2 || gotSkip != 1 {
		t.Fatalf("want 2 upserts + 1 skip, got %d + %d: %+v", gotUp, gotSkip, up2.rows)
	}
	if up2.rows[0].CaseNumber != "FM-1" || up2.rows[1].CaseNumber != "FM-2" {
		t.Fatalf("wrong rows: %+v", up2.rows)
	}
}
