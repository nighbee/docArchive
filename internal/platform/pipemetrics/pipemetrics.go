// Package pipemetrics holds the pipeline-level Prometheus collectors: LLM call
// latency and tokens, OCR seconds per page, and extraction routing outcomes
// (auto-approved vs sent to review, by bounded reason).
//
// Collectors live in the process-wide default registry and are exposed by the
// same GET /metrics handler as the httpserver collectors (namespace docarchive_).
// Registration happens once, guarded by sync.Once, so repeated calls to
// register never panic.
//
// Label cardinality is bounded by the callers and this package: routing
// outcomes and reasons are collapsed to fixed sets, and kinds/engines are
// expected to be constants supplied by the instrumented code.
package pipemetrics

import (
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	OutcomeAutoApproved = "auto_approved"
	OutcomeReview       = "review"
	OutcomeOther        = "other"

	ReasonLowConfidence    = "low_confidence"
	ReasonMissingField     = "missing_field"
	ReasonInvalidValue     = "invalid_value"
	ReasonRegistryMismatch = "registry_mismatch"
	ReasonNone             = "none"
	ReasonOther            = "other"

	DirectionPrompt     = "prompt"
	DirectionCompletion = "completion"
)

var (
	llmCallSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "docarchive", Name: "llm_call_seconds",
		Help:    "LLM call wall time, by call kind.",
		Buckets: []float64{0.25, 0.5, 1, 2, 5, 10, 20, 30, 60, 120},
	}, []string{"kind"})
	llmTokens = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "llm_tokens_total",
		Help: "LLM tokens consumed, by call kind and direction (prompt|completion).",
	}, []string{"kind", "direction"})
	ocrPageSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "docarchive", Name: "ocr_page_seconds",
		Help:    "OCR wall time per page, by engine.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 30, 60},
	}, []string{"engine"})
	routingTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "extraction_routing_total",
		Help: "Extraction routing outcomes: auto_approved or review, with a bounded reason.",
	}, []string{"outcome", "reason"})
)

var registerOnce sync.Once

// register installs the collectors in the default registry exactly once.
func register() {
	registerOnce.Do(func() {
		prometheus.MustRegister(llmCallSeconds, llmTokens, ocrPageSeconds, routingTotal)
	})
}

func init() { register() }

// ObserveLLM records one LLM call: its duration and prompt/completion tokens.
func ObserveLLM(kind string, seconds float64, promptTokens, completionTokens int) {
	llmCallSeconds.WithLabelValues(kind).Observe(seconds)
	if promptTokens > 0 {
		llmTokens.WithLabelValues(kind, DirectionPrompt).Add(float64(promptTokens))
	}
	if completionTokens > 0 {
		llmTokens.WithLabelValues(kind, DirectionCompletion).Add(float64(completionTokens))
	}
}

// ObserveOCRPage records the wall time of one page recognised by engine.
func ObserveOCRPage(engine string, seconds float64) {
	ocrPageSeconds.WithLabelValues(engine).Observe(seconds)
}

// CountRouting counts one extraction routing decision. The outcome is
// normalised to auto_approved|review (anything else becomes other). The reason
// is collapsed to a bounded set: text after ':' (a field name) is dropped, known
// reasons are kept, an empty reason becomes none and anything unknown becomes
// other.
func CountRouting(outcome string, reason string) {
	routingTotal.WithLabelValues(normalizeOutcome(outcome), collapseReason(reason)).Inc()
}

func normalizeOutcome(outcome string) string {
	switch o := strings.ToLower(strings.TrimSpace(outcome)); o {
	case OutcomeAutoApproved, OutcomeReview:
		return o
	default:
		return OutcomeOther
	}
}

func collapseReason(reason string) string {
	r := strings.ToLower(strings.TrimSpace(reason))
	if i := strings.IndexByte(r, ':'); i >= 0 {
		r = strings.TrimSpace(r[:i])
	}
	switch r {
	case "":
		return ReasonNone
	case ReasonLowConfidence, ReasonMissingField, ReasonInvalidValue, ReasonRegistryMismatch, ReasonNone:
		return r
	default:
		return ReasonOther
	}
}
