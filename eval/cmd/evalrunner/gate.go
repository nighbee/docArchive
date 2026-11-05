package main

import (
	"fmt"
	"strings"
)

// Violation is one failed gate check.
type Violation struct {
	Metric   string  `json:"metric"`
	Baseline float64 `json:"baseline"`
	Current  float64 `json:"current"`
	DeltaPts float64 `json:"delta_pts"`
	Allowed  float64 `json:"allowed_pts"`
	Reason   string  `json:"reason"`
}

// GateOptions configures the regression gate.
type GateOptions struct {
	// MaxDropPts is the allowed worsening of a key metric in percentage points.
	MaxDropPts float64
	// MinPrecision is a hard floor for auto-approved precision (0..1); 0 disables.
	MinPrecision float64
}

type metric struct {
	name   string
	value  float64
	higher bool // higher is better
	ok     bool // enough data to compare
}

func keyMetrics(r report) []metric {
	ms := []metric{
		{"accuracy", r.Accuracy, true, r.Counts.LabeledFields > 0},
		{"auto_approved_precision", r.AutoApprovedPrecision, true, r.Counts.AutoApproved > 0},
		{"review_rate", r.ReviewRate, false, r.Counts.Predicted > 0},
		{"hallucination_rate", r.HallucinationRate, false, r.Counts.GroundedChecked > 0},
	}
	for _, f := range r.Fields {
		ms = append(ms, metric{"field:" + f.Name, f.Accuracy, true, f.Total > 0})
	}
	return ms
}

// evaluateGate compares cur with base (nil: only MinPrecision is checked).
// A key metric worsening by more than MaxDropPts fails; accuracy, auto-approved
// precision and per-field accuracy must not fall, review rate and hallucination
// rate must not rise. A field present in the baseline but absent now fails.
func evaluateGate(base *report, cur report, o GateOptions) []Violation {
	var out []Violation
	if o.MinPrecision > 0 && cur.Counts.AutoApproved > 0 && cur.AutoApprovedPrecision < o.MinPrecision {
		out = append(out, Violation{
			Metric: "auto_approved_precision", Baseline: o.MinPrecision, Current: cur.AutoApprovedPrecision,
			DeltaPts: pts(cur.AutoApprovedPrecision - o.MinPrecision),
			Reason:   fmt.Sprintf("below --min-precision %.4f", o.MinPrecision),
		})
	}
	if base == nil {
		return out
	}
	curM := map[string]metric{}
	for _, m := range keyMetrics(cur) {
		curM[m.name] = m
	}
	for _, b := range keyMetrics(*base) {
		if !b.ok {
			continue
		}
		c, found := curM[b.name]
		if !found || !c.ok {
			if strings.HasPrefix(b.name, "field:") {
				out = append(out, Violation{Metric: b.name, Baseline: b.value, Reason: "field missing from current report"})
			}
			continue
		}
		worse := b.value - c.value
		if !b.higher {
			worse = c.value - b.value
		}
		if pts(worse) > o.MaxDropPts+1e-9 {
			out = append(out, Violation{
				Metric: b.name, Baseline: b.value, Current: c.value, DeltaPts: pts(c.value - b.value),
				Allowed: o.MaxDropPts,
				Reason:  fmt.Sprintf("worsened by %.2f pts (allowed %.2f)", pts(worse), o.MaxDropPts),
			})
		}
	}
	return out
}

// pts converts a 0..1 delta to percentage points, rounded to 2 decimals.
func pts(f float64) float64 { return round4(f*100*100) / 100 }

// formatDiff renders a human-readable baseline diff.
func formatDiff(base *report, cur report, vs []Violation) string {
	var b strings.Builder
	if len(vs) == 0 {
		b.WriteString("eval gate: PASS\n")
	} else {
		fmt.Fprintf(&b, "eval gate: FAIL (%d violation(s))\n", len(vs))
	}
	if base != nil {
		fmt.Fprintf(&b, "  %-28s %9s %9s %9s\n", "metric", "baseline", "current", "delta")
		bm := map[string]metric{}
		for _, m := range keyMetrics(*base) {
			bm[m.name] = m
		}
		for _, m := range keyMetrics(cur) {
			if bo, ok := bm[m.name]; ok && bo.ok && m.ok {
				fmt.Fprintf(&b, "  %-28s %9.4f %9.4f %+8.2fp\n", m.name, bo.value, m.value, pts(m.value-bo.value))
			}
		}
	}
	for _, v := range vs {
		fmt.Fprintf(&b, "  VIOLATION %s: baseline=%.4f current=%.4f - %s\n", v.Metric, v.Baseline, v.Current, v.Reason)
	}
	return b.String()
}
