package pipemetrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	// Linked here to prove the httpserver and pipemetrics collectors can share
	// one default registry without a descriptor conflict (both init in a binary).
	_ "docarchive/internal/platform/httpserver"
)

// gather returns the metric families of the default registry keyed by name.
func gather(t *testing.T) map[string]*dto.MetricFamily {
	t.Helper()
	fams, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	out := make(map[string]*dto.MetricFamily, len(fams))
	for _, f := range fams {
		out[f.GetName()] = f
	}
	return out
}

// seriesValue returns the counter value (or histogram sample count) of the
// series matching labels, or 0 when absent.
func seriesValue(fams map[string]*dto.MetricFamily, name string, labels map[string]string) float64 {
	f, ok := fams[name]
	if !ok {
		return 0
	}
	for _, m := range f.GetMetric() {
		if !labelsMatch(m, labels) {
			continue
		}
		if m.GetCounter() != nil {
			return m.GetCounter().GetValue()
		}
		if m.GetHistogram() != nil {
			return float64(m.GetHistogram().GetSampleCount())
		}
	}
	return 0
}

func labelsMatch(m *dto.Metric, want map[string]string) bool {
	got := map[string]string{}
	for _, lp := range m.GetLabel() {
		got[lp.GetName()] = lp.GetValue()
	}
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

func TestRegisterIsIdempotent(t *testing.T) {
	// A second call must not panic (MustRegister would on a duplicate).
	register()
	register()
}

func TestMetricNamesRegisteredOnce(t *testing.T) {
	// Touch every collector so each family appears in the gather output.
	ObserveLLM("test_names", 0.1, 1, 1)
	ObserveOCRPage("test_names", 0.1)
	CountRouting(OutcomeReview, "missing_field:x")

	fams := gather(t)
	for _, name := range []string{
		"docarchive_llm_call_seconds",
		"docarchive_llm_tokens_total",
		"docarchive_ocr_page_seconds",
		"docarchive_extraction_routing_total",
	} {
		if _, ok := fams[name]; !ok {
			t.Errorf("metric family %q not registered in default registry", name)
		}
	}
}

func TestObserveLLMRecordsHistogramAndTokens(t *testing.T) {
	labels := map[string]string{"kind": "llm_test_observe"}
	beforeCalls := seriesValue(gather(t), "docarchive_llm_call_seconds", labels)
	beforeP := seriesValue(gather(t), "docarchive_llm_tokens_total", map[string]string{"kind": "llm_test_observe", "direction": DirectionPrompt})
	beforeC := seriesValue(gather(t), "docarchive_llm_tokens_total", map[string]string{"kind": "llm_test_observe", "direction": DirectionCompletion})

	ObserveLLM("llm_test_observe", 1.5, 120, 30)

	fams := gather(t)
	if got := seriesValue(fams, "docarchive_llm_call_seconds", labels) - beforeCalls; got != 1 {
		t.Errorf("llm call histogram count delta = %v want 1", got)
	}
	if got := seriesValue(fams, "docarchive_llm_tokens_total", map[string]string{"kind": "llm_test_observe", "direction": DirectionPrompt}) - beforeP; got != 120 {
		t.Errorf("prompt tokens delta = %v want 120", got)
	}
	if got := seriesValue(fams, "docarchive_llm_tokens_total", map[string]string{"kind": "llm_test_observe", "direction": DirectionCompletion}) - beforeC; got != 30 {
		t.Errorf("completion tokens delta = %v want 30", got)
	}
}

func TestObserveOCRPageHistogram(t *testing.T) {
	labels := map[string]string{"engine": "ocr_test_engine"}
	before := seriesValue(gather(t), "docarchive_ocr_page_seconds", labels)
	ObserveOCRPage("ocr_test_engine", 2.25)
	if got := seriesValue(gather(t), "docarchive_ocr_page_seconds", labels) - before; got != 1 {
		t.Errorf("ocr histogram count delta = %v want 1", got)
	}
}

func TestCountRoutingCollapsesReasons(t *testing.T) {
	cases := []struct {
		outcome, reason string
		wantOutcome     string
		wantReason      string
	}{
		{OutcomeAutoApproved, "", OutcomeAutoApproved, ReasonNone},
		{OutcomeReview, "low_confidence", OutcomeReview, ReasonLowConfidence},
		{OutcomeReview, "missing_field:amount_total", OutcomeReview, ReasonMissingField},
		{OutcomeReview, "missing_field:party_name", OutcomeReview, ReasonMissingField},
		{OutcomeReview, "invalid_value:date", OutcomeReview, ReasonInvalidValue},
		{OutcomeReview, "registry_mismatch:inn", OutcomeReview, ReasonRegistryMismatch},
		{OutcomeReview, "  LOW_CONFIDENCE ", OutcomeReview, ReasonLowConfidence},
		{OutcomeReview, "some free text with user data 12345", OutcomeReview, ReasonOther},
		{"Weird", "low_confidence", OutcomeOther, ReasonLowConfidence},
	}
	for _, c := range cases {
		labels := map[string]string{"outcome": c.wantOutcome, "reason": c.wantReason}
		before := seriesValue(gather(t), "docarchive_extraction_routing_total", labels)
		CountRouting(c.outcome, c.reason)
		got := seriesValue(gather(t), "docarchive_extraction_routing_total", labels) - before
		if got != 1 {
			t.Errorf("CountRouting(%q,%q): delta for %v = %v want 1", c.outcome, c.reason, labels, got)
		}
	}
}

func TestCollapseReasonBoundsLabelSet(t *testing.T) {
	// Many distinct field names must map onto the single bounded series.
	labels := map[string]string{"outcome": OutcomeReview, "reason": ReasonMissingField}
	before := seriesValue(gather(t), "docarchive_extraction_routing_total", labels)
	for i := 0; i < 50; i++ {
		CountRouting(OutcomeReview, "missing_field:field_"+string(rune('a'+i%26)))
	}
	if got := seriesValue(gather(t), "docarchive_extraction_routing_total", labels) - before; got != 50 {
		t.Errorf("missing_field delta = %v want 50", got)
	}
}
