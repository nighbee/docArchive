package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Deterministic, pure field validators (WP-C). No I/O; the clock is injected
// through the *At variants so tests are reproducible. Canonical forms:
//   - BIN/IIN: 12 ASCII digits;
//   - dates: ISO "2006-01-02";
//   - case number: "<digits>/<yy|yyyy>";
//   - outcome: one of ValidOutcomes;
//   - circumstance: one of ValidCircumstances.

// Plausibility bounds for dates found in the corpus.
var (
	// MinPlausibleDate is the lower bound for filing/period dates.
	MinPlausibleDate = time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	// MinPlausibleContractDate is looser: a contract may predate the dispute.
	MinPlausibleContractDate = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
)

// Canonical circumstance categories (closed list).
const (
	CircPandemic = "pandemic_restrictions"
	CircSupply   = "supply_disruption"
	CircBorder   = "border_closure"
	CircOther    = "other"
)

// ValidCircumstances is the closed circumstance list.
var ValidCircumstances = []string{CircPandemic, CircSupply, CircBorder, CircOther}

const isoLayout = "2006-01-02"

// ---------------------------------------------------------------- BIN / IIN

var ocrDigit = map[rune]rune{
	'O': '0', 'o': '0', 'О': '0', 'о': '0', 'Q': '0', 'D': '0',
	'I': '1', 'l': '1', '|': '1', '!': '1', 'і': '1', 'І': '1',
	'Z': '2', 'z': '2',
	'З': '3', 'з': '3',
	'S': '5', 's': '5',
	'G': '6', 'b': '6', 'б': '6',
	'B': '8', 'В': '8',
	'g': '9', 'q': '9',
}

// NormalizeDigits strips whitespace/separators and maps common OCR
// confusables (O->0, l/I->1, S->5 ...) to digits. ok is false when any other
// character remains or the result is empty.
func NormalizeDigits(s string) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case unicode.IsSpace(r) || r == '-' || r == '.' || r == '_':
			// separator
		default:
			d, found := ocrDigit[r]
			if !found {
				return "", false
			}
			b.WriteRune(d)
		}
	}
	return b.String(), b.Len() > 0
}

// BINChecksumOK verifies the control digit of a 12-digit BIN/IIN (RK
// algorithm: weights 1..11, remainder mod 11; if 10, second pass with
// weights 3..11,1,2; a second 10 means the number is invalid).
func BINChecksumOK(d string) bool {
	if len(d) != 12 {
		return false
	}
	var v [12]int
	for i := 0; i < 12; i++ {
		if d[i] < '0' || d[i] > '9' {
			return false
		}
		v[i] = int(d[i] - '0')
	}
	sum := 0
	for i := 0; i < 11; i++ {
		sum += v[i] * (i + 1)
	}
	c := sum % 11
	if c == 10 {
		w2 := [11]int{3, 4, 5, 6, 7, 8, 9, 10, 11, 1, 2}
		sum = 0
		for i := 0; i < 11; i++ {
			sum += v[i] * w2[i]
		}
		c = sum % 11
		if c == 10 {
			return false
		}
	}
	return c == v[11]
}

// ValidateBIN normalises OCR noise and checks length and control digit.
// canonical is the 12-digit string when one could be recovered, otherwise the
// trimmed input.
func ValidateBIN(raw string) (canonical string, problems []string) {
	trimmed := strings.TrimSpace(raw)
	d, ok := NormalizeDigits(trimmed)
	if !ok {
		return trimmed, []string{"BIN/IIN contains non-digit characters"}
	}
	if len(d) != 12 {
		return d, []string{fmt.Sprintf("BIN/IIN must have 12 digits, got %d", len(d))}
	}
	if d == "000000000000" || !BINChecksumOK(d) {
		return d, []string{"BIN/IIN control digit mismatch"}
	}
	return d, nil
}

// ---------------------------------------------------------------- dates

var monthForms = map[string]int{
	"январь": 1, "января": 1, "февраль": 2, "февраля": 2, "март": 3, "марта": 3,
	"апрель": 4, "апреля": 4, "май": 5, "мая": 5, "июнь": 6, "июня": 6,
	"июль": 7, "июля": 7, "август": 8, "августа": 8, "сентябрь": 9, "сентября": 9,
	"октябрь": 10, "октября": 10, "ноябрь": 11, "ноября": 11, "декабрь": 12, "декабря": 12,
}

// Kazakh month stems (suffix-tolerant prefix match: "сәуірде", "наурызда").
var kzMonthStems = []struct {
	stem  string
	month int
}{
	{"қаңтар", 1}, {"ақпан", 2}, {"наурыз", 3}, {"сәуір", 4}, {"мамыр", 5},
	{"маусым", 6}, {"шілде", 7}, {"тамыз", 8}, {"қыркүйек", 9}, {"қазан", 10},
	{"қараша", 11}, {"желтоқсан", 12},
}

var (
	reDMYWord = regexp.MustCompile(`(\d{1,2})\s*[»"]?\s*(\p{L}+)\s*(\d{4})`)
	reYMDWord = regexp.MustCompile(`(\d{4})\s*(?:жыл\p{L}*|ж\.?|г\.?)?\s*(\d{1,2})\s+(\p{L}+)`)
	reDMY     = regexp.MustCompile(`^(\d{1,2})[./\-](\d{1,2})[./\-](\d{4}|\d{2})$`)
	reYMD     = regexp.MustCompile(`^(\d{4})[./\-](\d{1,2})[./\-](\d{1,2})$`)
)

func monthFromWord(w string) int {
	w = strings.ToLower(strings.ReplaceAll(w, "ё", "е"))
	if m, ok := monthForms[w]; ok {
		return m
	}
	for _, k := range kzMonthStems {
		if strings.HasPrefix(w, k.stem) {
			return k.month
		}
	}
	return 0
}

func mkDate(y, m, d int) (time.Time, bool) {
	if m < 1 || m > 12 || d < 1 || d > 31 {
		return time.Time{}, false
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return time.Time{}, false
	}
	return t, true
}

// ParseDate parses RU/KZ date notations: 12.04.2021, 12/04/2021, 12-04-21,
// 2021-04-12, "12 апреля 2021 г.", "«12» апреля 2021", "12 сәуір 2021 ж.",
// "2021 жылғы 12 сәуір". OCR confusables are tolerated in numeric forms.
func ParseDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if m := reYMDWord.FindStringSubmatch(s); m != nil {
		if mo := monthFromWord(m[3]); mo > 0 {
			y, _ := strconv.Atoi(m[1])
			d, _ := strconv.Atoi(m[2])
			return mkDate(y, mo, d)
		}
	}
	if m := reDMYWord.FindStringSubmatch(s); m != nil {
		if mo := monthFromWord(m[2]); mo > 0 {
			d, _ := strconv.Atoi(m[1])
			y, _ := strconv.Atoi(m[3])
			return mkDate(y, mo, d)
		}
	}
	n, ok := normalizeDigitsKeepSep(s)
	if !ok {
		return time.Time{}, false
	}
	if m := reYMD.FindStringSubmatch(n); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		return mkDate(y, mo, d)
	}
	if m := reDMY.FindStringSubmatch(n); m != nil {
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		if len(m[3]) == 2 {
			y += 2000
		}
		return mkDate(y, mo, d)
	}
	return time.Time{}, false
}

// normalizeDigitsKeepSep is NormalizeDigits that keeps the . / - separators
// (whitespace is dropped).
func normalizeDigitsKeepSep(s string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= '0' && r <= '9', r == '.', r == '/', r == '-':
			b.WriteRune(r)
		case unicode.IsSpace(r):
		default:
			d, found := ocrDigit[r]
			if !found {
				return "", false
			}
			b.WriteRune(d)
		}
	}
	return b.String(), b.Len() > 0
}

// DateInRange reports whether t lies within [min, end of day of now].
func DateInRange(t, min, now time.Time) bool {
	endOfToday := time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 0, time.UTC)
	return !t.Before(min) && !t.After(endOfToday)
}

// ValidateDate parses s and checks the plausible range. canonical is ISO.
func ValidateDate(s string, min, now time.Time) (canonical string, problems []string) {
	t, ok := ParseDate(s)
	if !ok {
		return strings.TrimSpace(s), []string{"unrecognised date format"}
	}
	canonical = t.Format(isoLayout)
	if !DateInRange(t, min, now) {
		problems = append(problems, fmt.Sprintf("date %s outside plausible range %s..%s",
			canonical, min.Format(isoLayout), now.Format(isoLayout)))
	}
	return canonical, problems
}

// DatesOrdered reports whether a <= b (ISO or any ParseDate format). Returns
// true when either side is unparseable (nothing to compare).
func DatesOrdered(a, b string) bool {
	ta, ok1 := ParseDate(a)
	tb, ok2 := ParseDate(b)
	if !ok1 || !ok2 {
		return true
	}
	return !ta.After(tb)
}

// ---------------------------------------------------------------- case number

var reCaseNo = regexp.MustCompile(`^(\d{1,6})/(\d{2}|\d{4})$`)

// ValidateCaseNumber checks the "1245/21" format (number/year). OCR
// confusables are normalised; the year part must be plausible.
func ValidateCaseNumber(raw string, now time.Time) (canonical string, problems []string) {
	trimmed := strings.TrimSpace(raw)
	n, ok := normalizeDigitsKeepSep(strings.NewReplacer("\\", "/", "∕", "/").Replace(trimmed))
	m := reCaseNo.FindStringSubmatch(n)
	if !ok || m == nil {
		return trimmed, []string{"case number must look like 1245/21"}
	}
	y, _ := strconv.Atoi(m[2])
	if len(m[2]) == 2 {
		y += 2000
	}
	if y < MinPlausibleDate.Year() || y > now.Year() {
		problems = append(problems, fmt.Sprintf("case number year %d outside plausible range", y))
	}
	return n, problems
}

// ---------------------------------------------------------------- closed lists

var punctRe = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// normKey lowercases, folds ё, and collapses punctuation/whitespace.
func normKey(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "ё", "е"))
	return strings.TrimSpace(punctRe.ReplaceAllString(s, " "))
}

var outcomeSynonyms = map[string]string{
	"recognized": "recognized", "rejected": "rejected", "not considered": "not_considered",
	"other":   "other",
	"признан": "recognized", "признано": "recognized", "признать": "recognized",
	"признать форс мажорными": "recognized", "признано форс мажорным": "recognized",
	"удовлетворено": "recognized", "удовлетворить": "recognized",
	"танылды": "recognized", "мойындалды": "recognized",
	"отказано": "rejected", "отказать": "rejected", "отказ": "rejected",
	"отказано в признании": "rejected", "отказать в признании": "rejected",
	"не признан": "rejected", "не признано": "rejected", "не признать": "rejected",
	"танылмады": "rejected", "бас тартылды": "rejected",
	"оставлено без рассмотрения": "not_considered", "оставить без рассмотрения": "not_considered",
	"без рассмотрения": "not_considered", "қараусыз қалдырылды": "not_considered",
	"иное": "other", "иные": "other", "прочее": "other", "другое": "other", "басқа": "other",
}

// CanonicalOutcome maps a free-text outcome to the closed enum. ok is false
// when no mapping is found.
func CanonicalOutcome(raw string) (string, bool) {
	k := normKey(raw)
	if k == "" {
		return "", false
	}
	if v, ok := outcomeSynonyms[k]; ok {
		return v, true
	}
	// keyword fallback; negations are tested before "признан".
	switch {
	case strings.Contains(k, "без рассмотрени"), strings.Contains(k, "қараусыз"):
		return "not_considered", true
	case strings.Contains(k, "отказ"), strings.Contains(k, "не признан"),
		strings.Contains(k, "не признат"), strings.Contains(k, "танылмады"), strings.Contains(k, "бас тарт"):
		return "rejected", true
	case strings.Contains(k, "признан"), strings.Contains(k, "признат"),
		strings.Contains(k, "признании"), strings.Contains(k, "танылды"):
		return "recognized", true
	case strings.Contains(k, "иное"), strings.Contains(k, "иные"), strings.Contains(k, "прочее"):
		return "other", true
	}
	return "", false
}

var circumstanceKeywords = []struct {
	cat   string
	words []string
}{
	{CircBorder, []string{"границ", "шекара", "border", "таможен"}},
	{CircSupply, []string{"постав", "жеткізу", "supply"}},
	{CircPandemic, []string{"карантин", "пандеми", "covid", "коронавирус", "ограничительн",
		"чрезвычайн", "эпидем", "pandemic", "оқшаулау"}},
}

// CanonicalCircumstance maps free text to a closed category. Canonical
// category names pass through. ok is false when nothing matches.
func CanonicalCircumstance(raw string) (string, bool) {
	k := normKey(raw)
	if k == "" {
		return "", false
	}
	for _, v := range ValidCircumstances {
		if k == normKey(v) {
			return v, true
		}
	}
	for _, c := range circumstanceKeywords {
		for _, w := range c.words {
			if strings.Contains(k, w) {
				return c.cat, true
			}
		}
	}
	return "", false
}

// ---------------------------------------------------------------- entry points

func toText(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case FieldValue:
		return toText(x.Value)
	case string:
		return x, true
	case time.Time:
		return x.Format(isoLayout), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	}
	return "", false
}

// ValidateField validates one extracted field by schema name using the real
// clock. See ValidateFieldAt.
func ValidateField(name string, value any) (canonical any, problems []string) {
	return ValidateFieldAt(time.Now, name, value)
}

// ValidateFieldAt dispatches on the schema field name (dotted/flat variants
// such as applicant.bin, applicant_bin are accepted): *bin, *date / filed_at /
// period_from / period_to, case_number, outcome, circumstance,
// circumstance_period ({from,to}). Unknown fields pass through untouched.
// canonical is the normalised value (or the input when it cannot be fixed).
func ValidateFieldAt(clock func() time.Time, name string, value any) (canonical any, problems []string) {
	now := clock()
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "circumstance_period" {
		return validatePeriod(value, now)
	}
	kind := fieldKind(n)
	if kind == "" {
		return value, nil
	}
	s, ok := toText(value)
	if !ok || strings.TrimSpace(s) == "" {
		return value, []string{"value is empty"}
	}
	var c string
	var p []string
	switch kind {
	case "bin":
		c, p = ValidateBIN(s)
	case "date":
		min := MinPlausibleDate
		if strings.Contains(n, "contract") {
			min = MinPlausibleContractDate
		}
		c, p = ValidateDate(s, min, now)
	case "case_number":
		c, p = ValidateCaseNumber(s, now)
	case "outcome":
		if v, found := CanonicalOutcome(s); found {
			c = v
		} else {
			c, p = strings.TrimSpace(s), []string{"unknown outcome " + strconv.Quote(strings.TrimSpace(s))}
		}
	default: // circumstance
		if v, found := CanonicalCircumstance(s); found {
			c = v
		} else {
			c, p = strings.TrimSpace(s), []string{"unknown circumstance " + strconv.Quote(strings.TrimSpace(s))}
		}
	}
	return c, p
}

func fieldKind(n string) string {
	switch {
	case n == "case_number":
		return "case_number"
	case n == "outcome":
		return "outcome"
	case n == "circumstance":
		return "circumstance"
	case n == "bin" || strings.HasSuffix(n, ".bin") || strings.HasSuffix(n, "_bin"):
		return "bin"
	case strings.Contains(n, "date") || n == "filed_at" || n == "period_from" || n == "period_to":
		return "date"
	}
	return ""
}

func validatePeriod(value any, now time.Time) (any, []string) {
	if fv, isFV := value.(FieldValue); isFV {
		value = fv.Value
	}
	m, ok := value.(map[string]any)
	if !ok {
		return value, []string{"circumstance_period must be an object {from,to}"}
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	var problems []string
	clock := func() time.Time { return now }
	for _, key := range []string{"from", "to"} {
		raw, present := m[key]
		if !present {
			continue
		}
		c, p := ValidateFieldAt(clock, "period_"+key, raw)
		out[key] = c
		for _, x := range p {
			problems = append(problems, "period_"+key+": "+x)
		}
	}
	f, _ := toText(out["from"])
	t, _ := toText(out["to"])
	if !DatesOrdered(f, t) {
		problems = append(problems, "period_from is after period_to")
	}
	return out, problems
}

// ValidateRecord validates every known field of a flat record (nested
// applicant/counterparty objects with "bin" are supported) and applies
// cross-field rules: period_from <= period_to, contract_date <= filed_at,
// applicant BIN != counterparty BIN. Problems are prefixed with the field name.
func ValidateRecord(fields map[string]any) (canonical map[string]any, problems []string) {
	return ValidateRecordAt(time.Now, fields)
}

// ValidateRecordAt is ValidateRecord with an injected clock.
func ValidateRecordAt(clock func() time.Time, fields map[string]any) (canonical map[string]any, problems []string) {
	canonical = make(map[string]any, len(fields))
	for _, name := range sortedKeys(fields) {
		v := fields[name]
		if sub, ok := v.(map[string]any); ok && name != "circumstance_period" {
			out := make(map[string]any, len(sub))
			for _, k := range sortedKeys(sub) {
				c, p := ValidateFieldAt(clock, name+"."+k, sub[k])
				out[k] = c
				for _, x := range p {
					problems = append(problems, name+"."+k+": "+x)
				}
			}
			canonical[name] = out
			continue
		}
		c, p := ValidateFieldAt(clock, name, v)
		canonical[name] = c
		for _, x := range p {
			problems = append(problems, name+": "+x)
		}
	}
	text := func(k string) string {
		s, _ := toText(canonical[k])
		return s
	}
	if !DatesOrdered(text("period_from"), text("period_to")) {
		problems = append(problems, "period_from is after period_to")
	}
	if !DatesOrdered(text("contract_date"), text("filed_at")) {
		problems = append(problems, "contract_date is after filed_at")
	}
	if a, c := partyBIN(canonical, "applicant"), partyBIN(canonical, "counterparty"); a != "" && a == c {
		problems = append(problems, "applicant and counterparty have the same BIN")
	}
	return canonical, problems
}

func partyBIN(rec map[string]any, party string) string {
	if m, ok := rec[party].(map[string]any); ok {
		s, _ := toText(m["bin"])
		return s
	}
	s, _ := toText(rec[party+"_bin"])
	return s
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
