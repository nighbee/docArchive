package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPercentile(t *testing.T) {
	v := []float64{50, 10, 40, 20, 30}
	cases := []struct{ p, want float64 }{{0, 10}, {50, 30}, {100, 50}, {25, 20}, {95, 48}, {90, 46}}
	for _, c := range cases {
		if got := percentile(v, c.p); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("p%v=%v want %v", c.p, got, c.want)
		}
	}
	if percentile(nil, 50) != 0 {
		t.Error("empty must be 0")
	}
	if percentile([]float64{7}, 95) != 7 {
		t.Error("single")
	}
	if v[0] != 50 {
		t.Error("input mutated")
	}
}

func TestSummarizeAndThroughput(t *testing.T) {
	d := summarize([]time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 300 * time.Millisecond})
	if d.Count != 3 || d.P50 != 200 || d.Max != 300 || d.Mean != 200 || d.P95 != 290 {
		t.Fatalf("%+v", d)
	}
	dph, pps := throughput(30, 90, 60*time.Second)
	if dph != 1800 || pps != 1.5 {
		t.Fatalf("%v %v", dph, pps)
	}
	if a, b := throughput(1, 1, 0); a != 0 || b != 0 {
		t.Fatal("zero wall")
	}
}

func TestFormatText(t *testing.T) {
	r := Report{API: "http://x/api/v1", BatchID: "b1", DocsSubmitted: 2, DocsAccepted: 2, DocsCompleted: 2, Pages: 4,
		WallSeconds: 10, DocsPerHour: 720, PagesPerSecond: 0.4, StageSource: "poll", PollIntervalMS: 500,
		Stages:   map[string]Dist{"ocr_done_to_classified": {Count: 2, P50: 5, P95: 9, Max: 9}, "upload_to_ocr_done": {Count: 2, P50: 1, P95: 2, Max: 2}},
		EndToEnd: Dist{Count: 2, P50: 100, P95: 190, Max: 190}}
	out := formatText(r)
	for _, w := range []string{"docs/hour=720.0", "pages/s=0.40", "end_to_end", "errors: total=0"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
	if strings.Index(out, "upload_to_ocr_done") > strings.Index(out, "ocr_done_to_classified") {
		t.Error("stage order")
	}
}

func TestSynthPDF(t *testing.T) {
	a, b := synthPDF(1, 3), synthPDF(2, 3)
	if string(a.Body) == string(b.Body) {
		t.Fatal("must differ")
	}
	if !strings.HasPrefix(string(a.Body), "%PDF-1.4") || !strings.HasSuffix(string(a.Body), "%%EOF\n") || a.Pages != 3 {
		t.Fatal("not a pdf")
	}
	if strings.Count(string(a.Body), "/Type /Page ") != 3 {
		t.Fatal("page count")
	}
}

func TestAPIBase(t *testing.T) {
	for in, want := range map[string]string{
		"http://h:8080":         "http://h:8080/api/v1",
		"http://h:8080/":        "http://h:8080/api/v1",
		"http://h:8080/api/v1/": "http://h:8080/api/v1",
	} {
		if got, err := apiBase(in); err != nil || got != want {
			t.Errorf("%s -> %s %v", in, got, err)
		}
	}
	if _, err := apiBase("nohost"); err == nil {
		t.Error("want error")
	}
}

// fakeAPI advances every document one status per list call.
func fakeAPI(t *testing.T) *httptest.Server {
	var mu sync.Mutex
	var n int
	chain := []string{"uploaded", "ocr_done", "classified", "extracted", "in_review"}
	step := 0
	mux := http.NewServeMux()
	js := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) { js(w, 200, map[string]any{"access_token": "tok"}) })
	mux.HandleFunc("/api/v1/batches", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			js(w, 401, map[string]any{})
			return
		}
		js(w, 201, map[string]any{"id": "batch-1"})
	})
	mux.HandleFunc("/api/v1/batches/batch-1/files", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			js(w, 400, map[string]any{})
			return
		}
		mu.Lock()
		n += len(r.MultipartForm.File["file"])
		mu.Unlock()
		js(w, 202, map[string]any{"accepted": len(r.MultipartForm.File["file"]), "rejected": []any{}})
	})
	mux.HandleFunc("/api/v1/documents", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		st := chain[step]
		if step < len(chain)-1 {
			step++
		}
		items := []map[string]any{}
		for i := 0; i < n; i++ {
			items = append(items, map[string]any{"id": "d" + string(rune('a'+i%26)) + string(rune('a'+i/26)), "status": st, "page_count": 2})
		}
		js(w, 200, map[string]any{"items": items, "next_cursor": nil})
	})
	return httptest.NewServer(mux)
}

func TestRunAgainstFakeAPI(t *testing.T) {
	srv := fakeAPI(t)
	defer srv.Close()
	t.Setenv("BENCH_LOGIN", "u")
	t.Setenv("BENCH_PASSWORD", "p")
	t.Setenv("BENCH_API_KEY", "")
	t.Setenv("BENCH_TOKEN", "")
	rep, err := run(context.Background(), config{API: srv.URL, Synth: 45, Pages: 2, Poll: 5 * time.Millisecond, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if rep.DocsAccepted != 45 || rep.DocsCompleted != 45 || rep.Errors.Total != 0 {
		t.Fatalf("%+v", rep)
	}
	if rep.Pages != 90 || rep.DocsPerHour <= 0 || rep.PagesPerSecond <= 0 {
		t.Fatalf("throughput %+v", rep)
	}
	for _, s := range []string{"upload_to_ocr_done", "ocr_done_to_classified", "classified_to_extracted", "extracted_to_final"} {
		if rep.Stages[s].Count != 45 {
			t.Errorf("stage %s: %+v", s, rep.Stages[s])
		}
	}
	if raw, err := json.Marshal(rep); err != nil || !strings.Contains(string(raw), `"docs_per_hour"`) {
		t.Fatal("json")
	}
}

func TestRunNeedsCredentialsAndInput(t *testing.T) {
	t.Setenv("BENCH_LOGIN", "")
	t.Setenv("BENCH_API_KEY", "")
	t.Setenv("BENCH_TOKEN", "")
	if _, err := run(context.Background(), config{API: "http://127.0.0.1:1", Synth: 1}); err == nil {
		t.Fatal("want credentials error")
	}
	if _, err := run(context.Background(), config{API: "http://127.0.0.1:1"}); err == nil {
		t.Fatal("want input error")
	}
}
