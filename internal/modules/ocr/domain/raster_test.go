package domain

import (
	"errors"
	"testing"
)

func TestTextLayerUsable(t *testing.T) {
	var nilLayer *TextLayer
	if nilLayer.Usable(1) || nilLayer.Chars() != 0 {
		t.Fatal("nil layer is never usable")
	}
	l := &TextLayer{Text: "  ab c\n d \t"}
	if l.Chars() != 4 {
		t.Fatalf("chars = %d, want 4 (whitespace ignored)", l.Chars())
	}
	if !l.Usable(4) || l.Usable(5) {
		t.Fatal("threshold is >= minChars")
	}
	if l.Usable(0) || l.Usable(-1) {
		t.Fatal("minChars <= 0 disables the shortcut")
	}
}

func TestTextLayerPageResult(t *testing.T) {
	l := &TextLayer{Text: "Қазақстан\nline", Lines: []Line{{Text: "Қазақстан", BBox: [4]int{1, 2, 3, 4}}, {Text: "line"}}}
	r := l.PageResult()
	if r.Engine != EnginePDFText || r.Confidence != 1 || r.Lang != "kaz" || len(r.Lines) != 2 {
		t.Fatalf("result = %+v", r)
	}
	if r.Lines[0].Confidence != 1 || r.Lines[0].BBox != [4]int{1, 2, 3, 4} {
		t.Fatalf("line = %+v", r.Lines[0])
	}
	// Text without boxes keeps the text as zero-box lines.
	r = (&TextLayer{Text: "a\n\nb"}).PageResult()
	if len(r.Lines) != 2 || r.Lines[0].Text != "a" || r.Lines[1].Text != "b" {
		t.Fatalf("lines = %+v", r.Lines)
	}
}

func TestCheckRasterSourceAndHelpers(t *testing.T) {
	ok := []struct{ ct, data string }{
		{"application/pdf", "%PDF-1.7 objstm"},
		{"image/tiff", "II*\x00..."},
		{"image/tiff", "MM\x00*..."},
	}
	for _, c := range ok {
		if err := CheckRasterSource(c.ct, []byte(c.data)); err != nil {
			t.Fatalf("%s %q: %v", c.ct, c.data, err)
		}
	}
	bad := []struct{ ct, data string }{
		{"application/pdf", ""}, {"application/pdf", "PK\x03\x04"},
		{"image/tiff", "\x89PNG"}, {"image/png", "\x89PNG"},
	}
	for _, c := range bad {
		if err := CheckRasterSource(c.ct, []byte(c.data)); !errors.Is(err, ErrUnreadableFile) {
			t.Fatalf("%s %q: want unreadable, got %v", c.ct, c.data, err)
		}
	}
	if !NeedsRaster("application/pdf") || !NeedsRaster("image/tiff") || NeedsRaster("image/png") || NeedsRaster("image/jpeg") {
		t.Fatal("NeedsRaster")
	}
	for in, want := range map[int]int{0: 300, -5: 300, 10: 72, 200: 200, 9000: 600} {
		if got := ClampDPI(in); got != want {
			t.Fatalf("ClampDPI(%d) = %d, want %d", in, got, want)
		}
	}
}
