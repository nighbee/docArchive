package domain

import (
	"strings"
	"testing"
)

func TestNormalizeQuote(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "collapse whitespace", input: "  ТОО   «Пример»\n\tБИН  ", want: `тоо "пример" бин`},
		{name: "unify quotes", input: "«КТЖ» vs \"КТЖ\" vs 'КТЖ'", want: `"ктж" vs "ктж" vs "ктж"`},
		{name: "case fold", input: "ДОГОВОР Д-101", want: "договор д-101"},
		{name: "empty", input: "   ", want: ""},
		{name: "backticks", input: "`цитата`", want: `"цитата"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeQuote(tt.input); got != tt.want {
				t.Fatalf("want %q, got %q", tt.want, got)
			}
		})
	}
}

func TestQuoteGrounded(t *testing.T) {
	haystack := "Обращение № 1245/21\nТОО «Пример», БИН 000000000000"
	tests := []struct {
		name  string
		quote string
		want  bool
	}{
		{name: "exact substring", quote: "Обращение № 1245/21", want: true},
		{name: "quote style agnostic", quote: "\"Пример\"", want: true},
		{name: "case agnostic", quote: "тоо пример", want: false}, // comma splits the haystack
		{name: "case agnostic contiguous", quote: "ТОО «ПРИМЕР»", want: true},
		{name: "missing text", quote: "не существует", want: false},
		{name: "empty never grounds", quote: "   ", want: false},
		{name: "whitespace agnostic", quote: "БИН   000000000000", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := QuoteGrounded(tt.quote, haystack); got != tt.want {
				t.Fatalf("want %v for %q", tt.want, tt.quote)
			}
		})
	}
	if !strings.Contains(haystack, "1245") {
		t.Fatal("fixture sanity")
	}
}
