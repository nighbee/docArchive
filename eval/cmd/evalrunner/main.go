// Command evalrunner scores LLM extraction quality against the golden set.
//
// Reads the golden set, scores a predictions file (--predictions) against
// the labels, writes a machine-readable JSON report (per-field accuracy,
// review rate, auto-approved precision, hallucination rate, with counts) and
// optionally gates against a baseline (--baseline with --max-drop /
// --min-precision, exit 1 on failure; see eval/GATE.md). Without a
// provisioned golden set it prints a baseline-shaped JSON payload
// (accuracy 0 + note) and exits 2. LLM calls (--llm-url) are not made by
// this tool: produce the predictions file separately.
//
// Usage (per spec example):
//
//	go run ./eval/cmd/evalrunner \
//	  --golden eval/golden/v1 \
//	  --schema configs/schemas/case.yaml \
//	  --llm-url http://localhost:11434 \
//	  --model qwen2.5:7b-instruct \
//	  --baseline reports/eval-baseline.json \
//	  --fail-on-regression \
//	  --out reports/eval-<sha>.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type fieldScore struct {
	Name       string  `json:"name"`
	Accuracy   float64 `json:"accuracy"`
	Total      int     `json:"total"`
	Matched    int     `json:"matched"`
	Confidence float64 `json:"confidence_avg"`
}

type report struct {
	Schema                string       `json:"schema"`
	Model                 string       `json:"model"`
	LLMURL                string       `json:"llm_url"`
	GoldenDir             string       `json:"golden_dir"`
	GoldenDocs            int          `json:"golden_docs"`
	Accuracy              float64      `json:"accuracy"`
	ReviewRate            float64      `json:"review_rate"`
	AutoApprovedPrecision float64      `json:"auto_approved_precision"`
	HallucinationRate     float64      `json:"hallucination_rate"`
	Counts                Counts       `json:"counts"`
	Fields                []fieldScore `json:"fields"`
	Regressed             bool         `json:"regressed"`
	Violations            []Violation  `json:"violations,omitempty"`
	Baseline              string       `json:"baseline,omitempty"`
	Note                  string       `json:"note,omitempty"`
	CreatedAt             string       `json:"created_at"`
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run is main without process-global state. Exit codes: 0 ok, 1 gate failed
// or I/O error, 2 golden not provisioned, 3 legacy --fail-on-regression.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("evalrunner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	golden := fs.String("golden", "eval/golden/v1", "golden set directory")
	schema := fs.String("schema", "", "extraction schema path")
	llmURL := fs.String("llm-url", "", "LLM base URL (informational; recorded in the report)")
	model := fs.String("model", "", "model name (informational)")
	baselinePath := fs.String("baseline", "", "baseline report for regression check")
	failOnRegression := fs.Bool("fail-on-regression", false, "exit 3 when overall accuracy regresses vs baseline")
	out := fs.String("out", "", "output report path (default reports/eval-<sha>.json)")
	predictions := fs.String("predictions", "", "predictions JSON: {doc: {ocr_text?, fields: {name: {value, confidence, quote, needs_review, auto_approved?, grounded?}}}}")
	samplesOut := fs.String("samples-out", "", "write per-sample dump [{field,confidence,correct}] for cmd/calibrate")
	maxDrop := fs.Float64("max-drop", -1, "allowed worsening of a key metric vs --baseline, in percentage points; enables the gate (exit 1)")
	minPrecision := fs.Float64("min-precision", 0, "minimum auto-approved precision (0..1); enables the gate (exit 1)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	rep := report{
		Schema: *schema, Model: *model, LLMURL: *llmURL, GoldenDir: *golden,
		Baseline: *baselinePath, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	emit := func() {
		writeReport(*out, rep, stderr)
		if err := json.NewEncoder(stdout).Encode(rep); err != nil {
			fmt.Fprintln(stderr, "encode report:", err)
		}
	}

	docs, err := loadGolden(*golden)
	if err != nil || len(docs) == 0 {
		rep.Note = "golden not provisioned: eval/golden/v1 is empty (see eval/README.md); provision the double-labeled slice, then re-run"
		emit()
		return 2
	}
	rep.GoldenDocs = len(docs)

	var samples []sample
	if *predictions == "" {
		rep.Fields = []fieldScore{}
		rep.Note = "no --predictions file: nothing scored (run the extraction over the golden set and pass its output)"
	} else {
		preds, err := loadPredictions(*predictions)
		if err != nil {
			fmt.Fprintln(stderr, "predictions:", err)
			return 1
		}
		var c Counts
		rep.Fields, c, samples = scoreAll(docs, preds)
		rep.Counts = c
		rep.Accuracy = round4(ratio(c.Correct, c.LabeledFields))
		rep.ReviewRate = round4(ratio(c.NeedsReview, c.Predicted))
		rep.AutoApprovedPrecision = round4(ratio(c.AutoApprovedRight, c.AutoApproved))
		rep.HallucinationRate = round4(ratio(c.Hallucinated, c.GroundedChecked))
	}
	if *samplesOut != "" {
		if samples == nil {
			samples = []sample{}
		}
		if err := writeJSON(*samplesOut, samples); err != nil {
			fmt.Fprintln(stderr, "samples-out:", err)
			return 1
		}
	}

	gateOn := (*baselinePath != "" && *maxDrop >= 0) || *minPrecision > 0
	if gateOn {
		var base *report
		if *baselinePath != "" && *maxDrop >= 0 {
			b, err := loadReport(*baselinePath)
			if err != nil {
				fmt.Fprintln(stderr, "baseline:", err)
				return 1
			}
			base = &b
		}
		opts := GateOptions{MaxDropPts: *maxDrop, MinPrecision: *minPrecision}
		rep.Violations = evaluateGate(base, rep, opts)
		rep.Regressed = len(rep.Violations) > 0
		fmt.Fprint(stderr, formatDiff(base, rep, rep.Violations))
		emit()
		if rep.Regressed {
			return 1
		}
		return 0
	}

	if *baselinePath != "" {
		base := loadBaseline(*baselinePath)
		rep.Regressed = base > rep.Accuracy
		if rep.Regressed && *failOnRegression {
			emit()
			fmt.Fprintf(stderr, "regression: accuracy %.3f < baseline %.3f\n", rep.Accuracy, base)
			return 3
		}
	}
	emit()
	return 0
}

func loadReport(path string) (report, error) {
	var r report
	raw, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

func loadBaseline(path string) float64 {
	r, err := loadReport(path)
	if err != nil {
		return 0
	}
	return r.Accuracy
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func writeReport(out string, rep report, stderr io.Writer) {
	if out == "" {
		return
	}
	if err := writeJSON(out, rep); err != nil {
		fmt.Fprintln(stderr, "write report:", err)
	}
}
