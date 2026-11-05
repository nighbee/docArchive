// Command bench drives a batch of documents through the real HTTP API of a
// running stack and reports per-stage latency (p50/p95), end-to-end
// docs/hour, pages/s and error counts. Works against cmd/devmock for smoke.
//
// Usage:
//
//	BENCH_LOGIN=admin BENCH_PASSWORD=... go run ./cmd/bench --api http://localhost:8080 --synth 20
//	BENCH_API_KEY=... go run ./cmd/bench --api http://localhost:8080 --docs ./scans --json out.json
//
// Credentials come from the environment only: BENCH_API_KEY (sent as
// "Authorization: ApiKey <key>"), BENCH_TOKEN (bearer), or BENCH_LOGIN +
// BENCH_PASSWORD (POST /auth/login).
//
// Per-stage latency: by default derived from the first time each document
// status is observed while polling (resolution = --poll). With --detail the
// per-document pipeline[].finished_at timestamps are used when the API
// returns them (server-side, exact). A --dsn jobs-table mode is not
// implemented.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const multipartMax = 20 // API limit per multipart request

type config struct {
	API      string
	Docs     string
	Synth    int
	Pages    int
	Poll     time.Duration
	Timeout  time.Duration
	Detail   bool
	JSONOut  string
	TextOnly bool
	Name     string
}

type client struct {
	base  string
	hc    *http.Client
	auth  string
	count *Errors
}

func main() {
	var c config
	flag.StringVar(&c.API, "api", "", "API base URL, e.g. http://localhost:8080 (/api/v1 appended when absent)")
	flag.StringVar(&c.Docs, "docs", "", "directory of pdf/jpg/png/tiff files to upload")
	flag.IntVar(&c.Synth, "synth", 0, "generate N synthetic PDFs instead of --docs")
	flag.IntVar(&c.Pages, "synth-pages", 1, "pages per synthetic PDF")
	flag.DurationVar(&c.Poll, "poll", time.Second, "status poll interval")
	flag.DurationVar(&c.Timeout, "timeout", 15*time.Minute, "give up waiting after this long")
	flag.BoolVar(&c.Detail, "detail", false, "fetch GET /documents/{id} at the end and use pipeline[].finished_at for stage latency")
	flag.StringVar(&c.JSONOut, "json", "", "write the JSON report to this path ('-' for stdout)")
	flag.StringVar(&c.Name, "name", "", "batch name (default bench-<timestamp>)")
	flag.Parse()

	rep, err := run(context.Background(), c)
	if rep != nil {
		fmt.Print(formatText(*rep))
		if c.JSONOut != "" {
			if werr := writeJSON(c.JSONOut, rep); werr != nil {
				fmt.Fprintln(os.Stderr, "json:", werr)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
	if rep != nil && rep.Errors.Total > 0 {
		os.Exit(1)
	}
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if path == "-" {
		_, err = os.Stdout.Write(append(raw, '\n'))
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func loadFiles(c config) ([]synthFile, error) {
	switch {
	case c.Synth > 0:
		out := make([]synthFile, c.Synth)
		for i := range out {
			out[i] = synthPDF(i+1, c.Pages)
		}
		return out, nil
	case c.Docs != "":
		entries, err := os.ReadDir(c.Docs)
		if err != nil {
			return nil, err
		}
		var out []synthFile
		for _, e := range entries {
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if e.IsDir() || !map[string]bool{".pdf": true, ".jpg": true, ".jpeg": true, ".png": true, ".tif": true, ".tiff": true}[ext] {
				continue
			}
			body, err := os.ReadFile(filepath.Join(c.Docs, e.Name()))
			if err != nil {
				return nil, err
			}
			out = append(out, synthFile{Name: e.Name(), Body: body, Pages: 1})
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("no supported files in %s", c.Docs)
		}
		return out, nil
	}
	return nil, errors.New("give --docs DIR or --synth N")
}

func apiBase(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid --api %q", raw)
	}
	p := strings.TrimRight(u.Path, "/")
	if !strings.Contains(p, "/api/") && !strings.HasSuffix(p, "/api") {
		p += "/api/v1"
	}
	u.Path = p
	return u.String(), nil
}

func (cl *client) do(ctx context.Context, method, path string, body io.Reader, ctype string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, cl.base+path, body)
	if err != nil {
		return 0, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if cl.auth != "" {
		req.Header.Set("Authorization", cl.auth)
	}
	resp, err := cl.hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, truncate(string(raw), 200))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s %s: bad JSON: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (cl *client) login(ctx context.Context) error {
	switch {
	case os.Getenv("BENCH_API_KEY") != "":
		cl.auth = "ApiKey " + os.Getenv("BENCH_API_KEY")
	case os.Getenv("BENCH_TOKEN") != "":
		cl.auth = "Bearer " + os.Getenv("BENCH_TOKEN")
	case os.Getenv("BENCH_LOGIN") != "":
		body, _ := json.Marshal(map[string]string{"login": os.Getenv("BENCH_LOGIN"), "password": os.Getenv("BENCH_PASSWORD")})
		var tr struct {
			AccessToken string `json:"access_token"`
		}
		if _, err := cl.do(ctx, http.MethodPost, "/auth/login", bytes.NewReader(body), "application/json", &tr); err != nil {
			return err
		}
		cl.auth = "Bearer " + tr.AccessToken
	default:
		return errors.New("set BENCH_API_KEY, BENCH_TOKEN or BENCH_LOGIN/BENCH_PASSWORD")
	}
	return nil
}

func (cl *client) upload(ctx context.Context, batchID string, files []synthFile) (accepted int, rejected int, err error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, f.Name))
		h.Set("Content-Type", contentType(f.Name))
		w, _ := mw.CreatePart(h)
		_, _ = w.Write(f.Body)
	}
	for _, f := range files {
		_ = mw.WriteField("path", f.Name)
	}
	_ = mw.Close()
	var res struct {
		Accepted int               `json:"accepted"`
		Rejected []json.RawMessage `json:"rejected"`
	}
	if _, err := cl.do(ctx, http.MethodPost, "/batches/"+batchID+"/files", &buf, mw.FormDataContentType(), &res); err != nil {
		return 0, 0, err
	}
	return res.Accepted, len(res.Rejected), nil
}

func contentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".tif", ".tiff":
		return "image/tiff"
	}
	return "application/pdf"
}

type docItem struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	PageCount *int   `json:"page_count"`
}

func (cl *client) listDocs(ctx context.Context, batchID string) ([]docItem, error) {
	var all []docItem
	cursor := ""
	for {
		q := "/documents?limit=200&batch_id=" + url.QueryEscape(batchID)
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		var page struct {
			Items      []docItem `json:"items"`
			NextCursor *string   `json:"next_cursor"`
		}
		if _, err := cl.do(ctx, http.MethodGet, q, nil, "", &page); err != nil {
			return all, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == nil || *page.NextCursor == "" || len(page.Items) == 0 {
			return all, nil
		}
		cursor = *page.NextCursor
	}
}

var terminal = map[string]bool{"in_review": true, "approved": true, "indexed": true, "failed": true}

// statusChain is the canonical order used to turn first-seen times into
// stage durations.
var statusChain = []struct{ status, stage string }{
	{"ocr_done", "upload_to_ocr_done"},
	{"classified", "ocr_done_to_classified"},
	{"extracted", "classified_to_extracted"},
}

type timeline struct {
	seen  map[string]time.Time
	final time.Time
	pages int
	state string
}

func run(ctx context.Context, c config) (*Report, error) {
	base, err := apiBase(c.API)
	if err != nil {
		return nil, err
	}
	files, err := loadFiles(c)
	if err != nil {
		return nil, err
	}
	errs := &Errors{}
	cl := &client{base: base, hc: &http.Client{Timeout: 60 * time.Second}, count: errs}
	if err := cl.login(ctx); err != nil {
		return nil, err
	}
	name := c.Name
	if name == "" {
		name = "bench-" + time.Now().UTC().Format("20060102-150405")
	}
	body, _ := json.Marshal(map[string]any{"name": name})
	var batch struct {
		ID string `json:"id"`
	}
	if _, err := cl.do(ctx, http.MethodPost, "/batches", bytes.NewReader(body), "application/json", &batch); err != nil {
		return nil, err
	}

	rep := &Report{API: base, BatchID: batch.ID, DocsSubmitted: len(files), Stages: map[string]Dist{},
		PollIntervalMS: c.Poll.Milliseconds(), StageSource: "poll", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	note := func(e error) {
		if errs.FirstDetail == "" && e != nil {
			errs.FirstDetail = e.Error()
		}
	}

	start := time.Now()
	for i := 0; i < len(files); i += multipartMax {
		end := i + multipartMax
		if end > len(files) {
			end = len(files)
		}
		acc, rej, err := cl.upload(ctx, batch.ID, files[i:end])
		if err != nil {
			errs.Upload += end - i
			note(err)
			continue
		}
		rep.DocsAccepted += acc
		errs.Rejected += rej
	}
	uploaded := time.Now()
	rep.UploadSeconds = round2(uploaded.Sub(start).Seconds())

	tl := map[string]*timeline{}
	deadline := time.Now().Add(c.Timeout)
	for rep.DocsAccepted > 0 {
		docs, err := cl.listDocs(ctx, batch.ID)
		now := time.Now()
		if err != nil {
			errs.HTTP++
			note(err)
		}
		done := 0
		for _, d := range docs {
			t := tl[d.ID]
			if t == nil {
				t = &timeline{seen: map[string]time.Time{}}
				tl[d.ID] = t
			}
			if _, ok := t.seen[d.Status]; !ok {
				t.seen[d.Status] = now
			}
			if d.PageCount != nil {
				t.pages = *d.PageCount
			}
			t.state = d.Status
			if terminal[d.Status] {
				if t.final.IsZero() {
					t.final = now
				}
				done++
			}
		}
		if done >= rep.DocsAccepted {
			break
		}
		if time.Now().After(deadline) {
			errs.Unfinished = rep.DocsAccepted - done
			note(fmt.Errorf("timeout after %s with %d/%d documents terminal", c.Timeout, done, rep.DocsAccepted))
			break
		}
		select {
		case <-ctx.Done():
			return rep, ctx.Err()
		case <-time.After(c.Poll):
		}
	}

	var lastFinal time.Time
	var e2e []time.Duration
	stages := map[string][]time.Duration{}
	for _, t := range tl {
		if t.state == "failed" {
			errs.FailedDocs++
			continue
		}
		if t.final.IsZero() {
			continue
		}
		rep.DocsCompleted++
		rep.Pages += pagesOr(t.pages, c.Pages, c.Synth > 0)
		if t.final.After(lastFinal) {
			lastFinal = t.final
		}
		e2e = append(e2e, t.final.Sub(uploaded))
		prev := uploaded
		for _, s := range statusChain {
			if at, ok := t.seen[s.status]; ok {
				stages[s.stage] = append(stages[s.stage], at.Sub(prev))
				prev = at
			}
		}
		if at := t.final; !t.seen["extracted"].IsZero() {
			stages["extracted_to_final"] = append(stages["extracted_to_final"], at.Sub(t.seen["extracted"]))
		}
	}
	if c.Detail {
		if src := detailStages(ctx, cl, tl, stages, errs, note); src {
			rep.StageSource = "pipeline.finished_at"
			stages = onlyPipeline(stages)
		}
	}
	for k, v := range stages {
		rep.Stages[k] = summarize(v)
	}
	rep.EndToEnd = summarize(e2e)
	wall := time.Since(start)
	if !lastFinal.IsZero() {
		wall = lastFinal.Sub(start)
	}
	rep.WallSeconds = round2(wall.Seconds())
	rep.DocsPerHour, rep.PagesPerSecond = throughput(rep.DocsCompleted, rep.Pages, wall)
	errs.finalize()
	rep.Errors = *errs
	return rep, nil
}

func pagesOr(api, synthPages int, synth bool) int {
	if api > 0 {
		return api
	}
	if synth {
		return synthPages
	}
	return 1
}

// detailStages fetches each document and derives stage durations from
// pipeline[].finished_at. Returns true when any document carried them.
func detailStages(ctx context.Context, cl *client, tl map[string]*timeline, stages map[string][]time.Duration, errs *Errors, note func(error)) bool {
	ids := make([]string, 0, len(tl))
	for id := range tl {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	used := false
	for _, id := range ids {
		var d struct {
			CreatedAt string `json:"created_at"`
			Pipeline  []struct {
				Step       string  `json:"step"`
				FinishedAt *string `json:"finished_at"`
			} `json:"pipeline"`
		}
		if _, err := cl.do(ctx, http.MethodGet, "/documents/"+id, nil, "", &d); err != nil {
			errs.HTTP++
			note(err)
			continue
		}
		prev, err := time.Parse(time.RFC3339, d.CreatedAt)
		if err != nil {
			continue
		}
		for _, p := range d.Pipeline {
			if p.FinishedAt == nil {
				continue
			}
			at, err := time.Parse(time.RFC3339, *p.FinishedAt)
			if err != nil {
				continue
			}
			stages["pipeline:"+p.Step] = append(stages["pipeline:"+p.Step], at.Sub(prev))
			prev = at
			used = true
		}
	}
	return used
}

func onlyPipeline(in map[string][]time.Duration) map[string][]time.Duration {
	out := map[string][]time.Duration{}
	for k, v := range in {
		if strings.HasPrefix(k, "pipeline:") {
			out[k] = v
		}
	}
	return out
}
