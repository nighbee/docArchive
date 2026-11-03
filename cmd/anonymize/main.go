// Command anonymize is an honest stub: it copies --in to --out byte for
// byte and writes anonymize-report.json documenting what was NOT done.
//
// Real PII scrubbing (BIN shuffle, name replacement, OCR re-render) is
// deferred: TODO(anon-v2) — implement field-aware replacement once the
// registry field map is stable. Do NOT use this stub on real customer
// samples; synth-first (cmd/synthdoc) until the TODO lands.
//
// Usage:
//
//	go run ./cmd/anonymize --in sample.pdf --out anon.pdf
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

type report struct {
	Input  string `json:"input"`
	Output string `json:"output"`
	Bytes  int64  `json:"bytes"`
	Note   string `json:"note"`
}

func main() {
	in := flag.String("in", "", "input file (e.g. sample.pdf)")
	out := flag.String("out", "", "output file (e.g. anon.pdf)")
	flag.Parse()
	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: anonymize --in sample.pdf --out anon.pdf")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read in:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, raw, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write out:", err)
		os.Exit(1)
	}
	rep := report{
		Input: *in, Output: *out, Bytes: int64(len(raw)),
		Note: "TODO(anon-v2): stub copy only — BIN shuffle deferred, no PII scrubbed",
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.WriteFile("anonymize-report.json", append(b, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(1)
	}
	fmt.Println("anonymize: stub copy done; see anonymize-report.json")
}
