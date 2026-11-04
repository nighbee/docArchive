// Package storage is the S3-compatible object store client (MinIO on-prem).
// keys.go fixes the object-key convention shared by every layer:
//
//	raw/{batch}/{upload}/{file}   original uploads (upload = stateless ticket id prefix)
//	pages/{doc}/{n}.png            rendered pages
//	exports/{id}.xlsx              export artifacts + registry-import staging
//	ocr/{doc}.json                 raw OCR engine dumps
package storage

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Object key constructors. Callers pass already-sanitized segments.

func RawKey(batchID uuid.UUID, uploadID, filename string) string {
	return path.Join("raw", batchID.String(), uploadID, filename)
}

func PageKey(docID uuid.UUID, pageNo int) string {
	return path.Join("pages", docID.String(), fmt.Sprintf("%d.png", pageNo))
}

func ExportKey(exportID string) string {
	return path.Join("exports", exportID+".xlsx")
}

func OCRDumpKey(docID uuid.UUID) string {
	return path.Join("ocr", docID.String()+".json")
}

// SanitizeFilename strips path traversal, NUL bytes and control characters,
// caps length at 255 bytes (UTF-8 safe), and preserves Cyrillic/Unicode
// letters, digits and friendly punctuation. Never logs file bytes.
func SanitizeFilename(name string) string {
	n := strings.TrimSpace(name)
	n = strings.ReplaceAll(n, "\x00", "")
	// Take only the last path segment (kills "../" and "a/b" tricks).
	n = n[strings.LastIndexAny(n, "/\\")+1:]
	var b strings.Builder
	for _, r := range n {
		switch {
		case r < 0x20 || r == 0x7f:
			continue // control chars
		case r == '<' || r == '>' || r == ':' || r == '"' || r == '|' || r == '?' || r == '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	n = strings.Trim(b.String(), " .")
	if n == "" || n == "." || n == ".." {
		n = "file"
	}
	if len(n) > 255 {
		// Preserve the extension: split it off BEFORE truncating so long
		// multibyte basenames (TC-EDGE-08) keep ".pdf" instead of losing it
		// past the byte cut.
		ext := ""
		if i := strings.LastIndex(n, "."); i > 0 && len(n)-i <= 16 {
			ext = n[i:]
			n = n[:i]
		}
		n = truncateUTF8(n, 255-len(ext)) + ext
		if len(n) > 255 {
			n = truncateUTF8(n, 255)
		}
	}
	return n
}

func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.ValidString(s[:cut]) {
		cut--
	}
	return s[:cut]
}
