package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// labelField is one expected field in a golden labels.json.
type labelField struct {
	Value any    `json:"value"`
	Quote string `json:"quote,omitempty"`
}

// goldenDoc is one labelled document.
type goldenDoc struct {
	Name   string
	Fields map[string]labelField
}

// predField is one extracted field in a predictions file.
type predField struct {
	Value        any     `json:"value"`
	Confidence   float64 `json:"confidence"`
	Quote        string  `json:"quote,omitempty"`
	NeedsReview  bool    `json:"needs_review,omitempty"`
	AutoApproved *bool   `json:"auto_approved,omitempty"`
	Grounded     *bool   `json:"grounded,omitempty"`
}

// predDoc is the extraction output for one golden document.
type predDoc struct {
	OCRText string               `json:"ocr_text,omitempty"`
	Fields  map[string]predField `json:"fields"`
}

// sample is one row of the calibration dump consumed by cmd/calibrate.
type sample struct {
	Field      string  `json:"field"`
	Confidence float64 `json:"confidence"`
	Correct    bool    `json:"correct"`
}

// loadGolden reads <dir>/<doc>/labels.json and <dir>/<doc>.json label files.
// labels.json is {"fields": {name: {"value": ..., "quote": ...}}}; a flat
// {name: scalar} map is accepted too.
func loadGolden(dir string) ([]goldenDoc, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var docs []goldenDoc
	for _, e := range entries {
		var path, name string
		switch {
		case e.IsDir():
			path, name = filepath.Join(dir, e.Name(), "labels.json"), e.Name()
		case filepath.Ext(e.Name()) == ".json":
			path, name = filepath.Join(dir, e.Name()), strings.TrimSuffix(e.Name(), ".json")
		default:
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			if e.IsDir() {
				continue
			}
			return nil, err
		}
		fields, err := parseLabels(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		docs = append(docs, goldenDoc{Name: name, Fields: fields})
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].Name < docs[j].Name })
	return docs, nil
}

func parseLabels(raw []byte) (map[string]labelField, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	if f, ok := top["fields"]; ok {
		top = nil
		if err := json.Unmarshal(f, &top); err != nil {
			return nil, err
		}
	}
	out := make(map[string]labelField, len(top))
	for k, v := range top {
		var lf labelField
		var obj map[string]json.RawMessage
		if json.Unmarshal(v, &obj) == nil && obj != nil {
			if err := json.Unmarshal(v, &lf); err != nil {
				return nil, err
			}
		} else {
			var scalar any
			if err := json.Unmarshal(v, &scalar); err != nil {
				return nil, err
			}
			lf.Value = scalar
		}
		out[k] = lf
	}
	return out, nil
}

func loadPredictions(path string) (map[string]predDoc, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]predDoc
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// normValue canonicalises a value for comparison: trimmed, lower-cased,
// whitespace-collapsed; numeric strings compare by value.
func normValue(v any) string {
	if v == nil {
		return ""
	}
	s := strings.ToLower(strings.Join(strings.Fields(fmt.Sprint(v)), " "))
	if f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64); err == nil {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return s
}

func normText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// grounded reports whether a predicted field's quote is supported by the
// document. known=false when it cannot be determined.
func grounded(p predField, ocr string) (ok, known bool) {
	if p.Grounded != nil {
		return *p.Grounded, true
	}
	if ocr == "" {
		return false, false
	}
	q := normText(p.Quote)
	return q != "" && strings.Contains(normText(ocr), q), true
}

// Counts are the raw numerators/denominators behind the rates.
type Counts struct {
	LabeledFields     int `json:"labeled_fields"`
	Correct           int `json:"correct"`
	Predicted         int `json:"predicted"`
	NeedsReview       int `json:"needs_review"`
	AutoApproved      int `json:"auto_approved"`
	AutoApprovedRight int `json:"auto_approved_correct"`
	GroundedChecked   int `json:"grounded_checked"`
	Hallucinated      int `json:"hallucinated"`
}

func ratio(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

// scoreAll compares predictions with golden labels and returns per-field
// scores, raw counts and the per-sample calibration dump.
func scoreAll(docs []goldenDoc, preds map[string]predDoc) (fields []fieldScore, c Counts, samples []sample) {
	type acc struct {
		total, matched, withConf int
		conf                     float64
	}
	per := map[string]*acc{}
	for _, d := range docs {
		pd := preds[d.Name]
		for name, lf := range d.Fields {
			exp := normValue(lf.Value)
			if exp == "" {
				continue
			}
			a := per[name]
			if a == nil {
				a = &acc{}
				per[name] = a
			}
			a.total++
			c.LabeledFields++
			p, has := pd.Fields[name]
			if !has || normValue(p.Value) == "" {
				continue
			}
			c.Predicted++
			right := normValue(p.Value) == exp
			if right {
				a.matched++
				c.Correct++
			}
			a.conf += p.Confidence
			a.withConf++
			samples = append(samples, sample{Field: name, Confidence: p.Confidence, Correct: right})

			auto := !p.NeedsReview
			if p.AutoApproved != nil {
				auto = *p.AutoApproved
			}
			if p.NeedsReview {
				c.NeedsReview++
			}
			if auto {
				c.AutoApproved++
				if right {
					c.AutoApprovedRight++
				}
			}
			if ok, known := grounded(p, pd.OCRText); known {
				c.GroundedChecked++
				if !ok {
					c.Hallucinated++
				}
			}
		}
	}
	names := make([]string, 0, len(per))
	for n := range per {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		a := per[n]
		fs := fieldScore{Name: n, Total: a.total, Matched: a.matched, Accuracy: round4(ratio(a.matched, a.total))}
		if a.withConf > 0 {
			fs.Confidence = round4(a.conf / float64(a.withConf))
		}
		fields = append(fields, fs)
	}
	return fields, c, samples
}

func round4(f float64) float64 { return math.Round(f*1e4) / 1e4 }
