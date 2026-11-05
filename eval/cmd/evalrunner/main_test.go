package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	goldenFx   = "testdata/golden"
	baselineFx = "testdata/baseline.json"
	goodFx     = "testdata/predictions_good.json"
	badFx      = "testdata/predictions_degraded.json"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var o, e bytes.Buffer
	code := run(args, &o, &e)
	return code, o.String(), e.String()
}

func TestScoreGoodMatchesBaselineFixture(t *testing.T) {
	code, out, _ := runCLI(t, "--golden", goldenFx, "--predictions", goodFx)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var cur report
	if err := json.Unmarshal([]byte(out), &cur); err != nil {
		t.Fatal(err)
	}
	base, err := loadReport(baselineFx)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Accuracy != base.Accuracy || cur.Counts != base.Counts {
		t.Fatalf("baseline fixture stale: cur=%+v base=%+v", cur.Counts, base.Counts)
	}
	if cur.Accuracy != 0.875 || cur.ReviewRate != 0.25 || cur.AutoApprovedPrecision != 1 || cur.HallucinationRate != 0 {
		t.Fatalf("unexpected metrics %+v", cur)
	}
}

func TestGatePassesOnBaselineFixture(t *testing.T) {
	code, _, errs := runCLI(t, "--golden", goldenFx, "--predictions", goodFx,
		"--baseline", baselineFx, "--max-drop", "1", "--min-precision", "0.95")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errs)
	}
	if !strings.Contains(errs, "PASS") {
		t.Fatalf("no PASS in %q", errs)
	}
}

func TestGateFailsOnDegradedFixture(t *testing.T) {
	out := filepath.Join(t.TempDir(), "r.json")
	code, _, errs := runCLI(t, "--golden", goldenFx, "--predictions", badFx,
		"--baseline", baselineFx, "--max-drop", "2", "--min-precision", "0.95", "--out", out)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, errs)
	}
	for _, want := range []string{"FAIL", "VIOLATION accuracy", "VIOLATION auto_approved_precision", "VIOLATION hallucination_rate", "VIOLATION field:case_number"} {
		if !strings.Contains(errs, want) {
			t.Errorf("diff missing %q:\n%s", want, errs)
		}
	}
	rep, err := loadReport(out)
	if err != nil || !rep.Regressed || len(rep.Violations) == 0 {
		t.Fatalf("report not marked regressed: %v %+v", err, rep.Regressed)
	}
}

func TestMinPrecisionOnlyGate(t *testing.T) {
	code, _, _ := runCLI(t, "--golden", goldenFx, "--predictions", badFx, "--min-precision", "0.9")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	code, _, _ = runCLI(t, "--golden", goldenFx, "--predictions", goodFx, "--min-precision", "0.9")
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
}

func TestMaxDropTolerance(t *testing.T) {
	base, _ := loadReport(baselineFx)
	cur := base
	cur.Accuracy = base.Accuracy - 0.02 // 2 pts
	if vs := evaluateGate(&base, cur, GateOptions{MaxDropPts: 2}); len(vs) != 0 {
		t.Fatalf("exactly-at-limit drop must pass: %+v", vs)
	}
	if vs := evaluateGate(&base, cur, GateOptions{MaxDropPts: 1.5}); len(vs) != 1 || vs[0].Metric != "accuracy" {
		t.Fatalf("want accuracy violation, got %+v", vs)
	}
	// An improvement never fails.
	cur.Accuracy = base.Accuracy + 0.05
	if vs := evaluateGate(&base, cur, GateOptions{}); len(vs) != 0 {
		t.Fatalf("improvement flagged: %+v", vs)
	}
	// Rising review rate is a regression.
	cur = base
	cur.ReviewRate = base.ReviewRate + 0.10
	if vs := evaluateGate(&base, cur, GateOptions{MaxDropPts: 5}); len(vs) != 1 || vs[0].Metric != "review_rate" {
		t.Fatalf("want review_rate violation, got %+v", vs)
	}
}

func TestMissingFieldIsViolation(t *testing.T) {
	base, _ := loadReport(baselineFx)
	cur := base
	cur.Fields = cur.Fields[1:]
	vs := evaluateGate(&base, cur, GateOptions{MaxDropPts: 100})
	if len(vs) != 1 || !strings.HasPrefix(vs[0].Metric, "field:") {
		t.Fatalf("got %+v", vs)
	}
}

func TestSamplesDump(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	if code, _, e := runCLI(t, "--golden", goldenFx, "--predictions", goodFx, "--samples-out", p); code != 0 {
		t.Fatalf("exit %d %s", code, e)
	}
	raw, _ := os.ReadFile(p)
	var got []map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 8 {
		t.Fatalf("len=%d", len(got))
	}
	for k := range got[0] {
		if k != "field" && k != "confidence" && k != "correct" {
			t.Fatalf("unexpected key %q", k)
		}
	}
	wrong := 0
	for _, s := range got {
		if s["correct"] == false {
			wrong++
		}
	}
	if wrong != 1 {
		t.Fatalf("wrong=%d want 1", wrong)
	}
}

func TestLegacyBehaviour(t *testing.T) {
	empty := t.TempDir()
	code, out, _ := runCLI(t, "--golden", empty)
	if code != 2 || !strings.Contains(out, "golden not provisioned") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	// --fail-on-regression keeps exit 3 for overall accuracy regression.
	code, _, _ = runCLI(t, "--golden", goldenFx, "--predictions", badFx, "--baseline", baselineFx, "--fail-on-regression")
	if code != 3 {
		t.Fatalf("exit %d, want 3", code)
	}
	// Without predictions nothing is scored but the run succeeds.
	if code, _, _ := runCLI(t, "--golden", goldenFx); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestBaselineUnreadableFailsGate(t *testing.T) {
	code, _, errs := runCLI(t, "--golden", goldenFx, "--predictions", goodFx, "--baseline", "nope.json", "--max-drop", "1")
	if code != 1 || !strings.Contains(errs, "baseline:") {
		t.Fatalf("code=%d %s", code, errs)
	}
}

func TestNormValue(t *testing.T) {
	cases := map[[2]string]bool{
		{"1500,50", "1500.5"}:       true,
		{"  KZ-1  ", "kz-1"}:        true,
		{"a   b", "A b"}:            true,
		{"2024-03-01", "2024-3-01"}: false,
	}
	for k, want := range cases {
		if (normValue(k[0]) == normValue(k[1])) != want {
			t.Errorf("%q vs %q want %v", k[0], k[1], want)
		}
	}
}

func TestGrounded(t *testing.T) {
	if ok, known := grounded(predField{Quote: "abc"}, ""); known || ok {
		t.Fatal("unknown without OCR text")
	}
	if ok, known := grounded(predField{Quote: "A  B"}, "xx a b yy"); !known || !ok {
		t.Fatal("should be grounded")
	}
	if ok, _ := grounded(predField{}, "text"); ok {
		t.Fatal("empty quote is ungrounded")
	}
	f := false
	if ok, known := grounded(predField{Grounded: &f}, ""); !known || ok {
		t.Fatal("explicit grounded=false")
	}
}
