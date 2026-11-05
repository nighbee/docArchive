package main

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"docarchive/internal/modules/extraction/domain"
)

func writeSamples(t *testing.T, dir string) string {
	r := rand.New(rand.NewSource(1))
	var ss []domain.FieldSample
	for i := 0; i < 2000; i++ {
		c := 0.5 + 0.5*r.Float64()
		ss = append(ss, domain.FieldSample{Field: "applicant", Confidence: c, Correct: r.Float64() < math.Pow(c, 3)})
	}
	for i := 0; i < 5; i++ {
		ss = append(ss, domain.FieldSample{Field: "rare", Confidence: 0.9, Correct: true})
	}
	b, _ := json.Marshal(ss)
	p := filepath.Join(dir, "samples.json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunYAMLPreservesExistingKeys(t *testing.T) {
	dir := t.TempDir()
	in := writeSamples(t, dir)
	out := filepath.Join(dir, "thresholds.yaml")
	orig := "# comment\nconfidence_threshold: 0.8\nper_field:\n  outcome: 0.9\n"
	if err := os.WriteFile(out, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	var so, se bytes.Buffer
	for i := 0; i < 2; i++ { // second run must replace, not duplicate
		if err := run([]string{"-in", in, "-out", out}, &so, &se); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(out)
	s := string(got)
	if !strings.HasPrefix(s, orig) {
		t.Fatalf("existing keys changed:\n%s", s)
	}
	if strings.Count(s, "\ncalibration:") != 1 || !strings.Contains(s, "    applicant:") {
		t.Fatalf("bad calibration section:\n%s", s)
	}
	if !strings.Contains(s, "global_threshold: 0.8\n") {
		t.Fatalf("global threshold should come from existing yaml:\n%s", s)
	}
	// rare field falls back to the global threshold
	if !strings.Contains(s, "fallback: true") {
		t.Fatalf("expected fallback field:\n%s", s)
	}
}

func TestRunJSON(t *testing.T) {
	dir := t.TempDir()
	in := writeSamples(t, dir)
	out := filepath.Join(dir, "cal.json")
	var so, se bytes.Buffer
	if err := run([]string{"-in", in, "-out", out, "-format", "json", "-min-support", "10"}, &so, &se); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	var rep domain.CalibrationReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Samples != 2005 || len(rep.Fields) != 2 || !rep.Fields["rare"].Threshold.Fallback {
		t.Fatalf("report: %+v", rep.Fields["rare"])
	}
}

func TestRunErrors(t *testing.T) {
	var so, se bytes.Buffer
	if run(nil, &so, &se) == nil {
		t.Fatal("expected error without -in")
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	_ = os.WriteFile(bad, []byte(`[{"field":"a","confidence":1.5,"correct":true}]`), 0o644)
	if run([]string{"-in", bad}, &so, &se) == nil {
		t.Fatal("expected range error")
	}
}
