// OCR engine pure-helper coverage: lang/dpi defaults, joinLines,
// DetectLang fallback, bbox aliasing, flat-shape edge cases. No network
// beyond the existing httptest fixtures (engines_test.go style).
package infrastructure

import (
	"testing"

	"docarchive/internal/modules/ocr/domain"
)

func TestLangDPIHelpers(t *testing.T) {
	if got := tesseractLang("kaz"); got != "kaz" {
		t.Fatalf("tesseractLang kaz = %q want kaz", got)
	}
	if got := tesseractLang("rus"); got != "rus" {
		t.Fatalf("tesseractLang rus = %q want rus", got)
	}
	if got := tesseractLang("eng"); got != "eng" {
		t.Fatalf("tesseractLang eng = %q want eng", got)
	}
	if got := tesseractLang(""); got != "kaz" {
		t.Fatalf("tesseractLang empty = %q want kaz (endpoint is the Kazakh fallback)", got)
	}
	if got := paddleLang("kaz"); got != "kaz" {
		t.Fatalf("paddleLang hint = %q want kaz", got)
	}
	if got := paddleLang(""); got != "rus" {
		t.Fatalf("paddleLang empty = %q want rus", got)
	}
	for _, tc := range []struct {
		name string
		in   int
		want int
	}{
		{name: "zero defaults", in: 0, want: 300},
		{name: "negative defaults", in: -5, want: 300},
		{name: "positive passthrough", in: 150, want: 150},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := paddleDPI(tc.in); got != tc.want {
				t.Fatalf("paddleDPI(%d) = %d want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestJoinLinesShapes(t *testing.T) {
	if got := joinLines(nil); got != "" {
		t.Fatalf("joinLines(nil) = %q want empty", got)
	}
	lines := []domain.Line{{Text: "a"}, {Text: "b"}, {Text: "c"}}
	if got := joinLines(lines); got != "a\nb\nc" {
		t.Fatalf("joinLines = %q want a\\nb\\nc", got)
	}
	if got := joinPaddleLines(nil); got != "" {
		t.Fatalf("joinPaddleLines(nil) = %q want empty", got)
	}
	if got := joinPaddleLines(lines); got != "a\nb\nc" {
		t.Fatalf("joinPaddleLines = %q want a\\nb\\nc", got)
	}
}

func TestNormalizePaddleLines_Edges(t *testing.T) {
	t.Run("empty response no lines", func(t *testing.T) {
		if got := normalizePaddleLines(paddleResponse{}); len(got) != 0 {
			t.Fatalf("want no lines, got %+v", got)
		}
	})
	t.Run("box alias preferred when bbox zero", func(t *testing.T) {
		out := normalizePaddleLines(paddleResponse{Lines: []paddleLine{
			{Text: "x", Box: [4]int{1, 2, 3, 4}},
		}})
		if len(out) != 1 || out[0].BBox != [4]int{1, 2, 3, 4} {
			t.Fatalf("box alias not applied: %+v", out)
		}
	})
	t.Run("bbox wins over box", func(t *testing.T) {
		out := normalizePaddleLines(paddleResponse{Lines: []paddleLine{
			{Text: "x", BBox: [4]int{9, 9, 9, 9}, Box: [4]int{1, 2, 3, 4}},
		}})
		if out[0].BBox != [4]int{9, 9, 9, 9} {
			t.Fatalf("bbox must win: %+v", out)
		}
	})
	t.Run("flat text without boxes", func(t *testing.T) {
		out := normalizePaddleLines(paddleResponse{Text: "one\ntwo", Confidence: 0.5})
		if len(out) != 2 {
			t.Fatalf("want 2 lines, got %+v", out)
		}
		if out[1].Text != "two" || out[1].BBox != [4]int{} {
			t.Fatalf("second line wrong: %+v", out[1])
		}
	})
	t.Run("flat boxes longer than lines ignored", func(t *testing.T) {
		out := normalizePaddleLines(paddleResponse{
			Text: "one", Boxes: [][]int{{0, 0, 4, 4}, {1, 1}}, Confidence: 0.5,
		})
		if len(out) != 1 || out[0].BBox != [4]int{0, 0, 4, 4} {
			t.Fatalf("bad box rows must be ignored: %+v", out)
		}
	})
}

func TestEngineNames(t *testing.T) {
	if NewDevMock("http://x", 0).Name() != "devmock" {
		t.Fatal("devmock name")
	}
	if NewPaddle("http://x", 0).Name() != "paddle" {
		t.Fatal("paddle name")
	}
	if NewTesseract("http://x", 0).Name() != "tesseract" {
		t.Fatal("tesseract name")
	}
}
