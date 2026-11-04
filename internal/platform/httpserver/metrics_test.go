// Metrics exposition tests: in-memory Fiber app.Test with a real *Server.
// Layer: Infrastructure (HTTP observability). No Docker/DB.
package httpserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"log/slog"

	"github.com/gofiber/fiber/v2"

	"docarchive/internal/platform/config"
)

func metricsTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.HTTP{Addr: "127.0.0.1:0", BodyLimit: 1 << 20}
	srv := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	RegisterMetrics(srv)
	return srv
}

func getMetrics(t *testing.T, srv *Server) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	resp, err := srv.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestRegisterMetrics_ExposesSeries(t *testing.T) {
	srv := metricsTestServer(t)
	// Prometheus client_golang exposes series lazily: label-value combos
	// only appear after first observation. Seed one observation per family
	// so the exposition contract (series names) is assertable.
	ObserveEnqueue("ocr")
	ObserveClaim("ocr")
	ObserveJobDead("ocr")
	ObserveWebhook("metrics.unit.seed", true)
	// http_requests_total is emitted by MetricsMiddleware per request: drive
	// one synthetic request through a middleware-wrapped route.
	srv.app.Get("/seed", MetricsMiddleware(), func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	req := httptest.NewRequest(http.MethodGet, "/seed", nil)
	if resp, err := srv.app.Test(req); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	got, body := getMetrics(t, srv)
	if got != 200 {
		t.Fatalf("GET /metrics = %d want 200 body=%.200s", got, body)
	}
	for _, want := range []string{
		"docarchive_jobs_queued_total",
		"docarchive_jobs_running",
		"docarchive_webhook_delivery_total",
		"docarchive_http_requests_total",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("exposition missing %q", want)
		}
	}
}

func TestObserveWebhook_Increments(t *testing.T) {
	srv := metricsTestServer(t)
	const evt = "metrics.unit.case.indexed"
	ObserveWebhook(evt, true)
	ObserveWebhook(evt, false)
	_, body := getMetrics(t, srv)
	for _, want := range []string{
		`docarchive_webhook_delivery_total{event="` + evt + `",outcome="delivered"}`,
		`docarchive_webhook_delivery_total{event="` + evt + `",outcome="failed"}`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("exposition missing %q", want)
		}
	}
}
