package domain

import (
	"math"
	"sort"
)

// Calibration maps raw model confidences to calibrated probabilities of being
// correct (isotonic regression via pool-adjacent-violators) and selects
// per-field auto-approve thresholds from a precision target.
// Pure library: nothing here is wired into the running system yet.

// Sample is one observation: the raw confidence and whether the value was correct.
type Sample struct {
	Confidence float64 `json:"confidence"`
	Correct    bool    `json:"correct"`
}

// FieldSample is a Sample tagged with the extraction field name.
type FieldSample struct {
	Field      string  `json:"field"`
	Confidence float64 `json:"confidence"`
	Correct    bool    `json:"correct"`
}

// CalibrationPoint is one knot of the piecewise-linear calibration curve.
type CalibrationPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Calibrator is a monotone non-decreasing piecewise-linear map [0,1] -> [0,1].
// Points are sorted by strictly increasing X with non-decreasing Y. An empty
// Calibrator is the identity (clamped). Values outside the fitted X range take
// the nearest end value.
type Calibrator struct {
	Points []CalibrationPoint `json:"points"`
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

type pavBlock struct {
	lo, hi float64 // x range
	sum    float64 // number of correct samples
	n      float64 // sample count
}

func (b pavBlock) mean() float64 { return b.sum / b.n }

// FitIsotonic fits a monotone calibration curve with pool-adjacent-violators.
// Samples sharing the same confidence are merged first (ties). Deterministic.
func FitIsotonic(samples []Sample) Calibrator {
	if len(samples) == 0 {
		return Calibrator{}
	}
	xs := make([]Sample, len(samples))
	for i, s := range samples {
		xs[i] = Sample{Confidence: clamp01(s.Confidence), Correct: s.Correct}
	}
	sort.SliceStable(xs, func(i, j int) bool { return xs[i].Confidence < xs[j].Confidence })

	var blocks []pavBlock
	for _, s := range xs {
		y := 0.0
		if s.Correct {
			y = 1
		}
		if k := len(blocks); k > 0 && blocks[k-1].lo == s.Confidence && blocks[k-1].hi == s.Confidence {
			blocks[k-1].sum += y
			blocks[k-1].n++
		} else {
			blocks = append(blocks, pavBlock{lo: s.Confidence, hi: s.Confidence, sum: y, n: 1})
		}
		// Pool while the last two blocks violate monotonicity.
		for k := len(blocks); k >= 2 && blocks[k-2].mean() > blocks[k-1].mean(); k = len(blocks) {
			a, b := blocks[k-2], blocks[k-1]
			blocks = append(blocks[:k-2], pavBlock{lo: a.lo, hi: b.hi, sum: a.sum + b.sum, n: a.n + b.n})
		}
	}

	pts := make([]CalibrationPoint, 0, 2*len(blocks))
	for _, b := range blocks {
		y := clamp01(b.mean())
		pts = append(pts, CalibrationPoint{X: b.lo, Y: y})
		if b.hi > b.lo {
			pts = append(pts, CalibrationPoint{X: b.hi, Y: y})
		}
	}
	return Calibrator{Points: pts}
}

// Apply returns the calibrated probability for a raw confidence.
func (c Calibrator) Apply(x float64) float64 {
	x = clamp01(x)
	n := len(c.Points)
	if n == 0 {
		return x
	}
	if x <= c.Points[0].X {
		return clamp01(c.Points[0].Y)
	}
	if x >= c.Points[n-1].X {
		return clamp01(c.Points[n-1].Y)
	}
	i := sort.Search(n, func(i int) bool { return c.Points[i].X >= x })
	p0, p1 := c.Points[i-1], c.Points[i]
	if p1.X == p0.X {
		return clamp01(p1.Y)
	}
	t := (x - p0.X) / (p1.X - p0.X)
	return clamp01(p0.Y + t*(p1.Y-p0.Y))
}

// ThresholdConfig controls per-field threshold selection.
type ThresholdConfig struct {
	PrecisionTarget float64 // default 0.98
	MinSupport      int     // default 30; fields with fewer samples use GlobalThreshold
	GlobalThreshold float64 // fallback threshold (e.g. confidence_threshold from thresholds.yaml)
}

// DefaultThresholdConfig returns the documented defaults.
func DefaultThresholdConfig() ThresholdConfig {
	return ThresholdConfig{PrecisionTarget: 0.98, MinSupport: 30, GlobalThreshold: 0.85}
}

func (c ThresholdConfig) withDefaults() ThresholdConfig {
	d := DefaultThresholdConfig()
	if c.PrecisionTarget <= 0 || c.PrecisionTarget > 1 {
		c.PrecisionTarget = d.PrecisionTarget
	}
	if c.MinSupport <= 0 {
		c.MinSupport = d.MinSupport
	}
	if c.GlobalThreshold <= 0 || c.GlobalThreshold > 1 {
		c.GlobalThreshold = d.GlobalThreshold
	}
	return c
}

// NeverAutoApprove is the threshold returned when the precision target is
// unattainable: no calibrated score can reach it, so everything is reviewed.
const NeverAutoApprove = 1.01

// ThresholdResult is the outcome of threshold selection for one field.
// A sample is auto-approved when its (calibrated) score >= Threshold.
type ThresholdResult struct {
	Threshold  float64 `json:"threshold"`
	ReviewRate float64 `json:"review_rate"` // fraction of samples NOT auto-approved
	Precision  float64 `json:"precision"`   // precision among auto-approved (0 if none)
	Support    int     `json:"support"`
	Fallback   bool    `json:"fallback"`   // true: too few samples, global threshold used
	Attainable bool    `json:"attainable"` // true: precision target met
}

func evalThreshold(scores []Sample, t float64) (precision, review float64) {
	var n, ok int
	for _, s := range scores {
		if s.Confidence >= t {
			n++
			if s.Correct {
				ok++
			}
		}
	}
	if len(scores) > 0 {
		review = 1 - float64(n)/float64(len(scores))
	}
	if n > 0 {
		precision = float64(ok) / float64(n)
	}
	return
}

// SelectThreshold picks the lowest threshold (rounded up to 4 decimals) whose
// auto-approved set meets the precision target. scores hold calibrated
// confidences. Deterministic.
func SelectThreshold(scores []Sample, cfg ThresholdConfig) ThresholdResult {
	cfg = cfg.withDefaults()
	res := ThresholdResult{Support: len(scores)}
	if len(scores) < cfg.MinSupport {
		res.Threshold, res.Fallback = cfg.GlobalThreshold, true
		res.Precision, res.ReviewRate = evalThreshold(scores, res.Threshold)
		if len(scores) == 0 {
			res.ReviewRate = 1
		}
		res.Attainable = len(scores) > 0 && res.Precision >= cfg.PrecisionTarget
		return res
	}

	cands := make([]float64, 0, len(scores))
	for _, s := range scores {
		cands = append(cands, math.Ceil(clamp01(s.Confidence)*1e4)/1e4)
	}
	sort.Float64s(cands)
	prev := math.NaN()
	for _, t := range cands {
		if t == prev {
			continue
		}
		prev = t
		p, r := evalThreshold(scores, t)
		if r < 1 && p >= cfg.PrecisionTarget {
			res.Threshold, res.Precision, res.ReviewRate, res.Attainable = t, p, r, true
			return res
		}
	}
	res.Threshold, res.ReviewRate, res.Attainable = NeverAutoApprove, 1, false
	return res
}

// FieldCalibration is the calibration + threshold for one field.
type FieldCalibration struct {
	Calibrator Calibrator      `json:"calibrator"`
	Threshold  ThresholdResult `json:"threshold"`
}

// CalibrationReport is the full output of CalibrateFields; JSON-serialisable.
type CalibrationReport struct {
	PrecisionTarget float64                     `json:"precision_target"`
	MinSupport      int                         `json:"min_support"`
	GlobalThreshold float64                     `json:"global_threshold"`
	Samples         int                         `json:"samples"`
	Global          Calibrator                  `json:"global"`
	Fields          map[string]FieldCalibration `json:"fields"`
}

// FieldNames returns the report's field names sorted.
func (r CalibrationReport) FieldNames() []string {
	names := make([]string, 0, len(r.Fields))
	for k := range r.Fields {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// CalibrateFields fits a global calibrator on all samples and a per-field
// calibrator on each field with enough support (others reuse the global
// calibrator), then selects each field's threshold on calibrated scores.
func CalibrateFields(samples []FieldSample, cfg ThresholdConfig) CalibrationReport {
	cfg = cfg.withDefaults()
	all := make([]Sample, 0, len(samples))
	byField := map[string][]Sample{}
	for _, s := range samples {
		sm := Sample{Confidence: s.Confidence, Correct: s.Correct}
		all = append(all, sm)
		byField[s.Field] = append(byField[s.Field], sm)
	}
	rep := CalibrationReport{
		PrecisionTarget: cfg.PrecisionTarget, MinSupport: cfg.MinSupport,
		GlobalThreshold: cfg.GlobalThreshold, Samples: len(samples),
		Global: FitIsotonic(all), Fields: map[string]FieldCalibration{},
	}
	for name, ss := range byField {
		cal := rep.Global
		if len(ss) >= cfg.MinSupport {
			cal = FitIsotonic(ss)
		}
		scored := make([]Sample, len(ss))
		for i, s := range ss {
			scored[i] = Sample{Confidence: cal.Apply(s.Confidence), Correct: s.Correct}
		}
		rep.Fields[name] = FieldCalibration{Calibrator: cal, Threshold: SelectThreshold(scored, cfg)}
	}
	return rep
}
