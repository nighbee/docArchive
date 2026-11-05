package domain

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

func testClock() time.Time { return testNow }

// withControl appends a control digit computed by an independent routine to an
// 11-digit prefix; ok=false when both weight passes give 10.
func withControl(prefix string) (string, bool) {
	w1 := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	w2 := []int{3, 4, 5, 6, 7, 8, 9, 10, 11, 1, 2}
	calc := func(w []int) int {
		s := 0
		for i, r := range prefix {
			s += int(r-'0') * w[i]
		}
		return s % 11
	}
	c := calc(w1)
	if c == 10 {
		c = calc(w2)
	}
	if c == 10 {
		return "", false
	}
	return prefix + strconv.Itoa(c), true
}

func mustBIN(t *testing.T, prefix string) string {
	t.Helper()
	b, ok := withControl(prefix)
	if !ok {
		t.Fatalf("no valid control digit for %s", prefix)
	}
	return b
}

func TestBINChecksum(t *testing.T) {
	// 123456789013: first pass gives 10, second pass gives 3 (hand-computed).
	if !BINChecksumOK("123456789013") {
		t.Fatal("123456789013 must be valid")
	}
	if BINChecksumOK("123456789012") {
		t.Fatal("123456789012 must be invalid")
	}
	if BINChecksumOK("12345") || BINChecksumOK("12345678901x") {
		t.Fatal("bad length / chars must be invalid")
	}
	// Every 12-digit number whose both passes give 10 is invalid for any last digit.
	found := false
	for i := 0; i < 100000 && !found; i++ {
		p := "0000" + strings.Repeat("0", 7-len(strconv.Itoa(i))) + strconv.Itoa(i)
		if _, ok := withControl(p); !ok {
			found = true
			for d := 0; d < 10; d++ {
				if BINChecksumOK(p + strconv.Itoa(d)) {
					t.Fatalf("%s%d must be invalid (double remainder 10)", p, d)
				}
			}
		}
	}
	if !found {
		t.Fatal("no double-10 prefix found in search range")
	}
}

func TestValidateBIN(t *testing.T) {
	good := mustBIN(t, "94074000091")
	good2 := mustBIN(t, "12345678901")
	if good2 != "123456789013" {
		t.Fatalf("helper disagrees with hand computation: %s", good2)
	}
	ocr := strings.NewReplacer("0", "O", "1", "l").Replace(good)
	tests := []struct {
		name, in, want string
		wantProblem    bool
	}{
		{"valid", good, good, false},
		{"valid hand computed", "123456789013", "123456789013", false},
		{"whitespace and nbsp", " " + good[:6] + " " + good[6:] + " ", good, false},
		{"ocr O and l", ocr, good, false},
		{"ocr S for 5", strings.Replace("123456789013", "5", "S", 1), "123456789013", false},
		{"checksum off", "123456789012", "123456789012", true},
		{"too short", "12345678901", "12345678901", true},
		{"too long", good + "1", good + "1", true},
		{"nonsense", "не указан", "не указан", true},
		{"all zeros", "000000000000", "000000000000", true},
		{"empty", "", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, probs := ValidateBIN(tc.in)
			if got != tc.want || (len(probs) > 0) != tc.wantProblem {
				t.Fatalf("ValidateBIN(%q) = %q, %v", tc.in, got, probs)
			}
		})
	}
}

func TestParseDate(t *testing.T) {
	tests := []struct {
		in   string
		want string // ISO or "" for failure
	}{
		{"12.04.2021", "2021-04-12"},
		{"12/04/2021", "2021-04-12"},
		{"12-04-2021", "2021-04-12"},
		{"2021-04-12", "2021-04-12"},
		{"2021.04.12", "2021-04-12"},
		{"1.4.21", "2021-04-01"},
		{" 12 . 04 . 2021 ", "2021-04-12"},
		{"12.O4.2O21", "2021-04-12"},
		{"l2.04.2021", "2021-04-12"},
		{"12 апреля 2021 г.", "2021-04-12"},
		{"«12» апреля 2021 года", "2021-04-12"},
		{"5 Мая 2020", "2020-05-05"},
		{"1 ЯНВАРЯ 2020 г.", "2020-01-01"},
		{"31 декабря 2022", "2022-12-31"},
		{"12 сәуір 2021 ж.", "2021-04-12"},
		{"2021 жылғы 12 сәуір", "2021-04-12"},
		{"16 наурыз 2020", "2020-03-16"},
		{"3 қаңтар 2020", "2020-01-03"},
		{"3 қыркүйекте 2020", "2020-09-03"},
		{"30.02.2021", ""},
		{"32.01.2021", ""},
		{"12.13.2021", ""},
		{"12 foo 2021", ""},
		{"вчера", ""},
		{"", ""},
		{"   ", ""},
		{"12.04", ""},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := ParseDate(tc.in)
			if tc.want == "" {
				if ok {
					t.Fatalf("ParseDate(%q) = %v, want failure", tc.in, got)
				}
				return
			}
			if !ok || got.Format("2006-01-02") != tc.want {
				t.Fatalf("ParseDate(%q) = %v,%v want %s", tc.in, got, ok, tc.want)
			}
		})
	}
}

func TestValidateDateRange(t *testing.T) {
	tests := []struct {
		name, in, want string
		min            time.Time
		wantProblem    bool
	}{
		{"ok", "12.04.2021", "2021-04-12", MinPlausibleDate, false},
		{"lower bound inclusive", "2019-01-01", "2019-01-01", MinPlausibleDate, false},
		{"before range", "31.12.2018", "2018-12-31", MinPlausibleDate, true},
		{"today ok", "2026-11-05", "2026-11-05", MinPlausibleDate, false},
		{"future", "2026-11-06", "2026-11-06", MinPlausibleDate, true},
		{"old contract ok with loose bound", "15.01.2010", "2010-01-15", MinPlausibleContractDate, false},
		{"garbage", "n/a", "n/a", MinPlausibleDate, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, probs := ValidateDate(tc.in, tc.min, testNow)
			if got != tc.want || (len(probs) > 0) != tc.wantProblem {
				t.Fatalf("got %q %v", got, probs)
			}
		})
	}
}

func TestDatesOrdered(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"2020-03-16", "2020-05-11", true},
		{"2020-05-11", "2020-05-11", true},
		{"2020-05-12", "2020-05-11", false},
		{"12.04.2021", "13 апреля 2021 г.", true},
		{"", "2020-01-01", true},
		{"2020-01-01", "bad", true},
	}
	for _, tc := range tests {
		if got := DatesOrdered(tc.a, tc.b); got != tc.want {
			t.Errorf("DatesOrdered(%q,%q)=%v want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestValidateCaseNumber(t *testing.T) {
	tests := []struct {
		name, in, want string
		wantProblem    bool
	}{
		{"spec example", "1245/21", "1245/21", false},
		{"four digit year", "17/2020", "17/2020", false},
		{"spaces", " 1245 / 21 ", "1245/21", false},
		{"backslash", `1245\21`, "1245/21", false},
		{"ocr", "l2O5/21", "1205/21", false},
		{"year too old", "12/18", "12/18", true},
		{"year future", "12/27", "12/27", true},
		{"no slash", "123421", "123421", true},
		{"text", "№ б/н", "№ б/н", true},
		{"empty", "", "", true},
		{"too many digits", "1234567/21", "1234567/21", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, probs := ValidateCaseNumber(tc.in, testNow)
			if got != tc.want || (len(probs) > 0) != tc.wantProblem {
				t.Fatalf("ValidateCaseNumber(%q) = %q %v", tc.in, got, probs)
			}
		})
	}
}

func TestCanonicalOutcome(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"recognized", "recognized"},
		{"rejected", "rejected"},
		{"not_considered", "not_considered"},
		{"other", "other"},
		{"Признан", "recognized"},
		{"ПРИЗНАНО", "recognized"},
		{"  признать форс-мажорными. ", "recognized"},
		{"Признано форс-мажорным обстоятельством", "recognized"},
		{"Отказано", "rejected"},
		{"отказать в признании", "rejected"},
		{"Отказано в признании обстоятельств форс-мажорными", "rejected"},
		{"Не признано", "rejected"},
		{"не признан форс-мажором", "rejected"},
		{"Оставлено без рассмотрения", "not_considered"},
		{"оставить  без   рассмотрения", "not_considered"},
		{"Заявление оставлено без рассмотрения.", "not_considered"},
		{"Иное", "other"},
		{"иное решение", "other"},
		{"Прочее", "other"},
		{"Танылды", "recognized"},
		{"танылмады", "rejected"},
		{"Бас тартылды", "rejected"},
		{"қараусыз қалдырылды", "not_considered"},
		{"Басқа", "other"},
		{"ё", ""},
		{"", ""},
		{"???", ""},
		{"банан", ""},
	}
	for _, tc := range tests {
		got, ok := CanonicalOutcome(tc.in)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("CanonicalOutcome(%q)=%q,%v want %q", tc.in, got, ok, tc.want)
		}
		if ok && !IsValidOutcome(got) {
			t.Errorf("canonical %q not in ValidOutcomes", got)
		}
	}
}

func TestCanonicalCircumstance(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"pandemic_restrictions", "pandemic_restrictions"},
		{"Other", "other"},
		{"Карантинные ограничения", "pandemic_restrictions"},
		{"введение карантина (COVID-19)", "pandemic_restrictions"},
		{"Режим чрезвычайного положения", "pandemic_restrictions"},
		{"Срыв поставки", "supply_disruption"},
		{"задержка поставок товара", "supply_disruption"},
		{"Закрытие границ", "border_closure"},
		{"закрытие границы между странами", "border_closure"},
		{"шекараның жабылуы", "border_closure"},
		{"", ""},
		{"наводнение", ""},
	}
	for _, tc := range tests {
		got, ok := CanonicalCircumstance(tc.in)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("CanonicalCircumstance(%q)=%q,%v want %q", tc.in, got, ok, tc.want)
		}
	}
}

func TestValidateField(t *testing.T) {
	good := mustBIN(t, "94074000091")
	tests := []struct {
		name        string
		field       string
		value       any
		want        any
		wantProblem bool
	}{
		{"bin ok", "applicant.bin", good, good, false},
		{"bin flat", "counterparty_bin", strings.Replace(good, "0", "O", 1), good, false},
		{"bin bare", "bin", good, good, false},
		{"bin bad", "applicant.bin", "123456789012", "123456789012", true},
		{"bin number type", "bin", float64(123456789013), "123456789013", false},
		{"bin int type", "bin", 123456789013, "123456789013", false},
		{"bin int64 type", "bin", int64(123456789013), "123456789013", false},
		{"contract date ru", "contract_date", "15 января 2020 г.", "2020-01-15", false},
		{"contract date old ok", "contract_date", "2010-01-15", "2010-01-15", false},
		{"filed_at old", "filed_at", "2010-01-15", "2010-01-15", true},
		{"filed_at time", "filed_at", time.Date(2021, 4, 12, 9, 0, 0, 0, time.UTC), "2021-04-12", false},
		{"period_from kz", "period_from", "16 наурыз 2020", "2020-03-16", false},
		{"date bad", "contract_date", "когда-то", "когда-то", true},
		{"case number", "case_number", "1245/21", "1245/21", false},
		{"case number bad", "case_number", "abc", "abc", true},
		{"outcome", "outcome", "Отказано", "rejected", false},
		{"outcome unknown", "outcome", "хм", "хм", true},
		{"circumstance", "circumstance", "срыв поставки", "supply_disruption", false},
		{"circumstance unknown", "circumstance", "метеорит", "метеорит", true},
		{"field value wrapper", "outcome", FieldValue{Value: "Признан"}, "recognized", false},
		{"unknown field passthrough", "contract_subject", "поставка", "поставка", false},
		{"nil", "outcome", nil, nil, true},
		{"empty string", "case_number", "  ", "  ", true},
		{"unsupported type", "bin", []int{1}, []int{1}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, probs := ValidateFieldAt(testClock, tc.field, tc.value)
			if !reflect.DeepEqual(got, tc.want) || (len(probs) > 0) != tc.wantProblem {
				t.Fatalf("got %#v %v", got, probs)
			}
		})
	}
}

func TestValidateFieldRealClock(t *testing.T) {
	got, probs := ValidateField("contract_date", "2020-01-15")
	if got != "2020-01-15" || len(probs) != 0 {
		t.Fatalf("got %v %v", got, probs)
	}
}

func TestValidatePeriod(t *testing.T) {
	got, probs := ValidateFieldAt(testClock, "circumstance_period",
		map[string]any{"from": "16.03.2020", "to": "11 мая 2020 г."})
	want := map[string]any{"from": "2020-03-16", "to": "2020-05-11"}
	if !reflect.DeepEqual(got, want) || len(probs) != 0 {
		t.Fatalf("got %v %v", got, probs)
	}

	_, probs = ValidateFieldAt(testClock, "circumstance_period",
		FieldValue{Value: map[string]any{"from": "2020-05-11", "to": "2020-03-16"}})
	if len(probs) != 1 || !strings.Contains(probs[0], "after") {
		t.Fatalf("want ordering problem, got %v", probs)
	}

	_, probs = ValidateFieldAt(testClock, "circumstance_period", map[string]any{"from": "zzz"})
	if len(probs) == 0 || !strings.HasPrefix(probs[0], "period_from:") {
		t.Fatalf("want parse problem, got %v", probs)
	}

	_, probs = ValidateFieldAt(testClock, "circumstance_period", "2020")
	if len(probs) != 1 {
		t.Fatalf("want shape problem, got %v", probs)
	}
}

func TestValidateRecord(t *testing.T) {
	a := mustBIN(t, "94074000091")
	b := mustBIN(t, "12345678901")
	rec := map[string]any{
		"case_number":   "1245/21",
		"applicant":     map[string]any{"name": "ТОО Альфа", "bin": a},
		"counterparty":  map[string]any{"name": "ТОО Бета", "bin": b},
		"contract_date": "15.01.2020",
		"filed_at":      "12.04.2021",
		"outcome":       "Признан",
		"circumstance":  "карантин",
	}
	canon, probs := ValidateRecordAt(testClock, rec)
	if len(probs) != 0 {
		t.Fatalf("unexpected problems: %v", probs)
	}
	if canon["outcome"] != "recognized" || canon["contract_date"] != "2020-01-15" ||
		canon["circumstance"] != "pandemic_restrictions" {
		t.Fatalf("canon = %v", canon)
	}
	if canon["applicant"].(map[string]any)["bin"] != a {
		t.Fatalf("nested bin not canonical: %v", canon["applicant"])
	}

	bad := map[string]any{
		"applicant_bin":   a,
		"counterparty":    map[string]any{"bin": a},
		"contract_date":   "2021-05-01",
		"filed_at":        "2021-04-12",
		"period_from":     "2020-05-11",
		"period_to":       "2020-03-16",
		"outcome":         "???",
		"counterparty_zz": 1,
	}
	_, probs = ValidateRecordAt(testClock, bad)
	joined := strings.Join(probs, "|")
	for _, want := range []string{"contract_date is after filed_at", "period_from is after period_to",
		"outcome:", "same BIN"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %v", want, probs)
		}
	}

	// flat applicant_bin vs counterparty_bin equality
	_, probs = ValidateRecordAt(testClock, map[string]any{"applicant_bin": a, "counterparty_bin": a})
	if !strings.Contains(strings.Join(probs, "|"), "same BIN") {
		t.Errorf("flat same-BIN not detected: %v", probs)
	}

	// circumstance_period stays a validated period, not recursed as nested party
	canon, probs = ValidateRecordAt(testClock, map[string]any{
		"circumstance_period": map[string]any{"from": "16.03.2020", "to": "11.05.2020"}})
	if len(probs) != 0 || canon["circumstance_period"].(map[string]any)["from"] != "2020-03-16" {
		t.Fatalf("period: %v %v", canon, probs)
	}

	// real clock wrapper
	if _, p := ValidateRecord(map[string]any{"outcome": "Иное"}); len(p) != 0 {
		t.Fatalf("ValidateRecord: %v", p)
	}
}
