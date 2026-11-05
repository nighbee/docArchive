package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Dist summarises a set of durations in milliseconds.
type Dist struct {
	Count int     `json:"count"`
	P50   float64 `json:"p50_ms"`
	P95   float64 `json:"p95_ms"`
	Max   float64 `json:"max_ms"`
	Mean  float64 `json:"mean_ms"`
}

// percentile returns the p-th percentile (0..100) of values using linear
// interpolation between closest ranks. It does not modify its input and
// returns 0 for an empty slice.
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	if p <= 0 {
		return s[0]
	}
	if p >= 100 {
		return s[len(s)-1]
	}
	rank := p / 100 * float64(len(s)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return s[lo]
	}
	return s[lo] + (s[hi]-s[lo])*(rank-float64(lo))
}

func summarize(ds []time.Duration) Dist {
	if len(ds) == 0 {
		return Dist{}
	}
	ms := make([]float64, len(ds))
	var sum float64
	for i, d := range ds {
		ms[i] = float64(d) / float64(time.Millisecond)
		sum += ms[i]
	}
	return Dist{
		Count: len(ms),
		P50:   round2(percentile(ms, 50)),
		P95:   round2(percentile(ms, 95)),
		Max:   round2(percentile(ms, 100)),
		Mean:  round2(sum / float64(len(ms))),
	}
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// Errors groups failure counts.
type Errors struct {
	Upload      int    `json:"upload"`      // failed upload requests
	Rejected    int    `json:"rejected"`    // files rejected by the API
	HTTP        int    `json:"http"`        // non-2xx / transport errors while polling
	FailedDocs  int    `json:"failed_docs"` // documents that ended in status failed
	Unfinished  int    `json:"unfinished"`  // documents not terminal at timeout
	Total       int    `json:"total"`       // sum of the above
	FirstDetail string `json:"first_detail,omitempty"`
}

func (e *Errors) finalize() { e.Total = e.Upload + e.Rejected + e.HTTP + e.FailedDocs + e.Unfinished }

// Report is the machine-readable bench result.
type Report struct {
	API            string          `json:"api"`
	BatchID        string          `json:"batch_id"`
	DocsSubmitted  int             `json:"docs_submitted"`
	DocsAccepted   int             `json:"docs_accepted"`
	DocsCompleted  int             `json:"docs_completed"`
	Pages          int             `json:"pages"`
	WallSeconds    float64         `json:"wall_seconds"`
	UploadSeconds  float64         `json:"upload_seconds"`
	DocsPerHour    float64         `json:"docs_per_hour"`
	PagesPerSecond float64         `json:"pages_per_second"`
	EndToEnd       Dist            `json:"end_to_end"`
	Stages         map[string]Dist `json:"stages"`
	StageSource    string          `json:"stage_source"`
	PollIntervalMS int64           `json:"poll_interval_ms"`
	Errors         Errors          `json:"errors"`
	CreatedAt      string          `json:"created_at"`
}

// stageOrder fixes the text output order of known stages.
var stageOrder = []string{"upload_to_ocr_done", "ocr_done_to_classified", "classified_to_extracted", "extracted_to_final",
	"pipeline:preprocess", "pipeline:ocr", "pipeline:classify", "pipeline:extract"}

func throughput(completed, pages int, wall time.Duration) (docsPerHour, pagesPerSec float64) {
	if wall <= 0 {
		return 0, 0
	}
	s := wall.Seconds()
	return round2(float64(completed) * 3600 / s), round2(float64(pages) / s)
}

// formatText renders the report for humans.
func formatText(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "bench: %s batch=%s\n", r.API, r.BatchID)
	fmt.Fprintf(&b, "  docs: submitted=%d accepted=%d completed=%d pages=%d\n", r.DocsSubmitted, r.DocsAccepted, r.DocsCompleted, r.Pages)
	fmt.Fprintf(&b, "  wall=%.1fs upload=%.1fs  docs/hour=%.1f  pages/s=%.2f\n", r.WallSeconds, r.UploadSeconds, r.DocsPerHour, r.PagesPerSecond)
	fmt.Fprintf(&b, "  errors: total=%d upload=%d rejected=%d http=%d failed_docs=%d unfinished=%d\n",
		r.Errors.Total, r.Errors.Upload, r.Errors.Rejected, r.Errors.HTTP, r.Errors.FailedDocs, r.Errors.Unfinished)
	fmt.Fprintf(&b, "  latency (ms) [stages from %s, poll=%dms]\n", r.StageSource, r.PollIntervalMS)
	fmt.Fprintf(&b, "    %-26s %6s %10s %10s %10s\n", "stage", "n", "p50", "p95", "max")
	row := func(name string, d Dist) {
		fmt.Fprintf(&b, "    %-26s %6d %10.1f %10.1f %10.1f\n", name, d.Count, d.P50, d.P95, d.Max)
	}
	seen := map[string]bool{}
	for _, n := range stageOrder {
		if d, ok := r.Stages[n]; ok {
			row(n, d)
			seen[n] = true
		}
	}
	var rest []string
	for n := range r.Stages {
		if !seen[n] {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	for _, n := range rest {
		row(n, r.Stages[n])
	}
	row("end_to_end", r.EndToEnd)
	return b.String()
}
