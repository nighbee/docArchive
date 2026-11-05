package domain

import (
	"strings"
	"testing"
)

func TestFuzzyFind(t *testing.T) {
	ocr := "Обращение № 1245/21\nТОО «Пример», БИН 000000000000\nпризнать обстоя-\nтельства форс-мажорными"
	tests := []struct {
		name     string
		quote    string
		want     bool
		wantSpan string // optional: verbatim OCR span expected
	}{
		{name: "exact", quote: "Обращение № 1245/21", want: true, wantSpan: "Обращение № 1245/21"},
		{name: "whitespace and case", quote: "тоо  «пример»,\nбин 000000000000", want: true, wantSpan: "ТОО «Пример», БИН 000000000000"},
		{name: "hyphenated line break", quote: "признать обстоятельства", want: true, wantSpan: "признать обстоя-\nтельства"},
		{name: "latin look-alikes for cyrillic", quote: "TOO «Пpимep», БИH 000000000000", want: true},
		{name: "O for zero in BIN", quote: "БИН OOOOOOOOOOOO", want: true},
		{name: "one OCR typo accepted", quote: "Обращениe № 1245/21 ТОО «Пример», БИН 000000000000", want: true},
		{name: "single substitution typo", quote: "признать обстоятельства форс-мажорнымн", want: true},
		{name: "hallucinated quote rejected", quote: "договор расторгнут по соглашению сторон", want: false},
		{name: "paraphrase rejected", quote: "признали обстоятельства непреодолимыми", want: false},
		{name: "short quote must be exact", quote: "Пруиер", want: false},
		{name: "empty never grounds", quote: "  ", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, ok := FuzzyFind(tt.quote, ocr, DefaultGroundingMinRatio)
			if ok != tt.want {
				t.Fatalf("FuzzyFind(%q) ok=%v ratio=%.3f span=%q, want %v", tt.quote, ok, m.Ratio, m.Span, tt.want)
			}
			if ok {
				if ocr[m.Start:m.End] != m.Span {
					t.Fatalf("span offsets inconsistent: %q vs %q", ocr[m.Start:m.End], m.Span)
				}
				if tt.wantSpan != "" && m.Span != tt.wantSpan {
					t.Fatalf("span = %q, want %q", m.Span, tt.wantSpan)
				}
			}
		})
	}
}

func TestFuzzyFindRatioConfigurable(t *testing.T) {
	ocr := "заключен договор поставки товара"
	quote := "заключен догавор паставки товара" // two OCR-ish errors in 32 runes
	if _, ok := FuzzyFind(quote, ocr, 0.99); ok {
		t.Fatal("ratio 0.99 must reject two errors")
	}
	m, ok := FuzzyFind(quote, ocr, 0.9)
	if !ok || m.Ratio >= 1 || m.Ratio < 0.9 {
		t.Fatalf("ratio 0.9 must accept: ok=%v ratio=%v", ok, m.Ratio)
	}
	// Out-of-range ratio falls back to the default.
	if _, ok := FuzzyFind(quote, ocr, 0); !ok {
		t.Fatal("ratio 0 must use the default and accept")
	}
}

func TestFuzzyFindToleratesDroppedQuoteMark(t *testing.T) {
	// The exact matcher (QuoteGrounded) rejects this; fuzzy grounding accepts
	// one dropped quote mark in an 11-rune span (ratio 0.909) but not two
	// edits in the same span.
	if QuoteGrounded("тоо пример", "ТОО «Пример», БИН") {
		t.Fatal("exact matcher must stay strict")
	}
	if _, ok := FuzzyFind("тоо пример", "ТОО «Пример», БИН", DefaultGroundingMinRatio); !ok {
		t.Fatal("one dropped quote mark must ground at 0.9")
	}
	if _, ok := FuzzyFind("тоо прмер", "ТОО «Пример», БИН", DefaultGroundingMinRatio); ok {
		t.Fatal("two edits in a short quote must not ground at 0.9")
	}
}

func TestGroundQuotePages(t *testing.T) {
	pages := []PageText{
		{PageNo: 1, Text: "Обращение № 1245/21"},
		{PageNo: 2, Text: "ТОО «Пример», БИН 123456789012"},
		{PageNo: 3, Text: "Решение: признать обстоятельства форс-мажорными"},
	}
	t.Run("on claimed page", func(t *testing.T) {
		r := GroundQuote("ТОО «Пример», БИН 123456789012", pages, 2, 0.9)
		if !r.Grounded || !r.OnClaimedPage || r.PageNo != 2 || !r.PageChecked {
			t.Fatalf("got %+v", r)
		}
	})
	t.Run("wrong page reports real page", func(t *testing.T) {
		r := GroundQuote("ТОО «Пример», БИН 123456789012", pages, 1, 0.9)
		if !r.Grounded || r.OnClaimedPage || r.PageNo != 2 {
			t.Fatalf("got %+v", r)
		}
	})
	t.Run("claimed page beyond document", func(t *testing.T) {
		r := GroundQuote("признать обстоятельства", pages, 9, 0.9)
		if !r.Grounded || r.OnClaimedPage || r.PageNo != 3 {
			t.Fatalf("got %+v", r)
		}
	})
	t.Run("spanning a page break", func(t *testing.T) {
		r := GroundQuote("1245/21 ТОО «Пример»", pages, 1, 0.9)
		if !r.Grounded || r.PageNo != 1 || !r.OnClaimedPage {
			t.Fatalf("got %+v", r)
		}
	})
	t.Run("not found", func(t *testing.T) {
		r := GroundQuote("иск отклонить полностью", pages, 1, 0.9)
		if r.Grounded || r.Span != "" {
			t.Fatalf("got %+v", r)
		}
	})
	t.Run("text-only cannot check page", func(t *testing.T) {
		r := GroundQuoteText("ТОО «Пример»", JoinPages(pages), 7, 0.9)
		if !r.Grounded || !r.OnClaimedPage || r.PageChecked || r.PageNo != 7 {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestPageAt(t *testing.T) {
	pages := []PageText{{PageNo: 1, Text: "abc"}, {PageNo: 2, Text: ""}, {PageNo: 5, Text: "de"}}
	full := JoinPages(pages) // "abc\n\nde"
	if full != "abc\n\nde" {
		t.Fatalf("JoinPages = %q", full)
	}
	// Offsets 3 and 4 are "\n" separators; a span never starts there
	// (whitespace is not part of the grounding key).
	for off, want := range map[int]int{0: 1, 2: 1, 5: 5, 6: 5} {
		if got := pageAt(pages, off); got != want {
			t.Fatalf("pageAt(%d) = %d, want %d", off, got, want)
		}
	}
}

func TestValueSupported(t *testing.T) {
	tests := []struct {
		name  string
		value any
		span  string
		want  bool
	}{
		{name: "bin present", value: "123456789012", span: "БИН 123456789012", want: true},
		{name: "bin grouped with spaces", value: "123456789012", span: "БИН 1234 5678 9012", want: true},
		{name: "bin with OCR O and l", value: "100000000001", span: "БИН 1OOOOOOOOOOl", want: true},
		{name: "letters-only token not treated as digits", value: "100", span: "lOO", want: false},
		{name: "bin not in quote", value: "123456789013", span: "БИН 123456789012", want: false},
		{name: "wrong case number", value: "1246/21", span: "Обращение № 1245/21", want: false},
		{name: "case number", value: "1245/21", span: "Обращение № 1245/21", want: true},
		{name: "no digits always supported", value: "ТОО «Пример»", span: "совсем другое", want: true},
		{name: "enum supported", value: "recognized", span: "признать", want: true},
		{name: "nil supported", value: nil, span: "", want: true},
		{name: "amount with thousand spaces", value: 1500000.0, span: "сумма 1 500 000 тенге", want: true},
		{name: "amount with dots", value: "1500000", span: "сумма 1.500.000 тенге", want: true},
		{name: "wrong amount", value: 1600000.0, span: "сумма 1 500 000 тенге", want: false},
		{name: "iso date dotted", value: "2026-01-15", span: "договор от 15.01.2026 г.", want: true},
		{name: "iso date short year", value: "2026-01-15", span: "от 15/01/26", want: true},
		{name: "iso date textual ru", value: "2021-04-12", span: "от «12» апреля 2021 г.", want: true},
		{name: "iso date textual kz", value: "2021-04-12", span: "2021 жылғы 12 сәуір", want: true},
		{name: "iso date iso", value: "2026-01-15", span: "date 2026-01-15", want: true},
		{name: "iso date wrong day", value: "2026-01-16", span: "договор от 15.01.2026 г.", want: false},
		{name: "iso date wrong month name", value: "2021-05-12", span: "от «12» апреля 2021 г.", want: false},
		{name: "date with OCR O", value: "2020-10-01", span: "от 01.1O.2O20", want: true},
		{name: "nested object bin checked", value: map[string]any{"name": "ТОО", "bin": "123456789012"}, span: "ТОО, БИН 123456789012", want: true},
		{name: "nested object bin missing", value: map[string]any{"name": "ТОО", "bin": "999999999999"}, span: "ТОО, БИН 123456789012", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValueSupported(tt.value, tt.span); got != tt.want {
				t.Fatalf("ValueSupported(%v, %q) = %v, want %v", tt.value, tt.span, got, tt.want)
			}
		})
	}
}

func TestGroundKeyMapping(t *testing.T) {
	k, s, e := groundKey("  А  Б\n")
	if string(k) != "a б" {
		t.Fatalf("key = %q", string(k))
	}
	if len(s) != len(k) || len(e) != len(k) {
		t.Fatal("offset slices must parallel the key")
	}
	if !strings.HasPrefix("  А  Б\n"[s[0]:], "А") {
		t.Fatal("first key rune must map to А")
	}
}
