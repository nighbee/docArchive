package main

import (
	"bytes"
	"fmt"
)

// synthFile is an in-memory upload.
type synthFile struct {
	Name  string
	Body  []byte
	Pages int
}

// synthPDF builds a minimal valid text PDF with the given page count. The
// index is embedded in the text so every file has a distinct sha256 (the API
// de-duplicates by hash). cmd/synthdoc is a package main emitting .txt
// fixtures, so it cannot be imported and is not suitable for the upload API.
func synthPDF(index, pages int) synthFile {
	if pages < 1 {
		pages = 1
	}
	var objs []string
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>")
	kids := ""
	for p := 0; p < pages; p++ {
		kids += fmt.Sprintf("%d 0 R ", 4+2*p)
	}
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, pages))
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for p := 0; p < pages; p++ {
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*p))
		text := fmt.Sprintf("BT /F1 14 Tf 60 780 Td (Case KZ-%06d page %d of %d) Tj 0 -24 Td (BIN %012d) Tj ET", index, p+1, pages, 100000000000+index)
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text))
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return synthFile{Name: fmt.Sprintf("synth-%05d.pdf", index), Body: buf.Bytes(), Pages: pages}
}
