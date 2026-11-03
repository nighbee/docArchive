package application

// buildSimpleXLSX renders a minimal valid .xlsx (ZIP of SpreadsheetML parts)
// with stdlib-only code: no excelize dependency, deterministic output for
// tests. Strings go through the shared string table; NULL cells are skipped.

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"strconv"
	"strings"
)

func buildSimpleXLSX(cols []string, rows []map[string]string) ([]byte, error) {
	// Shared strings table in first-seen order. Cells are GuardCell-wrapped
	// here too (defense in depth: callers pass raw values).
	guard := func(s string) string {
		if len(s) == 0 {
			return s
		}
		switch s[0] {
		case '=', '+', '-', '@':
			return "'" + s
		default:
			return s
		}
	}
	idxOf := map[string]int{}
	var stringsList []string
	intern := func(s string) int {
		if i, ok := idxOf[s]; ok {
			return i
		}
		idxOf[s] = len(stringsList)
		stringsList = append(stringsList, s)
		return len(stringsList) - 1
	}
	for _, c := range cols {
		intern(c)
	}
	for _, r := range rows {
		for _, c := range cols {
			intern(guard(r[c]))
		}
	}

	var sheet strings.Builder
	sheet.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sheet.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	writeRow := func(n int, vals []string) {
		sheet.WriteString(`<row r="` + strconv.Itoa(n) + `">`)
		for i, v := range vals {
			sheet.WriteString(`<c r="` + colName(i) + strconv.Itoa(n) + `" t="s"><v>` + strconv.Itoa(intern(v)) + `</v></c>`)
		}
		sheet.WriteString(`</row>`)
	}
	writeRow(1, cols)
	for i, r := range rows {
		vals := make([]string, len(cols))
		for j, c := range cols {
			vals[j] = guard(r[c])
		}
		writeRow(i+2, vals)
	}
	sheet.WriteString(`</sheetData></worksheet>`)

	var sst strings.Builder
	sst.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sst.WriteString(`<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="` +
		strconv.Itoa(len(stringsList)*(len(rows)+1)) + `" uniqueCount="` + strconv.Itoa(len(stringsList)) + `">`)
	for _, s := range stringsList {
		sst.WriteString(`<si><t xml:space="preserve">` + EscapeTextString(s) + `</t></si>`)
	}
	sst.WriteString(`</sst>`)

	parts := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
			`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
			`</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
			`</Relationships>`,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<sheets><sheet name="cases" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>` +
			`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
			`</Relationships>`,
		"xl/worksheets/sheet1.xml": `<placeholder/>`,
		"xl/sharedStrings.xml":     `<placeholder/>`,
		"xl/styles.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><fills count="1"><fill><patternFill patternType="none"/></fill></fills><borders count="1"><border/></borders><cellStyleXfs count="1"><xf/></cellStyleXfs><cellXfs count="1"><xf/></cellXfs></styleSheet>`,
	}
	parts["xl/worksheets/sheet1.xml"] = sheet.String()
	parts["xl/sharedStrings.xml"] = sst.String()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	order := []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml",
		"xl/_rels/workbook.xml.rels", "xl/worksheets/sheet1.xml",
		"xl/sharedStrings.xml", "xl/styles.xml"}
	for _, name := range order {
		w, err := zw.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(parts[name])); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func colName(i int) string {
	// 0 -> A ... 25 -> Z, 26 -> AA (enough for the 12-column allowlist).
	s := ""
	i++
	for i > 0 {
		i--
		s = string(rune('A'+i%26)) + s
		i /= 26
	}
	return s
}

// EscapeTextString renders s with XML escaping (thin wrapper documenting
// that shared-string contents are always escaped).
func EscapeTextString(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
