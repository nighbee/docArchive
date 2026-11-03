// Package httpserver builds the Fiber app: middleware, health probes, problem
// errors. This file adds Prometheus metrics (namespace docarchive_) served on
// GET /metrics (NOT under /api/v1): jobs queued/running/failed/reclaimed,
// step durations, extraction confidence, review queue size, LLM tokens and
// HTTP request counters. It uses github.com/prometheus/client_golang
// (pinned direct dependency; the exposition format matches the spec names,
// so Grafana dashboards from the observability profile work unchanged).
package httpserver

import (
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/valyala/fasthttp/fasthttpadaptor"
)

var (
	jobsQueued = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "jobs_queued_total",
		Help: "Jobs enqueued, by kind.",
	}, []string{"kind"})
	jobsRunning = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "docarchive", Name: "jobs_running",
		Help: "Jobs currently claimed, by kind.",
	}, []string{"kind"})
	jobsFailed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "jobs_failed_total",
		Help: "Jobs that reached dead status, by kind.",
	}, []string{"kind"})
	jobsReclaimed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "jobs_reclaimed_total",
		Help: "Stuck running jobs returned to queued by the scheduler, by kind.",
	}, []string{"kind"})
	stepDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "docarchive", Name: "step_duration_seconds",
		Help:      "Pipeline step wall time, by kind.",
		Buckets:   []float64{0.5, 1, 2, 5, 10, 30, 60, 180, 300},
	}, []string{"kind"})
	extractionConfidence = prometheus.NewHistogram(prometheus.HistogramOpts{
		Namespace: "docarchive", Name: "extraction_confidence",
		Help: "Overall extraction confidence samples.",
		Buckets: prometheus.LinearBuckets(0, 0.05, 21),
	})
	extractionConfidenceAvg = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "docarchive", Name: "extraction_confidence_avg",
		Help: "Daily average extraction confidence (set by the stats job).",
	})
	reviewQueueSize = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "docarchive", Name: "review_queue_size",
		Help: "Open + claimed review tasks (set on list/claim/approve).",
	})
	reviewTime = prometheus.NewHistogram(prometheus.HistogramOpts{
		Namespace: "docarchive", Name: "review_time_seconds",
		Help:      "Claim-to-approve latency.",
		Buckets:   []float64{60, 300, 900, 3600, 10800, 86400},
	})
	llmTokens = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "llm_tokens_total",
		Help: "LLM tokens consumed, by model and direction.",
	}, []string{"model", "direction"})
	httpRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "http_requests_total",
		Help: "API requests, by method/route/status.",
	}, []string{"method", "route", "status"})
	httpDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "docarchive", Name: "http_duration_seconds",
		Help:      "API request latency, by method/route.",
		Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
	}, []string{"method", "route"})
	webhookDeliveries = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "docarchive", Name: "webhook_delivery_total",
		Help: "Webhook deliveries, by event type and outcome.",
	}, []string{"event", "outcome"})
)

func init() {
	prometheus.MustRegister(
		jobsQueued, jobsRunning, jobsFailed, jobsReclaimed,
		stepDuration, extractionConfidence, extractionConfidenceAvg,
		reviewQueueSize, reviewTime, llmTokens,
		httpRequests, httpDuration, webhookDeliveries,
	)
}

// Metrics package-level hooks. Queue hooks (Enqueue/Claim/Fail/reclaim)
// call these; services call the Observe* helpers. All are safe for tests
// (no panics on zero values; duplicate registration avoided via MustRegister
// once in init).
//
//	ObserveEnqueue(kind)      — call after every successful Enqueue.
//	ObserveClaim(kind)        — call after a successful Claim (running++).
//	ObserveJobDone(kind, d)   — call after Complete/Fail (running--, duration).
//	ObserveJobDead(kind)      — call when a job reaches dead (failed++).
//	ObserveReclaimed(k, n)    — call after scheduler ReclaimStuck.
//	ObserveExtraction(c)      — confidence sample (avg gauge set by stats job).
//	ObserveLLM(model, p, c)   — prompt/completion token counts.
//	ObserveReviewSize(n)      — open+claimed review task count.
//	ObserveReviewTime(d)      — claim-to-approve latency.
//	ObserveWebhook(event, ok) — delivery terminal outcome.
func ObserveEnqueue(kind string)                    { jobsQueued.WithLabelValues(kind).Inc() }
func ObserveClaim(kind string)                      { jobsRunning.WithLabelValues(kind).Inc() }
func ObserveJobDone(kind string, d time.Duration) {
	jobsRunning.WithLabelValues(kind).Dec()
	stepDuration.WithLabelValues(kind).Observe(d.Seconds())
}
func ObserveJobDead(kind string)               { jobsFailed.WithLabelValues(kind).Inc() }
func ObserveReclaimed(kind string, n int)      { jobsReclaimed.WithLabelValues(kind).Add(float64(n)) }
func ObserveExtraction(conf float64)           { extractionConfidence.Observe(conf) }
func SetExtractionAvg(conf float64)            { extractionConfidenceAvg.Set(conf) }
func ObserveLLM(model string, prompt, compl int) {
	llmTokens.WithLabelValues(model, "prompt").Add(float64(prompt))
	llmTokens.WithLabelValues(model, "completion").Add(float64(compl))
}
func ObserveReviewSize(n int)             { reviewQueueSize.Set(float64(n)) }
func ObserveReviewTime(d time.Duration)  { reviewTime.Observe(d.Seconds()) }
func ObserveWebhook(event string, ok bool) {
	outcome := "failed"
	if ok {
		outcome = "delivered"
	}
	webhookDeliveries.WithLabelValues(event, outcome).Inc()
}

// RegisterMetrics mounts GET /metrics on the root app (NOT /api/v1).
func RegisterMetrics(s *Server) {
	handler := fasthttpadaptor.NewFastHTTPHandler(promhttp.Handler())
	s.app.Get("/metrics", func(c *fiber.Ctx) error {
		handler(c.Context())
		return nil
	})
}

// MetricsMiddleware records http_requests_total + http_duration_seconds.
// Route template normalization (c.Route().Path) keeps cardinality bounded.
func MetricsMiddleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		route := c.Route().Path
		if route == "" {
			route = c.Path()
		}
		status := strconv.Itoa(c.Response().StatusCode())
		httpRequests.WithLabelValues(c.Method(), route, status).Inc()
		httpDuration.WithLabelValues(c.Method(), route).Observe(time.Since(start).Seconds())
		return err
	}
}
