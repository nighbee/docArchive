// Command evalrunner scores LLM extraction quality against the golden set.
//
// Pipeline (stub): reads golden/*.json, optionally calls --llm-url,
// compares against --baseline, and writes reports/eval-<sha>.json.
// Without a provisioned golden set it prints a baseline-shaped JSON
// payload (accuracy 0 + note) and exits 2.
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
	Schema     string       `json:"schema"`
	Model      string       `json:"model"`
	LLMURL     string       `json:"llm_url"`
	GoldenDir  string       `json:"golden_dir"`
	GoldenDocs int          `json:"golden_docs"`
	Accuracy   float64      `json:"accuracy"`
	Fields     []fieldScore `json:"fields"`
	Regressed  bool         `json:"regressed"`
	Baseline   string       `json:"baseline,omitempty"`
	Note       string       `json:"note,omitempty"`
	CreatedAt  string       `json:"created_at"`
}

func main() {
	golden := flag.String("golden", "eval/golden/v1", "golden set directory")
	schema := flag.String("schema", "", "extraction schema path")
	llmURL := flag.String("llm-url", "", "LLM base URL (OpenAI-compatible)")
	model := flag.String("model", "", "model name")
	baselinePath := flag.String("baseline", "", "baseline report for regression check")
	failOnRegression := flag.Bool("fail-on-regression", false, "exit 3 when accuracy regresses vs baseline")
	out := flag.String("out", "", "output report path (default reports/eval-<sha>.json)")
	flag.Parse()

	rep := report{
		Schema:    *schema,
		Model:     *model,
		LLMURL:    *llmURL,
		GoldenDir: *golden,
		Baseline:  *baselinePath,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	docs, err := listGolden(*golden)
	if err != nil || len(docs) == 0 {
		rep.Note = "golden not provisioned: eval/golden/v1 is empty (see eval/README.md); provision the double-labeled slice, then re-run"
		writeReport(*out, rep)
		if err := json.NewEncoder(os.Stdout).Encode(rep); err != nil {
			fmt.Fprintln(os.Stderr, "encode report:", err)
		}
		os.Exit(2)
	}
	rep.GoldenDocs = len(docs)

	// TODO(eval): call --llm-url per golden doc, parse extraction JSON,
	// compare fields against golden labels, aggregate accuracy/confidence.
	// Stub scores zero until the scorer lands; shape already matches CI gate.
	rep.Fields = []fieldScore{}
	rep.Note = "stub pipeline: scorer not implemented; wire LLM calls + field comparison"

	if *baselinePath != "" {
		base := loadBaseline(*baselinePath)
		rep.Regressed = base > rep.Accuracy
		if rep.Regressed && *failOnRegression {
			writeReport(*out, rep)
			fmt.Fprintf(os.Stderr, "regression: accuracy %.3f < baseline %.3f\n", rep.Accuracy, base)
			os.Exit(3)
		}
	}

	writeReport(*out, rep)
	if err := json.NewEncoder(os.Stdout).Encode(rep); err != nil {
		fmt.Fprintln(os.Stderr, "encode report:", err)
		os.Exit(1)
	}
}

func listGolden(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var docs []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		docs = append(docs, filepath.Join(dir, e.Name()))
	}
	return docs, nil
}

func loadBaseline(path string) float64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var base report
	if err := json.Unmarshal(raw, &base); err != nil {
		return 0
	}
	return base.Accuracy
}

func writeReport(out string, rep report) {
	if out == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir reports:", err)
		return
	}
	f, err := os.Create(out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "create report:", err)
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
	}
}
