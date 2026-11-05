package domain

import (
	"encoding/json"
	"math"
	"math/rand"
	"testing"
)

// overconfident generates samples whose true accuracy is conf^3 (model claims conf).
func overconfident(n int, seed int64) []Sample {
	r := rand.New(rand.NewSource(seed))
	out := make([]Sample, n)
	for i := range out {
		c := 0.5 + 0.5*r.Float64()
		out[i] = Sample{Confidence: c, Correct: r.Float64() < math.Pow(c, 3)}
	}
	return out
}

func TestFitIsotonicOverconfident(t *testing.T) {
	cal := FitIsotonic(overconfident(20000, 1))
	test := overconfident(20000, 2)
	var meanCal, meanRaw, acc float64
	for _, s := range test {
		meanCal += cal.Apply(s.Confidence)
		meanRaw += s.Confidence
		if s.Correct {
			acc++
		}
	}
	n := float64(len(test))
	meanCal, meanRaw, acc = meanCal/n, meanRaw/n, acc/n
	if math.Abs(meanCal-acc) > 0.02 {
		t.Fatalf("calibrated mean %.4f vs accuracy %.4f", meanCal, acc)
	}
	if math.Abs(meanRaw-acc) < 0.05 {
		t.Fatalf("test data not over-confident: raw %.4f acc %.4f", meanRaw, acc)
	}
}

func TestIsotonicMonotoneProperty(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for trial := 0; trial < 50; trial++ {
		n := 1 + r.Intn(300)
		ss := make([]Sample, n)
		for i := range ss {
			c := r.Float64()
			if r.Intn(3) == 0 {
				c = math.Round(c*10) / 10 // force ties
			}
			ss[i] = Sample{Confidence: c, Correct: r.Intn(2) == 0}
		}
		cal := FitIsotonic(ss)
		prev := -1.0
		for x := -0.2; x <= 1.2; x += 0.003 {
			y := cal.Apply(x)
			if y < 0 || y > 1 || y < prev-1e-12 {
				t.Fatalf("trial %d: not monotone/clamped at x=%v y=%v prev=%v", trial, x, y, prev)
			}
			prev = y
		}
	}
}

func TestIsotonicEdgeCases(t *testing.T) {
	if got := FitIsotonic(nil).Apply(0.7); got != 0.7 {
		t.Fatalf("empty should be identity, got %v", got)
	}
	if got := (Calibrator{}).Apply(2); got != 1 {
		t.Fatalf("identity clamp, got %v", got)
	}
	allOK := FitIsotonic([]Sample{{0.2, true}, {0.5, true}, {0.9, true}})
	allBad := FitIsotonic([]Sample{{0.2, false}, {0.5, false}, {0.9, false}})
	for _, x := range []float64{0, 0.3, 1} {
		if allOK.Apply(x) != 1 || allBad.Apply(x) != 0 {
			t.Fatalf("all-correct/all-wrong wrong at %v", x)
		}
	}
	tie := FitIsotonic([]Sample{{0.8, true}, {0.8, false}, {0.8, true}, {0.8, false}})
	if got := tie.Apply(0.8); got != 0.5 || len(tie.Points) != 1 {
		t.Fatalf("tie: got %v pts %v", got, tie.Points)
	}
	pooled := FitIsotonic([]Sample{{0.2, true}, {0.9, false}})
	if pooled.Apply(0.2) != 0.5 || pooled.Apply(0.9) != 0.5 {
		t.Fatalf("pooling failed: %v", pooled.Points)
	}
	lin := FitIsotonic([]Sample{{0.0, false}, {1.0, true}})
	if math.Abs(lin.Apply(0.25)-0.25) > 1e-12 {
		t.Fatalf("interp: %v", lin.Apply(0.25))
	}
}

func TestCalibratorJSONRoundTrip(t *testing.T) {
	cal := FitIsotonic(overconfident(500, 3))
	b, err := json.Marshal(cal)
	if err != nil {
		t.Fatal(err)
	}
	var back Calibrator
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	for x := 0.0; x <= 1; x += 0.01 {
		if cal.Apply(x) != back.Apply(x) {
			t.Fatalf("mismatch at %v", x)
		}
	}
}

func TestSelectThreshold(t *testing.T) {
	// scores 0.01..1.00; correct iff score >= 0.6.
	var ss []Sample
	for i := 1; i <= 100; i++ {
		c := float64(i) / 100
		ss = append(ss, Sample{Confidence: c, Correct: c >= 0.6})
	}
	cfg := ThresholdConfig{PrecisionTarget: 0.98, MinSupport: 30, GlobalThreshold: 0.85}
	r := SelectThreshold(ss, cfg)
	if !r.Attainable || r.Fallback {
		t.Fatalf("unexpected %+v", r)
	}
	if r.Precision < 0.98 {
		t.Fatalf("precision %v", r.Precision)
	}
	// threshold 0.59 gives 41/42 = 0.976 < 0.98, so the lowest valid one is 0.6.
	if r.Threshold != 0.6 {
		t.Fatalf("threshold %v", r.Threshold)
	}
	if math.Abs(r.ReviewRate-0.59) > 1e-9 {
		t.Fatalf("review rate %v", r.ReviewRate)
	}
	if r2 := SelectThreshold(ss, cfg); r2 != r {
		t.Fatal("not deterministic")
	}
}

func TestSelectThresholdEdges(t *testing.T) {
	cfg := ThresholdConfig{PrecisionTarget: 0.98, MinSupport: 5, GlobalThreshold: 0.8}
	if r := SelectThreshold(nil, cfg); !r.Fallback || r.Threshold != 0.8 || r.ReviewRate != 1 {
		t.Fatalf("empty: %+v", r)
	}
	few := []Sample{{0.9, true}, {0.95, true}}
	if r := SelectThreshold(few, cfg); !r.Fallback || r.Threshold != 0.8 {
		t.Fatalf("few: %+v", r)
	}
	wrong := make([]Sample, 10)
	for i := range wrong {
		wrong[i] = Sample{0.9, false}
	}
	if r := SelectThreshold(wrong, cfg); r.Attainable || r.Threshold != NeverAutoApprove || r.ReviewRate != 1 {
		t.Fatalf("all-wrong: %+v", r)
	}
	right := make([]Sample, 10)
	for i := range right {
		right[i] = Sample{0.5, true}
	}
	if r := SelectThreshold(right, cfg); !r.Attainable || r.Threshold != 0.5 || r.ReviewRate != 0 {
		t.Fatalf("all-right (ties): %+v", r)
	}
}

func TestCalibrateFields(t *testing.T) {
	var fs []FieldSample
	for _, s := range overconfident(3000, 5) {
		fs = append(fs, FieldSample{"applicant", s.Confidence, s.Correct})
	}
	for i := 0; i < 3; i++ {
		fs = append(fs, FieldSample{"rare", 0.99, true})
	}
	rep := CalibrateFields(fs, DefaultThresholdConfig())
	if rep.Samples != 3003 || len(rep.Fields) != 2 {
		t.Fatalf("report: %+v", rep.FieldNames())
	}
	if f := rep.Fields["rare"]; !f.Threshold.Fallback || f.Threshold.Threshold != 0.85 {
		t.Fatalf("rare: %+v", f.Threshold)
	}
	a := rep.Fields["applicant"].Threshold
	if a.Fallback || (a.Attainable && a.Precision < 0.98) {
		t.Fatalf("applicant: %+v", a)
	}
	if _, err := json.Marshal(rep); err != nil {
		t.Fatal(err)
	}
}
