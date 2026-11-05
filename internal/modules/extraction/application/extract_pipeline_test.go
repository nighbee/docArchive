// Package application tests the WP-B extraction pipeline: fuzzy grounding
// with value/page checks, page-aware chunking, bounded parallel chunk calls
// with a deterministic merge, and the merged classify+extract path, using
// in-memory fakes for the LLM, reader, store and transaction.
package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"docarchive/internal/modules/extraction/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// --- fakes ---

type fakeReader struct {
	text   string
	schema Schema
}

func (r fakeReader) OCRText(context.Context, uuid.UUID) (string, error) { return r.text, nil }
func (r fakeReader) ActiveSchema(context.Context) (Schema, error)       { return r.schema, nil }
func (r fakeReader) SchemaByID(context.Context, uuid.UUID) (Schema, error) {
	return r.schema, nil
}

// fakePageReader also implements PageTextReader.
type fakePageReader struct {
	fakeReader
	pages []domain.PageText
}

func (r fakePageReader) OCRPages(context.Context, uuid.UUID) ([]domain.PageText, error) {
	return r.pages, nil
}

type fakeLLM struct {
	reply    func(req ChatRequest) (string, error)
	calls    atomic.Int32
	inFlight atomic.Int32
	maxSeen  atomic.Int32
	mu       sync.Mutex
	systems  []string
}

func (l *fakeLLM) Complete(_ context.Context, req ChatRequest) (string, string, int, int, error) {
	l.calls.Add(1)
	n := l.inFlight.Add(1)
	defer l.inFlight.Add(-1)
	for {
		m := l.maxSeen.Load()
		if n <= m || l.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	l.mu.Lock()
	l.systems = append(l.systems, req.System)
	l.mu.Unlock()
	content, err := l.reply(req)
	return content, "mock-model", 10, 5, err
}

type fakeStore struct {
	mu          sync.Mutex
	docType     string
	docTypeConf float64
	statuses    []string
	rows        []ExtractionRow
	tasks       []ReviewTaskRow
}

func (s *fakeStore) SetDocType(_ context.Context, _ postgres.Querier, _ uuid.UUID, t string, c float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.docType, s.docTypeConf = t, c
	return nil
}

func (s *fakeStore) SetStatus(_ context.Context, _ postgres.Querier, _ uuid.UUID, from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statuses = append(s.statuses, from+"->"+to)
	return nil
}

func (s *fakeStore) UpsertExtraction(_ context.Context, _ postgres.Querier, row ExtractionRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, row)
	return nil
}

func (s *fakeStore) CreateReviewTask(_ context.Context, _ postgres.Querier, t ReviewTaskRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks = append(s.tasks, t)
	return nil
}

var fixedExtractionID = uuid.MustParse("11111111-2222-3333-4444-555555555555")

// fakeTx records enqueued job kinds and answers the extraction id lookup.
type fakeTx struct {
	enqueued []string
}

func (t *fakeTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "INSERT INTO jobs") && len(args) > 0 {
		t.enqueued = append(t.enqueued, fmt.Sprint(args[0]))
	}
	return pgconn.NewCommandTag("SELECT 1"), nil
}
func (t *fakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("not used")
}
func (t *fakeTx) QueryRow(context.Context, string, ...any) pgx.Row { return idRow{} }
func (t *fakeTx) Commit(context.Context) error                     { return nil }
func (t *fakeTx) Rollback(context.Context) error                   { return nil }

type idRow struct{}

func (idRow) Scan(dest ...any) error {
	*(dest[0].(*uuid.UUID)) = fixedExtractionID
	return nil
}

func jobFor(docID uuid.UUID) queue.Job {
	b, _ := json.Marshal(JobPayload{DocumentID: docID.String(), TraceID: "t-1"})
	return queue.Job{Payload: b}
}

func runCommit(t *testing.T, c queue.Commit) *fakeTx {
	t.Helper()
	tx := &fakeTx{}
	if err := c(context.Background(), tx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	return tx
}

// --- fuzzy grounding in validateChunkDoc ---

func TestValidateChunkDocGrounding(t *testing.T) {
	pages := []domain.PageText{
		{PageNo: 1, Text: "Обращение № 1245/21\nот 15.01.2026 г."},
		{PageNo: 2, Text: "ТОО «Пример», БИН 123456789013\nзаключило договор поставки"},
	}
	doc := docText{full: domain.JoinPages(pages), pages: pages}
	schema := testSchema()
	tests := []struct {
		name       string
		field      string
		raw        string
		wantStatus string
		wantConf   float64
		wantPage   int
		wantQuote  string
	}{
		{
			name: "OCR typo in quote accepted", field: "case_number",
			raw:        `{"value":"1245/21","confidence":0.9,"page_no":1,"quote":"Обрашение № 1245/21"}`,
			wantStatus: domain.StatusExtracted, wantConf: 0.9, wantPage: 1, wantQuote: "Обращение № 1245/21",
		},
		{
			name: "latin look-alikes accepted", field: "applicant_bin",
			raw:        `{"value":"123456789013","confidence":0.95,"page_no":2,"quote":"TOO «Пpимep», БИH 123456789013"}`,
			wantStatus: domain.StatusExtracted, wantConf: 0.95, wantPage: 2, wantQuote: "ТОО «Пример», БИН 123456789013",
		},
		{
			name: "hallucinated quote rejected", field: "contract_subject",
			raw:        `{"value":"аренда","confidence":0.9,"page_no":2,"quote":"договор аренды нежилого помещения"}`,
			wantStatus: domain.StatusLowConf, wantConf: 0, wantPage: 2,
		},
		{
			name: "value not in quote rejected", field: "applicant_bin",
			raw:        `{"value":"123456789098","confidence":0.95,"page_no":2,"quote":"ТОО «Пример», БИН 123456789013"}`,
			wantStatus: domain.StatusLowConf, wantConf: 0, wantPage: 2,
		},
		{
			name: "date supported in another format", field: "contract_date",
			raw:        `{"value":"2026-01-15","confidence":0.9,"page_no":1,"quote":"от 15.01.2026 г."}`,
			wantStatus: domain.StatusExtracted, wantConf: 0.9, wantPage: 1,
		},
		{
			name: "date not supported", field: "contract_date",
			raw:        `{"value":"2026-02-15","confidence":0.9,"page_no":1,"quote":"от 15.01.2026 г."}`,
			wantStatus: domain.StatusLowConf, wantConf: 0, wantPage: 1,
		},
		{
			name: "wrong page lowers confidence and points at real page", field: "applicant",
			raw:        `{"value":"ТОО «Пример»","confidence":0.9,"page_no":1,"quote":"ТОО «Пример»"}`,
			wantStatus: domain.StatusLowConf, wantConf: 0.45, wantPage: 2, wantQuote: "ТОО «Пример»",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := validateChunkDoc(`{"`+tt.field+`":`+tt.raw+`}`, doc, schema, domain.DefaultGroundingMinRatio)
			f, ok := got[tt.field]
			if !ok {
				t.Fatalf("field %q missing: %v", tt.field, got)
			}
			if f.Status != tt.wantStatus || f.Confidence != tt.wantConf {
				t.Fatalf("status/conf = %s/%v, want %s/%v", f.Status, f.Confidence, tt.wantStatus, tt.wantConf)
			}
			if f.Source == nil || f.Source.PageNo != tt.wantPage {
				t.Fatalf("source = %+v, want page %d", f.Source, tt.wantPage)
			}
			if tt.wantQuote != "" && f.Source.Quote != tt.wantQuote {
				t.Fatalf("source quote = %q, want OCR span %q", f.Source.Quote, tt.wantQuote)
			}
		})
	}
}

func TestValidateChunkDocTextOnlySkipsPageCheck(t *testing.T) {
	got := validateChunk(`{"applicant":{"value":"ТОО «Пример»","confidence":0.9,"page_no":7,"quote":"ТОО «Пример»"}}`,
		"Обращение\nТОО «Пример»", testSchema())
	f := got["applicant"]
	if f.Status != domain.StatusExtracted || f.Confidence != 0.9 || f.Source.PageNo != 7 {
		t.Fatalf("without page text the page claim stands: %+v %+v", f, f.Source)
	}
}

func TestValidateChunkDocRatioConfigurable(t *testing.T) {
	doc := docText{full: "заключен договор поставки товара"}
	raw := `{"contract_subject":{"value":"поставка","confidence":0.9,"page_no":1,"quote":"заключен догавор паставки товара"}}`
	if f := validateChunkDoc(raw, doc, testSchema(), 0.99)["contract_subject"]; f.Status != domain.StatusLowConf {
		t.Fatalf("ratio 0.99 must reject two typos: %+v", f)
	}
	if f := validateChunkDoc(raw, doc, testSchema(), 0.9)["contract_subject"]; f.Status != domain.StatusExtracted {
		t.Fatalf("ratio 0.9 must accept two typos in 32 runes: %+v", f)
	}
}

// --- chunking ---

func TestChunkPages(t *testing.T) {
	pages := []domain.PageText{
		{PageNo: 1, Text: strings.Repeat("а", 1000)},
		{PageNo: 2, Text: "   "}, // blank: dropped
		{PageNo: 3, Text: strings.Repeat("б", 1000)},
		{PageNo: 4, Text: strings.Repeat("в", 1000)},
	}
	chunks := chunkPages(pages, 4500)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2 (pages 1+3, then 4)", len(chunks))
	}
	if chunks[0].firstPage != 1 || chunks[0].lastPage != 3 || chunks[1].firstPage != 4 {
		t.Fatalf("page ranges wrong: %+v / %+v", chunks[0].firstPage, chunks[1])
	}
	if !strings.Contains(chunks[0].text, "=== page 1 ===") || !strings.Contains(chunks[0].text, "=== page 3 ===") ||
		strings.Contains(chunks[0].text, "=== page 2 ===") {
		t.Fatalf("markers wrong in chunk 0: %.80q", chunks[0].text)
	}
	for _, c := range chunks {
		if len(c.text) > 4500 {
			t.Fatalf("chunk exceeds budget: %d", len(c.text))
		}
	}
}

func TestChunkPagesSplitsOversizedPageOnParagraphs(t *testing.T) {
	para := strings.Repeat("слово ", 300) // ~3.3 KB of Cyrillic
	page := para + "\n\n" + para + "\n\n" + para
	chunks := chunkPages([]domain.PageText{{PageNo: 5, Text: page}}, 4000)
	if len(chunks) != 3 {
		t.Fatalf("chunks = %d, want 3 (one per paragraph)", len(chunks))
	}
	for _, c := range chunks {
		if len(c.text) > 4000 || !utf8.ValidString(c.text) || !strings.HasPrefix(c.text, "=== page 5 ===\n") {
			t.Fatalf("bad chunk: len=%d valid=%v prefix=%.20q", len(c.text), utf8.ValidString(c.text), c.text)
		}
		if c.firstPage != 5 || c.lastPage != 5 {
			t.Fatalf("page range wrong: %+v", c)
		}
	}
}

func TestChunkPagesHardSplitIsRuneSafe(t *testing.T) {
	line := strings.Repeat("ж", 5000) // 10 KB, no paragraph or line breaks
	chunks := chunkPages([]domain.PageText{{PageNo: 1, Text: line}}, 3001)
	total := 0
	for _, c := range chunks {
		if !utf8.ValidString(c.text) || len(c.text) > 3001 {
			t.Fatalf("invalid chunk len=%d", len(c.text))
		}
		total += utf8.RuneCountInString(strings.TrimPrefix(c.text, "=== page 1 ===\n"))
	}
	if total != 5000 {
		t.Fatalf("runes covered = %d, want 5000", total)
	}
}

func TestChunkDocFallsBackToFixedWindow(t *testing.T) {
	doc := docText{full: strings.Repeat("x", chunkSize+1)}
	chunks := chunkDoc(doc)
	if len(chunks) != 2 || len(chunks[0].text) != chunkSize {
		t.Fatalf("fallback must use chunkText: %d chunks", len(chunks))
	}
	if got := chunkPages(nil, chunkSize); len(got) != 1 || got[0].text != "" {
		t.Fatalf("no pages must yield one empty chunk, got %+v", got)
	}
}

func TestScopeForLimitsGroundingToChunk(t *testing.T) {
	pages := []domain.PageText{{PageNo: 1, Text: "первая страница"}, {PageNo: 2, Text: "вторая страница"}, {PageNo: 3, Text: "третья страница"}}
	doc := docText{full: domain.JoinPages(pages), pages: pages}
	sc := scopeFor(doc, textChunk{firstPage: 2, lastPage: 3})
	if len(sc.pages) != 2 || sc.full != "вторая страница\nтретья страница" {
		t.Fatalf("scope = %+v", sc)
	}
	// A quote from a page the chunk did not contain cannot ground.
	got := validateChunkDoc(`{"x":{"value":"a","confidence":0.9,"page_no":1,"quote":"первая страница"}}`, sc, testSchema(), 0.9)
	if got["x"].Status != domain.StatusLowConf || got["x"].Confidence != 0 {
		t.Fatalf("quote outside the chunk must not ground: %+v", got["x"])
	}
	if fb := scopeFor(docText{full: "весь текст"}, textChunk{text: "текст"}); fb.full != "текст" || fb.pages != nil {
		t.Fatalf("fallback scope must be the chunk text: %+v", fb)
	}
}

// --- parallel chunks ---

var chunkNoRe = regexp.MustCompile(`OCR text chunk (\d+)/(\d+)`)

func manyPages(n int) []domain.PageText {
	pages := make([]domain.PageText, n)
	for i := range pages {
		pages[i] = domain.PageText{PageNo: i + 1, Text: fmt.Sprintf("Страница %d. ТОО «Вариант %d» заключило договор.\n", i+1, i+1) + strings.Repeat("текст ", 450)}
	}
	return pages
}

func TestExtractParallelChunksDeterministic(t *testing.T) {
	pages := manyPages(8) // ~5.5 KB each → 8 chunks
	if n := len(chunkPages(pages, chunkSize)); n != 8 {
		t.Fatalf("fixture must give 8 chunks, got %d", n)
	}
	schema := testSchema()
	schema.ID = uuid.New()
	reader := fakePageReader{fakeReader: fakeReader{schema: schema}, pages: pages}

	var want map[string]domain.FieldValue
	for run := 0; run < 15; run++ {
		llm := &fakeLLM{reply: func(req ChatRequest) (string, error) {
			m := chunkNoRe.FindStringSubmatch(req.User)
			i, _ := strconv.Atoi(m[1])
			time.Sleep(time.Duration(5+rand.Intn(15)) * time.Millisecond) //nolint:gosec // test jitter
			// Every chunk reports the same confidence: the tie must resolve
			// to the earliest chunk, whatever order calls finish in.
			return fmt.Sprintf(`{"applicant":{"value":"ТОО «Вариант %d»","confidence":0.9,"page_no":%d,"quote":"ТОО «Вариант %d»"}}`, i, i, i), nil
		}}
		store := &fakeStore{}
		svc := NewExtractService(reader, llm, store, nil, 0.8, WithChunkConcurrency(4))
		commit, err := svc.Handle(context.Background(), jobFor(uuid.New()))
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		runCommit(t, commit)
		if got := llm.calls.Load(); got != 8 {
			t.Fatalf("LLM calls = %d, want 8", got)
		}
		if m := llm.maxSeen.Load(); m > 4 || m < 2 {
			t.Fatalf("max in-flight = %d, want 2..4", m)
		}
		row := store.rows[0]
		if row.PromptTokens != 80 || row.CompletionTokens != 40 || row.Model != "mock-model" {
			t.Fatalf("token/model aggregation wrong: %+v", row)
		}
		if got := row.Fields["applicant"].Value; got != "ТОО «Вариант 1»" {
			t.Fatalf("run %d: winner = %v, want chunk 1's value", run, got)
		}
		if want == nil {
			want = row.Fields
		} else if !reflect.DeepEqual(want, row.Fields) {
			t.Fatalf("run %d: merged fields differ between runs", run)
		}
	}
}

func TestExtractParallelChunkErrorReported(t *testing.T) {
	pages := manyPages(6)
	reader := fakePageReader{fakeReader: fakeReader{schema: testSchema()}, pages: pages}
	boom := errors.New("llm unavailable")
	llm := &fakeLLM{reply: func(req ChatRequest) (string, error) {
		if strings.Contains(req.User, "OCR text chunk 3/") {
			return "", boom
		}
		time.Sleep(5 * time.Millisecond)
		return `{}`, nil
	}}
	svc := NewExtractService(reader, llm, &fakeStore{}, nil, 0.8, WithChunkConcurrency(3))
	if _, err := svc.Handle(context.Background(), jobFor(uuid.New())); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the chunk failure", err)
	}
}

func TestExtractOptions(t *testing.T) {
	s := NewExtractService(fakeReader{}, nil, nil, nil, 0.8)
	if s.concurrency != DefaultChunkConcurrency || s.minRatio != domain.DefaultGroundingMinRatio {
		t.Fatalf("defaults wrong: %d %v", s.concurrency, s.minRatio)
	}
	s = NewExtractService(fakeReader{}, nil, nil, nil, 0.8, WithChunkConcurrency(0), WithGroundingMinRatio(1.5))
	if s.concurrency != DefaultChunkConcurrency || s.minRatio != domain.DefaultGroundingMinRatio {
		t.Fatalf("invalid options must keep defaults: %d %v", s.concurrency, s.minRatio)
	}
	s = NewExtractService(fakeReader{}, nil, nil, nil, 0.8, WithChunkConcurrency(2), WithGroundingMinRatio(0.85))
	if s.concurrency != 2 || s.minRatio != 0.85 {
		t.Fatalf("options not applied: %d %v", s.concurrency, s.minRatio)
	}
}

// --- merged classify + extract ---

type mergeFixture struct {
	name     string
	pages    []domain.PageText
	classify string // classify reply (two-step)
	fields   string // extract reply / merged "fields"
}

func mergeFixtures() []mergeFixture {
	pages := []domain.PageText{
		{PageNo: 1, Text: "Обращение № 1245/21\nТОО «Пример», БИН 123456789013"},
		{PageNo: 2, Text: "Договор № К-42 от 15.01.2026 г.\nРешение: признать обстоятельства форс-мажорными"},
	}
	return []mergeFixture{
		{
			name: "auto-approved", pages: pages,
			classify: `{"doc_type":"conclusion","confidence":0.92}`,
			fields: `{"applicant":{"value":"ТОО «Пример»","confidence":0.95,"page_no":1,"quote":"ТОО «Пример»"},` +
				`"contract_date":{"value":"2026-01-15","confidence":0.93,"page_no":2,"quote":"от 15.01.2026 г."}}`,
		},
		{
			name: "review with wrong page and missing field", pages: pages,
			classify: `{"doc_type":"invoice","confidence":0.7}`, // unknown type → other/0
			fields:   `{"applicant":{"value":"ТОО «Пример»","confidence":0.95,"page_no":2,"quote":"ТОО «Пример»"}}`,
		},
	}
}

type pipelineResult struct {
	docType  string
	docConf  float64
	statuses []string
	row      ExtractionRow
	tasks    []ReviewTaskRow
	linkCase bool
}

func TestMergedClassifyExtractEqualsTwoStep(t *testing.T) {
	for _, fx := range mergeFixtures() {
		t.Run(fx.name, func(t *testing.T) {
			schema := testSchema()
			schema.ID = uuid.New()
			reader := fakePageReader{fakeReader: fakeReader{schema: schema}, pages: fx.pages}
			docID := uuid.New()

			// Two-step: classify job, then extract job.
			two := &fakeStore{}
			llm2 := &fakeLLM{reply: func(req ChatRequest) (string, error) {
				if req.System == classifySystem {
					return fx.classify, nil
				}
				return fx.fields, nil
			}}
			ex2 := NewExtractService(reader, llm2, two, nil, 0.85)
			c, err := NewClassifyService(reader, llm2, two).Handle(context.Background(), jobFor(docID))
			if err != nil {
				t.Fatal(err)
			}
			tx := runCommit(t, c)
			if len(tx.enqueued) != 1 || tx.enqueued[0] != string(queue.KindExtract) {
				t.Fatalf("two-step classify must enqueue extract, got %v", tx.enqueued)
			}
			c, err = ex2.Handle(context.Background(), jobFor(docID))
			if err != nil {
				t.Fatal(err)
			}
			tx2 := runCommit(t, c)

			// Merged: one classify job, one LLM call.
			one := &fakeStore{}
			var cls classifyOutput
			_ = json.Unmarshal([]byte(fx.classify), &cls)
			mergedReply := fmt.Sprintf(`{"doc_type":%q,"confidence":%v,"fields":%s}`, cls.DocType, cls.Confidence, fx.fields)
			llm1 := &fakeLLM{reply: func(req ChatRequest) (string, error) {
				if req.System != mergedSystem {
					t.Errorf("unexpected system prompt on merged path")
				}
				return mergedReply, nil
			}}
			ex1 := NewExtractService(reader, llm1, one, nil, 0.85)
			c, err = NewClassifyService(reader, llm1, one, WithMergedExtract(ex1)).Handle(context.Background(), jobFor(docID))
			if err != nil {
				t.Fatal(err)
			}
			tx1 := runCommit(t, c)
			if llm1.calls.Load() != 1 || llm2.calls.Load() != 2 {
				t.Fatalf("calls merged=%d two-step=%d, want 1 and 2", llm1.calls.Load(), llm2.calls.Load())
			}

			res := func(s *fakeStore, enq []string) pipelineResult {
				row := s.rows[0]
				row.PromptTokens, row.CompletionTokens = 0, 0 // one call vs two
				link := false
				for _, k := range enq {
					link = link || k == string(queue.KindLinkCase)
				}
				return pipelineResult{docType: s.docType, docConf: s.docTypeConf, statuses: s.statuses, row: row, tasks: s.tasks, linkCase: link}
			}
			a, b := res(two, tx2.enqueued), res(one, tx1.enqueued)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("merged != two-step\n two-step: %+v\n merged:   %+v", a, b)
			}
			for _, k := range tx1.enqueued {
				if k == string(queue.KindExtract) {
					t.Fatal("merged path must not enqueue a separate extract job")
				}
			}
		})
	}
}

func TestMergedFallsBackOnUnparseableReply(t *testing.T) {
	fx := mergeFixtures()[0]
	schema := testSchema()
	reader := fakePageReader{fakeReader: fakeReader{schema: schema}, pages: fx.pages}
	store := &fakeStore{}
	llm := &fakeLLM{reply: func(req ChatRequest) (string, error) {
		if req.System == mergedSystem {
			return `{"fields":`, nil // truncated
		}
		return fx.classify, nil
	}}
	ex := NewExtractService(reader, llm, store, nil, 0.85)
	c, err := NewClassifyService(reader, llm, store, WithMergedExtract(ex)).Handle(context.Background(), jobFor(uuid.New()))
	if err != nil {
		t.Fatal(err)
	}
	tx := runCommit(t, c)
	if llm.calls.Load() != 2 || store.docType != "conclusion" || len(store.rows) != 0 {
		t.Fatalf("fallback must classify only: calls=%d type=%s rows=%d", llm.calls.Load(), store.docType, len(store.rows))
	}
	if len(tx.enqueued) != 1 || tx.enqueued[0] != string(queue.KindExtract) {
		t.Fatalf("fallback must enqueue extract, got %v", tx.enqueued)
	}
}

func TestMergedSkippedForMultiChunkDocuments(t *testing.T) {
	reader := fakePageReader{fakeReader: fakeReader{schema: testSchema()}, pages: manyPages(3)}
	store := &fakeStore{}
	llm := &fakeLLM{reply: func(ChatRequest) (string, error) { return `{"doc_type":"contract","confidence":0.9}`, nil }}
	ex := NewExtractService(reader, llm, store, nil, 0.85)
	c, err := NewClassifyService(reader, llm, store, WithMergedExtract(ex)).Handle(context.Background(), jobFor(uuid.New()))
	if err != nil {
		t.Fatal(err)
	}
	tx := runCommit(t, c)
	if llm.calls.Load() != 1 || llm.systems[0] != classifySystem {
		t.Fatalf("multi-chunk docs must take the classify-only call, systems=%v", llm.systems)
	}
	if len(tx.enqueued) != 1 || tx.enqueued[0] != string(queue.KindExtract) {
		t.Fatalf("must enqueue extract, got %v", tx.enqueued)
	}
}

func TestClassifyWithoutPageReaderUsesOCRText(t *testing.T) {
	reader := fakeReader{text: "договор поставки", schema: testSchema()}
	llm := &fakeLLM{reply: func(req ChatRequest) (string, error) {
		if !strings.Contains(req.User, "договор поставки") {
			t.Errorf("classify prompt must carry OCR text")
		}
		return `{"doc_type":"contract","confidence":0.8}`, nil
	}}
	store := &fakeStore{}
	c, err := NewClassifyService(reader, llm, store).Handle(context.Background(), jobFor(uuid.New()))
	if err != nil {
		t.Fatal(err)
	}
	runCommit(t, c)
	if store.docType != "contract" || store.docTypeConf != 0.8 {
		t.Fatalf("got %s/%v", store.docType, store.docTypeConf)
	}
}
