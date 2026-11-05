package application

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"docarchive/internal/modules/extraction/domain"
)

// WP-X: deterministic validation, calibrated routing, registry cross-check
// and the guided-decoding reply schemas. Everything here is pure except
// crossCheckRegistry, which calls the optional RegistryLookup port.

// ---------------------------------------------------------------- validation

// validateValue runs the domain validators on one extracted field and returns
// the canonical value plus reason codes (problemCode). Objects (applicant,
// counterparty ...) are validated per member as "<field>.<member>" so a nested
// BIN gets the checksum check; empty/null members are left alone (absent).
// circumstance_period is validated as a whole ({from,to}). Unknown fields pass
// through unchanged.
func validateValue(clock func() time.Time, name string, value any) (any, []string) {
	if sub, ok := value.(map[string]any); ok && strings.ToLower(strings.TrimSpace(name)) != "circumstance_period" {
		out := make(map[string]any, len(sub))
		var codes []string
		keys := make([]string, 0, len(sub))
		for k := range sub {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := sub[k]
			if isBlank(v) {
				out[k] = v
				continue
			}
			c, p := domain.ValidateFieldAt(clock, name+"."+k, v)
			out[k] = c
			codes = append(codes, problemCodes(p)...)
		}
		return out, dedupe(codes)
	}
	c, p := domain.ValidateFieldAt(clock, name, value)
	return c, dedupe(problemCodes(p))
}

func isBlank(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) == ""
}

func problemCodes(problems []string) []string {
	out := make([]string, 0, len(problems))
	for _, p := range problems {
		out = append(out, problemCode(p))
	}
	return out
}

// problemCode maps a domain validator message to a stable reason code shown
// in the review queue as "<code>:<field>". The messages come from
// domain/validate.go; TestProblemCodeCoversDomainMessages pins the mapping.
func problemCode(p string) string {
	switch {
	case strings.Contains(p, "BIN/IIN"):
		return "invalid_bin"
	case strings.Contains(p, "unrecognised date"):
		return "invalid_date"
	case strings.Contains(p, "case number year"):
		return "case_number_out_of_range"
	case strings.Contains(p, "case number"):
		return "invalid_case_number"
	case strings.Contains(p, "outside plausible range"):
		return "date_out_of_range"
	case strings.Contains(p, "unknown outcome"):
		return "invalid_outcome"
	case strings.Contains(p, "unknown circumstance"):
		return "invalid_circumstance"
	case strings.Contains(p, "is after"):
		return "period_order"
	case strings.Contains(p, "must be an object"):
		return "invalid_period"
	case strings.Contains(p, "empty"):
		return "empty_value"
	}
	return "invalid_value"
}

// validationCodes is the set of reason prefixes produced by validation (used
// to bucket them for metrics and to supersede the generic low_confidence).
var validationCodes = map[string]bool{
	"invalid_bin": true, "invalid_date": true, "case_number_out_of_range": true,
	"invalid_case_number": true, "date_out_of_range": true, "invalid_outcome": true,
	"invalid_circumstance": true, "period_order": true, "invalid_period": true,
	"empty_value": true, "invalid_value": true, "date_order": true, "same_bin": true,
}

// fieldValidationReasons re-validates the merged (already canonical) values
// and returns "<code>:<field>" per failing field. Canonicalisation is
// idempotent, so this reproduces the problems found per chunk for the winner.
func fieldValidationReasons(clock func() time.Time, fields map[string]domain.FieldValue) map[string][]string {
	out := map[string][]string{}
	for name, fv := range fields {
		if fv.Status == domain.StatusMissing || fv.Value == nil {
			continue
		}
		_, codes := validateValue(clock, name, fv.Value)
		for _, c := range codes {
			out[name] = append(out[name], c+":"+name)
		}
	}
	return out
}

// Cross-field messages emitted by domain.ValidateRecord (unprefixed).
var crossFieldRules = []struct{ problem, reason string }{
	{"period_from is after period_to", "period_order:period_from,period_to"},
	{"contract_date is after filed_at", "date_order:contract_date,filed_at"},
	{"applicant and counterparty have the same BIN", "same_bin:applicant,counterparty"},
}

// recordReasons applies the cross-field rules of domain.ValidateRecord
// (period order, contract_date <= filed_at, applicant BIN != counterparty BIN)
// to the merged record. Per-field problems are reported by
// fieldValidationReasons and ignored here.
func recordReasons(clock func() time.Time, fields map[string]domain.FieldValue) []string {
	rec := make(map[string]any, len(fields))
	for name, fv := range fields {
		if fv.Status == domain.StatusMissing || fv.Value == nil {
			continue
		}
		rec[name] = fv.Value
	}
	_, problems := domain.ValidateRecordAt(clock, rec)
	var out []string
	for _, p := range problems {
		for _, r := range crossFieldRules {
			if p == r.problem {
				out = append(out, r.reason)
			}
		}
	}
	return out
}

// ---------------------------------------------------------------- routing

// routeWith is routeDecision with an optional calibration. With cal == nil it
// is exactly routeDecision (TestRouteWithNilCalibrationIsRouteDecision). With
// a calibration each field's raw confidence goes through its curve (per-field
// curve when the report has the field, else the global curve) and is compared
// with the field's calibrated threshold (else threshold); overall is the mean
// calibrated confidence against threshold. Stored field confidences stay raw.
func routeWith(fields map[string]domain.FieldValue, schema Schema, threshold float64, cal *domain.CalibrationReport) (float64, []string) {
	if cal == nil {
		return routeDecision(fields, schema, threshold)
	}
	reasons := []string{}
	sum, n := 0.0, 0
	for name, fv := range fields {
		conf, thr := calibrated(cal, name, fv.Confidence, threshold)
		sum += conf
		n++
		if fv.Status == domain.StatusLowConf || conf < thr {
			reasons = append(reasons, "low_confidence:"+name)
		}
	}
	overall := 0.0
	if n > 0 {
		overall = sum / float64(n)
	}
	for _, req := range schema.RequiredFields {
		if _, ok := fields[req]; !ok {
			reasons = append(reasons, "missing_field:"+req)
		}
	}
	sort.Strings(reasons)
	if overall < threshold && !containsOverall(reasons) {
		reasons = append(reasons, "low_confidence:overall")
	}
	return overall, reasons
}

// calibrated maps one raw confidence through the report and returns it with
// the threshold that applies to it.
func calibrated(cal *domain.CalibrationReport, name string, raw, threshold float64) (float64, float64) {
	if fc, ok := cal.Fields[name]; ok {
		thr := fc.Threshold.Threshold
		if thr <= 0 {
			thr = threshold
		}
		return fc.Calibrator.Apply(raw), thr
	}
	return cal.Global.Apply(raw), threshold
}

// combineReasons merges routing, validation, cross-field and registry
// reasons: a precise validation reason for a field supersedes its generic
// low_confidence:<field>; field reasons are sorted and de-duplicated and
// low_confidence:overall stays last (routeDecision's order).
func combineReasons(route []string, perField map[string][]string, extra []string) []string {
	if len(perField) == 0 && len(extra) == 0 {
		return route
	}
	all := make([]string, 0, len(route)+len(extra))
	overall := false
	for _, r := range route {
		if r == "low_confidence:overall" {
			overall = true
			continue
		}
		if f, ok := strings.CutPrefix(r, "low_confidence:"); ok && len(perField[f]) > 0 {
			continue
		}
		all = append(all, r)
	}
	for _, rs := range perField {
		all = append(all, rs...)
	}
	all = append(all, extra...)
	all = dedupe(all)
	sort.Strings(all)
	if overall {
		all = append(all, "low_confidence:overall")
	}
	return all
}

func dedupe(ss []string) []string {
	if len(ss) < 2 {
		return ss
	}
	seen := make(map[string]bool, len(ss))
	out := ss[:0:0]
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// metricReason buckets a routing reason for pipemetrics.CountRouting:
// validation codes count as invalid_value; others keep their prefix.
func metricReason(r string) string {
	prefix, _, _ := strings.Cut(r, ":")
	if validationCodes[prefix] {
		return "invalid_value"
	}
	return prefix
}

// ---------------------------------------------------------------- registry

// DefaultRegistryBonus is the confidence bonus for a field the registry
// agrees with (EXTRACT_REGISTRY_BONUS).
const DefaultRegistryBonus = 0.05

// registryKey derives the lookup key from trustworthy (not low_confidence)
// merged values.
func registryKey(fields map[string]domain.FieldValue) RegistryKey {
	text := func(name string) string {
		fv, ok := fields[name]
		if !ok || fv.Status == domain.StatusLowConf || fv.Status == domain.StatusMissing {
			return ""
		}
		s, _ := fv.Value.(string)
		return strings.TrimSpace(s)
	}
	k := RegistryKey{CaseNumber: text("case_number"), ContractNo: text("contract_no"), ApplicantBIN: text("applicant_bin")}
	if fv, ok := fields["applicant"]; ok && fv.Status != domain.StatusLowConf {
		if m, ok := fv.Value.(map[string]any); ok {
			if s, ok := m["bin"].(string); ok && k.ApplicantBIN == "" {
				k.ApplicantBIN = strings.TrimSpace(s)
			}
		}
	}
	return k
}

// crossCheckRegistry compares merged values with the registry case: an
// agreeing field (not already low_confidence) gains bonus confidence (capped
// at 1); a differing field keeps its extracted value and yields
// registry_mismatch:<field>. Lookup failures other than cancellation are
// ignored (the cross-check is advisory).
func crossCheckRegistry(ctx context.Context, lookup RegistryLookup, bonus float64, docID uuid.UUID, fields map[string]domain.FieldValue) ([]string, error) {
	if lookup == nil {
		return nil, nil
	}
	key := registryKey(fields)
	if key.CaseNumber == "" && (key.ApplicantBIN == "" || key.ContractNo == "") {
		return nil, nil
	}
	reg, found, err := lookup.LookupRegistry(ctx, docID, key)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, nil
	}
	if !found {
		return nil, nil
	}
	var reasons []string
	for name, fv := range fields {
		rv, ok := reg[name]
		if !ok || fv.Value == nil || fv.Status == domain.StatusMissing {
			continue
		}
		agree, comparable := registryAgrees(name, fv.Value, rv)
		if !comparable {
			continue
		}
		if !agree {
			reasons = append(reasons, "registry_mismatch:"+name)
			continue
		}
		if fv.Status != domain.StatusLowConf {
			fv.Confidence = clamp01(fv.Confidence + bonus)
			fields[name] = fv
		}
	}
	sort.Strings(reasons)
	return reasons, nil
}

// registryAgrees compares an extracted value with the registry value.
// Organisations compare by BIN when both carry one, else by name. comparable
// is false when either side has nothing to compare.
func registryAgrees(name string, extracted, registry any) (agree, comparable bool) {
	em, eok := extracted.(map[string]any)
	rm, rok := registry.(map[string]any)
	if eok || rok {
		if !eok || !rok {
			return false, false
		}
		eb, rb := textOf(em["bin"]), textOf(rm["bin"])
		if eb != "" && rb != "" {
			return digitsOnly(eb) == digitsOnly(rb), true
		}
		en, rn := textOf(em["name"]), textOf(rm["name"])
		if en != "" && rn != "" {
			return namesAgree(en, rn), true
		}
		return false, false
	}
	e, r := textOf(extracted), textOf(registry)
	if e == "" || r == "" {
		return false, false
	}
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "date") || lower == "filed_at":
		te, ok1 := domain.ParseDate(e)
		tr, ok2 := domain.ParseDate(r)
		if !ok1 || !ok2 {
			return false, false
		}
		return te.Equal(tr), true
	case lower == "outcome":
		ce, ok1 := domain.CanonicalOutcome(e)
		cr, ok2 := domain.CanonicalOutcome(r)
		if !ok1 || !ok2 {
			return false, false
		}
		return ce == cr, true
	case strings.HasSuffix(lower, "bin"):
		return digitsOnly(e) == digitsOnly(r), true
	case lower == "case_number" || lower == "contract_no":
		return compactKey(e) == compactKey(r), true
	}
	return namesAgree(e, r), true
}

func textOf(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// compactKey lowercases and drops everything but letters and digits.
func compactKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// namesAgree compares normalised names (case, ё/е, quotes and punctuation
// folded); one containing the other agrees, so "ТОО «Пример»" matches
// "Пример" and a long legal form matches its short name.
func namesAgree(a, b string) bool {
	na, nb := normName(a), normName(b)
	if na == "" || nb == "" {
		return false
	}
	return na == nb || strings.Contains(" "+na+" ", " "+nb+" ") || strings.Contains(" "+nb+" ", " "+na+" ")
}

func normName(s string) string {
	s = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, "ё", "е"), "Ё", "Е"))
	var b strings.Builder
	space := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// ---------------------------------------------------------------- reply schemas

// fieldWrapperSchema wraps one field's JSON schema in the reply shape the
// prompts ask for: {value, confidence, page_no, quote}.
func fieldWrapperSchema(fieldSchema any) map[string]any {
	if fieldSchema == nil {
		fieldSchema = map[string]any{}
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"value":      fieldSchema,
			"confidence": map[string]any{"type": "number"},
			"page_no":    map[string]any{"type": "integer"},
			"quote":      map[string]any{"type": "string"},
		},
		"required":             []any{"value", "quote"},
		"additionalProperties": false,
	}
}

// extractResponseSchema builds the guided-decoding schema of an extract
// reply from the extraction schema: an object whose properties are the
// schema's field names, each wrapped by fieldWrapperSchema. No field is
// required at the top level (unknown fields are omitted, never invented).
// nil when the schema has no properties (plain json_object then).
func extractResponseSchema(js map[string]any) map[string]any {
	props, ok := js["properties"].(map[string]any)
	if !ok || len(props) == 0 {
		return nil
	}
	wrapped := make(map[string]any, len(props))
	for name, ps := range props {
		wrapped[name] = fieldWrapperSchema(ps)
	}
	return map[string]any{
		"type":                 "object",
		"properties":           wrapped,
		"additionalProperties": false,
	}
}

// mergedResponseSchema is the merged classify+extract envelope
// {doc_type, confidence, fields}; nil when extractResponseSchema is nil.
func mergedResponseSchema(js map[string]any) map[string]any {
	fields := extractResponseSchema(js)
	if fields == nil {
		return nil
	}
	types := make([]any, len(domain.ValidDocTypes))
	for i, t := range domain.ValidDocTypes {
		types[i] = t
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"doc_type":   map[string]any{"type": "string", "enum": types},
			"confidence": map[string]any{"type": "number"},
			"fields":     fields,
		},
		"required":             []any{"doc_type", "confidence", "fields"},
		"additionalProperties": false,
	}
}
