// Command calibrate fits per-field confidence calibration curves and
// auto-approve thresholds from labelled extraction samples.
//
// Input (-in): a JSON array of per-field samples, as emitted (later) by the
// WP-E evalrunner:
//
//	[{"field":"applicant","confidence":0.93,"correct":true}, ...]
//
// An object {"samples":[...]} is accepted as well. "confidence" is the raw
// model confidence in [0,1]; "correct" says whether the extracted value
// matched ground truth.
//
// Output (-format):
//
//	yaml (default) - the top-level `calibration:` section of a thresholds.yaml.
//	                 If -out exists, its other keys are preserved verbatim and
//	                 only an existing `calibration:` block is replaced.
//	json           - the full domain.CalibrationReport.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"docarchive/internal/modules/extraction/domain"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "calibrate:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "", "input JSON file of per-field samples (required)")
	out := fs.String("out", "", "output file; empty prints to stdout")
	format := fs.String("format", "yaml", "yaml|json")
	precision := fs.Float64("precision", 0.98, "auto-approved precision target")
	minSupport := fs.Int("min-support", 30, "min samples per field; fewer fall back to the global threshold")
	global := fs.Float64("global-threshold", -1, "fallback threshold (default: confidence_threshold from existing -out yaml, else 0.85)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *in == "" {
		return errors.New("-in is required")
	}
	if *format != "yaml" && *format != "json" {
		return fmt.Errorf("unknown -format %q (want yaml or json)", *format)
	}
	samples, err := loadSamples(*in)
	if err != nil {
		return err
	}

	var existing []byte
	if *out != "" && *format == "yaml" {
		if b, err := os.ReadFile(*out); err == nil {
			existing = b
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	g := *global
	if g <= 0 {
		g = 0.85
		if v, ok := scanFloatKey(existing, "confidence_threshold"); ok {
			g = v
		}
	}
	rep := domain.CalibrateFields(samples, domain.ThresholdConfig{
		PrecisionTarget: *precision, MinSupport: *minSupport, GlobalThreshold: g,
	})

	var data []byte
	if *format == "json" {
		data, err = json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
	} else {
		data = mergeYAML(existing, renderYAML(rep))
	}
	if *out == "" {
		_, err = stdout.Write(data)
		return err
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s (%d samples, %d fields)\n", *out, rep.Samples, len(rep.Fields))
	return nil
}

func loadSamples(path string) ([]domain.FieldSample, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var arr []domain.FieldSample
	if err := json.Unmarshal(b, &arr); err != nil {
		var wrap struct {
			Samples []domain.FieldSample `json:"samples"`
		}
		if err2 := json.Unmarshal(b, &wrap); err2 != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		arr = wrap.Samples
	}
	for i, s := range arr {
		if strings.TrimSpace(s.Field) == "" {
			return nil, fmt.Errorf("sample %d: empty field", i)
		}
		if s.Confidence < 0 || s.Confidence > 1 {
			return nil, fmt.Errorf("sample %d: confidence %v outside [0,1]", i, s.Confidence)
		}
	}
	return arr, nil
}

func f(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func renderYAML(r domain.CalibrationReport) string {
	var b strings.Builder
	b.WriteString("calibration:\n")
	b.WriteString("  generated_by: cmd/calibrate\n")
	fmt.Fprintf(&b, "  precision_target: %s\n  min_support: %d\n  global_threshold: %s\n  samples: %d\n",
		f(r.PrecisionTarget), r.MinSupport, f(r.GlobalThreshold), r.Samples)
	curve := func(indent string, c domain.Calibrator) {
		if len(c.Points) == 0 {
			fmt.Fprintf(&b, "%scurve: []\n", indent)
			return
		}
		pts := make([]string, len(c.Points))
		for i, p := range c.Points {
			pts[i] = "[" + f(round6(p.X)) + ", " + f(round6(p.Y)) + "]"
		}
		fmt.Fprintf(&b, "%scurve: [%s]\n", indent, strings.Join(pts, ", "))
	}
	b.WriteString("  global:\n")
	curve("    ", r.Global)
	b.WriteString("  fields:\n")
	for _, name := range r.FieldNames() {
		fc := r.Fields[name]
		t := fc.Threshold
		fmt.Fprintf(&b, "    %s:\n      threshold: %s\n      support: %d\n      precision: %s\n      review_rate: %s\n      fallback: %t\n      attainable: %t\n",
			name, f(t.Threshold), t.Support, f(round6(t.Precision)), f(round6(t.ReviewRate)), t.Fallback, t.Attainable)
		curve("      ", fc.Calibrator)
	}
	return b.String()
}

func round6(v float64) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', 6, 64), 64)
	return r
}

// mergeYAML replaces an existing top-level `calibration:` block in base (or
// appends one) without touching any other line.
func mergeYAML(base []byte, section string) []byte {
	if len(base) == 0 {
		return []byte(section)
	}
	var kept []string
	sc := bufio.NewScanner(strings.NewReader(string(base)))
	skipping := false
	for sc.Scan() {
		line := sc.Text()
		top := line != "" && line[0] != ' ' && line[0] != '\t' && line[0] != '#'
		if strings.HasPrefix(line, "calibration:") {
			skipping = true
			continue
		}
		if skipping {
			if top {
				skipping = false
			} else if strings.TrimSpace(line) == "" || line[0] == ' ' || line[0] == '\t' {
				continue
			}
		}
		kept = append(kept, line)
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	return []byte(strings.Join(kept, "\n") + "\n" + section)
}

func scanFloatKey(b []byte, key string) (float64, bool) {
	var keys []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, key+":") {
			keys = append(keys, strings.TrimSpace(strings.SplitN(line, "#", 2)[0][len(key)+1:]))
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(keys[0], 64)
	return v, err == nil && v > 0 && v <= 1
}
