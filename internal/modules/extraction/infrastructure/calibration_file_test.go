package infrastructure

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"docarchive/internal/modules/extraction/domain"
)

// generated mirrors the section cmd/calibrate renders (renderYAML), merged
// after the existing thresholds.yaml keys.
const generated = `# Пороги уверенности force_majeure v1.
confidence_threshold: 0.85
per_field:
  outcome: 0.9
calibration:
  generated_by: cmd/calibrate
  precision_target: 0.98
  min_support: 30
  global_threshold: 0.85
  samples: 120
  global:
    curve: [[0.1, 0.2], [0.5, 0.7], [0.95, 0.99]]
  fields:
    applicant:
      threshold: 0.9
      support: 80
      precision: 0.987654
      review_rate: 0.25
      fallback: false
      attainable: true
      curve: [[0.2, 0.1], [0.9, 0.95]]
    outcome:
      threshold: 1.01
      support: 40
      precision: 0
      review_rate: 1
      fallback: false
      attainable: false
      curve: []
`

func TestParseCalibrationYAMLGenerated(t *testing.T) {
	rep, err := ParseCalibrationYAML([]byte(generated))
	if err != nil {
		t.Fatal(err)
	}
	if rep == nil {
		t.Fatal("generated section without enabled key must be used")
	}
	if rep.GlobalThreshold != 0.85 || rep.PrecisionTarget != 0.98 || rep.MinSupport != 30 || rep.Samples != 120 {
		t.Fatalf("header wrong: %+v", rep)
	}
	if len(rep.Global.Points) != 3 || rep.Global.Points[1] != (domain.CalibrationPoint{X: 0.5, Y: 0.7}) {
		t.Fatalf("global curve wrong: %+v", rep.Global)
	}
	app := rep.Fields["applicant"]
	if app.Threshold.Threshold != 0.9 || app.Threshold.Support != 80 || !app.Threshold.Attainable || len(app.Calibrator.Points) != 2 {
		t.Fatalf("applicant wrong: %+v", app)
	}
	if got := app.Calibrator.Apply(0.9); got != 0.95 {
		t.Fatalf("applicant curve Apply(0.9) = %v", got)
	}
	out := rep.Fields["outcome"]
	if out.Threshold.Threshold != domain.NeverAutoApprove || out.Threshold.Attainable || len(out.Calibrator.Points) != 0 {
		t.Fatalf("outcome wrong: %+v", out)
	}
}

func TestParseCalibrationYAMLEnableRules(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantNil bool
	}{
		{name: "stub enabled false", yaml: "confidence_threshold: 0.85\ncalibration:\n  enabled: false\n", wantNil: true},
		{name: "no section", yaml: "confidence_threshold: 0.85\n", wantNil: true},
		{name: "empty section", yaml: "calibration:\n", wantNil: true},
		{name: "explicit false wins over data", yaml: strings.Replace(generated, "  generated_by: cmd/calibrate\n", "  enabled: false\n", 1), wantNil: true},
		{name: "explicit true", yaml: strings.Replace(generated, "  generated_by: cmd/calibrate\n", "  enabled: true\n", 1), wantNil: false},
		{name: "generated without enabled", yaml: generated, wantNil: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep, err := ParseCalibrationYAML([]byte(tt.yaml))
			if err != nil {
				t.Fatal(err)
			}
			if (rep == nil) != tt.wantNil {
				t.Fatalf("rep nil = %v, want %v", rep == nil, tt.wantNil)
			}
		})
	}
}

func TestParseCalibrationYAMLErrors(t *testing.T) {
	bad := map[string]string{
		"non-monotone curve":  "calibration:\n  global:\n    curve: [[0.5, 0.7], [0.4, 0.8]]\n",
		"decreasing y":        "calibration:\n  global:\n    curve: [[0.1, 0.7], [0.4, 0.2]]\n",
		"knot out of range":   "calibration:\n  global:\n    curve: [[0.1, 1.7]]\n",
		"curve not a list":    "calibration:\n  global:\n    curve: 0.5\n",
		"garbage in curve":    "calibration:\n  global:\n    curve: [[0.1, 0.2], foo]\n",
		"bad threshold":       "calibration:\n  fields:\n    a:\n      threshold: abc\n",
		"threshold too high":  "calibration:\n  fields:\n    a:\n      threshold: 2\n",
		"missing threshold":   "calibration:\n  fields:\n    a:\n      support: 3\n",
		"bad enabled":         "calibration:\n  enabled: yes please\n",
		"field not a mapping": "calibration:\n  fields:\n    a: 0.9\n",
	}
	for name, y := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCalibrationYAML([]byte(y)); err == nil {
				t.Fatalf("want error for %q", y)
			}
		})
	}
}

func TestLoadCalibrationFile(t *testing.T) {
	if rep, err := LoadCalibrationFile(""); rep != nil || err != nil {
		t.Fatalf("empty path must disable: %v %v", rep, err)
	}
	if _, err := LoadCalibrationFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("missing file must be an error")
	}
	// The committed stub is disabled: no behaviour change.
	rep, err := LoadCalibrationFile(filepath.Join("..", "..", "..", "..", "configs", "extraction-schemas", "force_majeure", "v1", "thresholds.yaml"))
	if err != nil || rep != nil {
		t.Fatalf("committed thresholds.yaml must parse as disabled: %v %v", rep, err)
	}
	p := filepath.Join(t.TempDir(), "thresholds.yaml")
	if err := os.WriteFile(p, []byte(generated), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err = LoadCalibrationFile(p)
	if err != nil || rep == nil || len(rep.Fields) != 2 {
		t.Fatalf("generated file must load: %+v %v", rep, err)
	}
}
