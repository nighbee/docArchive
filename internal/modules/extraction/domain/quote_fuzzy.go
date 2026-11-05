package domain

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefaultGroundingMinRatio is the default similarity a quote must reach
// against the OCR text to count as grounded (plan C2: Levenshtein ratio
// ≥ 0.9 after normalisation). One OCR error in a 10+ character quote passes;
// a paraphrased or invented quote does not.
const DefaultGroundingMinRatio = 0.9

// minFuzzyKeyLen: quotes shorter than this (after normalisation) must match
// exactly; a tolerance on very short quotes would ground almost anything.
const minFuzzyKeyLen = 8

// PageText is one page's OCR text (pages.page_no, pages.ocr_text).
type PageText struct {
	PageNo int
	Text   string
}

// Match is a located quote inside a haystack.
type Match struct {
	Start, End int     // byte offsets of the matched span in the haystack
	Span       string  // haystack[Start:End], the verbatim OCR text
	Ratio      float64 // 1 - edit distance / max(len(quote), len(span)), in normalised runes
}

// GroundResult is the outcome of grounding one LLM quote.
type GroundResult struct {
	Grounded bool
	Ratio    float64
	Span     string // verbatim OCR text that matched (empty when not grounded)
	// PageNo is the page holding the start of the span; it equals the
	// claimed page when per-page text is unknown.
	PageNo int
	// PageChecked is true when per-page text was available, i.e. the page
	// claim could actually be verified.
	PageChecked bool
	// OnClaimedPage is true when the span lies on the claimed page_no (or
	// the page could not be checked).
	OnClaimedPage bool
}

// JoinPages concatenates page texts with "\n" in the given order (the same
// shape the repository's OCRText produces).
func JoinPages(pages []PageText) string {
	var sb strings.Builder
	for i, p := range pages {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(p.Text)
	}
	return sb.String()
}

// GroundQuoteText grounds a quote against plain text whose page layout is
// unknown: the page claim cannot be checked and is taken at face value.
func GroundQuoteText(quote, haystack string, claimedPage int, minRatio float64) GroundResult {
	m, ok := FuzzyFind(quote, haystack, minRatio)
	if !ok {
		return GroundResult{PageNo: claimedPage}
	}
	return GroundResult{Grounded: true, Ratio: m.Ratio, Span: m.Span, PageNo: claimedPage, OnClaimedPage: true}
}

// GroundQuote grounds a quote against per-page OCR text. The claimed page is
// searched first; otherwise the whole document (joined with "\n", so quotes
// that straddle a page break are found too) and the span's page is reported.
// With no pages it degrades to an always-failing search on empty text.
func GroundQuote(quote string, pages []PageText, claimedPage int, minRatio float64) GroundResult {
	for _, p := range pages {
		if p.PageNo != claimedPage {
			continue
		}
		if m, ok := FuzzyFind(quote, p.Text, minRatio); ok {
			return GroundResult{Grounded: true, Ratio: m.Ratio, Span: m.Span, PageNo: p.PageNo, PageChecked: true, OnClaimedPage: true}
		}
		break
	}
	full := JoinPages(pages)
	m, ok := FuzzyFind(quote, full, minRatio)
	if !ok {
		return GroundResult{PageNo: claimedPage, PageChecked: len(pages) > 0}
	}
	page := pageAt(pages, m.Start)
	return GroundResult{
		Grounded: true, Ratio: m.Ratio, Span: m.Span, PageNo: page,
		PageChecked: true, OnClaimedPage: page == claimedPage,
	}
}

// pageAt maps a byte offset in JoinPages(pages) to its page number.
func pageAt(pages []PageText, off int) int {
	pos := 0
	for i, p := range pages {
		end := pos + len(p.Text)
		if off < end || i == len(pages)-1 {
			return p.PageNo
		}
		pos = end + 1 // the "\n" separator
	}
	return 0
}

// FuzzyFind locates quote in haystack after grounding normalisation
// (case, whitespace, quote marks, dashes, end-of-line hyphenation, and the
// OCR confusables Cyrillic↔Latin look-alikes, 0/O, 1/l/I). An exact
// normalised hit has ratio 1; otherwise the best approximate substring
// (Sellers' edit-distance search) must reach minRatio. Quotes shorter than
// minFuzzyKeyLen normalised runes must match exactly.
func FuzzyFind(quote, haystack string, minRatio float64) (Match, bool) {
	if minRatio <= 0 || minRatio > 1 {
		minRatio = DefaultGroundingMinRatio
	}
	q, _, _ := groundKey(quote)
	if len(q) == 0 {
		return Match{}, false
	}
	h, hStart, hEnd := groundKey(haystack)
	if len(h) == 0 {
		return Match{}, false
	}
	// Exact normalised substring first (cheap, the common case).
	if i := indexRunes(h, q); i >= 0 {
		a, b := hStart[i], hEnd[i+len(q)-1]
		return Match{Start: a, End: b, Span: haystack[a:b], Ratio: 1}, true
	}
	if len(q) < minFuzzyKeyLen {
		return Match{}, false
	}
	dist, s, e := sellers(q, h)
	if e <= s {
		return Match{}, false
	}
	denom := len(q)
	if e-s > denom {
		denom = e - s
	}
	ratio := 1 - float64(dist)/float64(denom)
	if ratio < minRatio {
		return Match{}, false
	}
	a, b := hStart[s], hEnd[e-1]
	return Match{Start: a, End: b, Span: haystack[a:b], Ratio: ratio}, true
}

// sellers returns the minimal edit distance of q against any substring of h
// and that substring's rune bounds [start, end). Ties keep the earliest end.
// O(len(q)·len(h)) time, O(len(q)) memory.
func sellers(q, h []rune) (dist, start, end int) {
	m := len(q)
	prev := make([]int, m+1)
	cur := make([]int, m+1)
	prevS := make([]int, m+1)
	curS := make([]int, m+1)
	for i := 0; i <= m; i++ {
		prev[i] = i
		prevS[i] = 0
	}
	best, bestS, bestE := prev[m], 0, 0
	for j := 0; j < len(h); j++ {
		cur[0], curS[0] = 0, j+1
		for i := 1; i <= m; i++ {
			cost := 1
			if q[i-1] == h[j] {
				cost = 0
			}
			v, s := prev[i-1]+cost, prevS[i-1] // substitute / match
			if d := prev[i] + 1; d < v {       // extra haystack char inside span
				v, s = d, prevS[i]
			}
			if d := cur[i-1] + 1; d < v { // quote char missing from haystack
				v, s = d, curS[i-1]
			}
			cur[i], curS[i] = v, s
		}
		if cur[m] < best {
			best, bestS, bestE = cur[m], curS[m], j+1
		}
		prev, cur = cur, prev
		prevS, curS = curS, prevS
	}
	return best, bestS, bestE
}

func indexRunes(h, q []rune) int {
	hs, qs := string(h), string(q)
	i := strings.Index(hs, qs)
	if i < 0 {
		return -1
	}
	return utf8.RuneCountInString(hs[:i])
}

// srcRune is one source rune with its byte range.
type srcRune struct {
	r    rune
	a, b int
}

// groundKey normalises s for grounding and returns, per key rune, the byte
// range of the source rune(s) it came from, so a key match maps back to the
// verbatim OCR span.
func groundKey(s string) (key []rune, start, end []int) {
	src := make([]srcRune, 0, len(s))
	for i, r := range s {
		src = append(src, srcRune{r: r, a: i, b: i + utf8.RuneLen(r)})
	}
	pendingSpace := false
	spaceAt, spaceEnd := 0, 0
	emit := func(r rune, a, b int) {
		if pendingSpace && len(key) > 0 {
			key = append(key, ' ')
			start = append(start, spaceAt)
			end = append(end, spaceEnd)
		}
		pendingSpace = false
		key = append(key, r)
		start = append(start, a)
		end = append(end, b)
	}
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case c.r == '­': // soft hyphen: invisible
			continue
		case isDash(c.r) && hyphenatedBreak(src, i):
			// "заклю-\nчила" → "заключила": skip the dash and the break.
			j := i + 1
			for j < len(src) && unicode.IsSpace(src[j].r) {
				j++
			}
			i = j - 1
			continue
		case unicode.IsSpace(c.r):
			if !pendingSpace {
				spaceAt, spaceEnd = c.a, c.b
			}
			pendingSpace = true
			continue
		}
		emit(foldRune(c.r), c.a, c.b)
	}
	return key, start, end
}

// hyphenatedBreak reports a dash followed by horizontal space, a newline,
// any whitespace and then a letter (an end-of-line word break).
func hyphenatedBreak(src []srcRune, i int) bool {
	if i == 0 || !unicode.IsLetter(src[i-1].r) {
		return false
	}
	sawNL := false
	for j := i + 1; j < len(src); j++ {
		r := src[j].r
		if r == '\n' || r == '\r' {
			sawNL = true
			continue
		}
		if unicode.IsSpace(r) {
			continue
		}
		return sawNL && unicode.IsLetter(r)
	}
	return false
}

func isDash(r rune) bool {
	switch r {
	case '-', '‐', '‑', '‒', '–', '—', '−', '¬':
		return true
	}
	return false
}

// foldRune lower-cases and maps quote marks, dashes and OCR confusables to
// one canonical rune. Applied identically to quote and haystack.
func foldRune(r rune) rune {
	switch r {
	case '«', '»', '"', '\'', '`', '“', '”', '‘', '’', '„':
		return '"'
	}
	if isDash(r) {
		return '-'
	}
	r = unicode.ToLower(r)
	switch r {
	// Cyrillic letters whose glyphs match Latin ones (upper or lower case).
	case 'а':
		return 'a'
	case 'в':
		return 'b'
	case 'е', 'ё':
		return 'e'
	case 'к':
		return 'k'
	case 'м':
		return 'm'
	case 'н':
		return 'h'
	case 'р':
		return 'p'
	case 'с':
		return 'c'
	case 'т':
		return 't'
	case 'у':
		return 'y'
	case 'х':
		return 'x'
	case 'п':
		return 'n'
	// 0/O and 1/l/I/і (Kazakh і included).
	case 'о', 'o':
		return '0'
	case 'l', 'i', 'і', '|', 'ӏ':
		return '1'
	}
	return r
}

// ---------------------------------------------------------------------------
// Value support: the value's digits / BIN / date must appear in the quote.
// ---------------------------------------------------------------------------

// ValueSupported reports whether every numeric part of value (digit runs,
// BINs, ISO dates — also inside nested objects/arrays) is present in span,
// the verbatim OCR text the quote matched. Values without digits are not
// checked (names, enums) and are always supported. This closes the
// "wrong value, copied quote" hole (plan C2).
func ValueSupported(value any, span string) bool {
	for _, leaf := range scalarLeaves(value) {
		if !leafSupported(leaf, span) {
			return false
		}
	}
	return true
}

func scalarLeaves(v any) []string {
	switch t := v.(type) {
	case nil, bool:
		return nil
	case string:
		return []string{t}
	case float64:
		return []string{strconv.FormatFloat(t, 'f', -1, 64)}
	case float32:
		return []string{strconv.FormatFloat(float64(t), 'f', -1, 32)}
	case int:
		return []string{strconv.Itoa(t)}
	case int64:
		return []string{strconv.FormatInt(t, 10)}
	case interface{ String() string }: // json.Number
		return []string{t.String()}
	case map[string]any:
		var out []string
		for _, x := range t {
			out = append(out, scalarLeaves(x)...)
		}
		return out
	case []any:
		var out []string
		for _, x := range t {
			out = append(out, scalarLeaves(x)...)
		}
		return out
	}
	return nil
}

var isoDateRe = regexp.MustCompile(`^\s*(\d{4})-(\d{2})-(\d{2})\s*$`)

func leafSupported(leaf, span string) bool {
	if m := isoDateRe.FindStringSubmatch(leaf); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		if IsValidDate(strings.TrimSpace(leaf)) {
			return dateInText(y, mo, d, span)
		}
	}
	runs := digitRuns(leaf)
	if len(runs) == 0 {
		return true
	}
	fixed := fixDigitConfusables(span)
	variants := []string{
		joinDigitGroups(fixed, "   "),
		joinDigitGroups(fixed, "   .,'"),
	}
	for _, r := range runs {
		ok := false
		for _, v := range variants {
			if strings.Contains(v, r) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func digitRuns(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			cur.WriteRune(r)
			continue
		}
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// fixDigitConfusables maps O/о→0 and l/I/і/|→1 inside numeric tokens: a
// maximal run of digits and those look-alikes that holds at least one real
// digit ("2О21" → "2021", "1OOOOOOOOOOl" → "100000000001"). Words such as
// "Ромашка" or "lol" are left alone.
func fixDigitConfusables(s string) string {
	rs := []rune(s)
	digitLike := func(r rune) (rune, bool) {
		switch {
		case r >= '0' && r <= '9':
			return r, true
		case r == 'O' || r == 'o' || r == 'О' || r == 'о':
			return '0', true
		case r == 'l' || r == 'I' || r == 'і' || r == 'І' || r == '|':
			return '1', true
		}
		return r, false
	}
	for i := 0; i < len(rs); {
		if _, ok := digitLike(rs[i]); !ok {
			i++
			continue
		}
		j, hasDigit := i, false
		for j < len(rs) {
			if _, ok := digitLike(rs[j]); !ok {
				break
			}
			if rs[j] >= '0' && rs[j] <= '9' {
				hasDigit = true
			}
			j++
		}
		if hasDigit {
			for k := i; k < j; k++ {
				rs[k], _ = digitLike(rs[k])
			}
		}
		i = j
	}
	return string(rs)
}

// joinDigitGroups removes separator runes that sit between two digits
// ("1 500 000" → "1500000", "1234 5678 9012" → "123456789012").
func joinDigitGroups(s, seps string) string {
	rs := []rune(s)
	var sb strings.Builder
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if strings.ContainsRune(seps, r) && i > 0 && rs[i-1] >= '0' && rs[i-1] <= '9' {
			j := i
			for j < len(rs) && strings.ContainsRune(seps, rs[j]) {
				j++
			}
			if j < len(rs) && rs[j] >= '0' && rs[j] <= '9' && j-i == 1 {
				i = j - 1
				continue
			}
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

var (
	numDateRe  = regexp.MustCompile(`(\d{1,2})\s*[./\-]\s*(\d{1,2})\s*[./\-]\s*(\d{4}|\d{2})`)
	isoInText  = regexp.MustCompile(`(\d{4})\s*[./\-]\s*(\d{1,2})\s*[./\-]\s*(\d{1,2})`)
	textDateRe = regexp.MustCompile(`(\d{1,2})\s*["«»“”]?\s*(\p{L}+)\s*(\d{4})`)
	kzDateRe   = regexp.MustCompile(`(\d{4})\s*(?:ж\.?|жыл\p{L}*)?\s*["«»“”]?\s*(\d{1,2})\s*["«»“”]?\s*(\p{L}+)`)
)

var monthStems = []struct {
	stem string
	m    int
}{
	{"январ", 1}, {"феврал", 2}, {"март", 3}, {"апрел", 4}, {"мая", 5}, {"май", 5},
	{"июн", 6}, {"июл", 7}, {"август", 8}, {"сентябр", 9}, {"октябр", 10},
	{"ноябр", 11}, {"декабр", 12},
	{"қаңтар", 1}, {"ақпан", 2}, {"наурыз", 3}, {"сәуір", 4}, {"мамыр", 5},
	{"маусым", 6}, {"шілде", 7}, {"тамыз", 8}, {"қыркүйек", 9}, {"қазан", 10},
	{"қараша", 11}, {"желтоқсан", 12},
}

func monthByName(word string) int {
	w := strings.ToLower(word)
	for _, ms := range monthStems {
		if strings.HasPrefix(w, ms.stem) {
			return ms.m
		}
	}
	return 0
}

// dateInText reports whether text mentions the date y-m-d in a common
// RU/KZ form: 15.01.2026, 15/01/26, 2026-01-15, «15» января 2026 г.,
// 2026 жылғы 15 қаңтар.
func dateInText(y, m, d int, text string) bool {
	t := fixDigitConfusables(text)
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	year := func(s string) int {
		n := atoi(s)
		if len(s) == 2 {
			n += 2000
		}
		return n
	}
	for _, g := range numDateRe.FindAllStringSubmatch(t, -1) {
		if atoi(g[1]) == d && atoi(g[2]) == m && year(g[3]) == y {
			return true
		}
	}
	for _, g := range isoInText.FindAllStringSubmatch(t, -1) {
		if atoi(g[1]) == y && atoi(g[2]) == m && atoi(g[3]) == d {
			return true
		}
	}
	for _, g := range textDateRe.FindAllStringSubmatch(t, -1) {
		if atoi(g[1]) == d && monthByName(g[2]) == m && atoi(g[3]) == y {
			return true
		}
	}
	for _, g := range kzDateRe.FindAllStringSubmatch(t, -1) {
		if atoi(g[1]) == y && atoi(g[2]) == d && monthByName(g[3]) == m {
			return true
		}
	}
	return false
}
