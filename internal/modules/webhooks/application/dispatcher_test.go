// Dispatcher delivery tests: httptest.Server as the fake receiver.
// Layer: Application (dispatcher). No Docker/DB: stub repository + real hub.
package application

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/events/hub"
	"docarchive/internal/modules/webhooks/domain"
)

// deliveryRepo serves one matching webhook.
type deliveryRepo struct {
	target  WebhookTarget
	secret  string
	matched int
	stati   []*int
}

func (f *deliveryRepo) Create(_ context.Context, _ *domain.Webhook, _ string) error {
	return nil
}
func (f *deliveryRepo) List(_ context.Context) ([]domain.Webhook, error) { return nil, nil }
func (f *deliveryRepo) Delete(_ context.Context, _ uuid.UUID) error      { return nil }
func (f *deliveryRepo) Matching(_ context.Context, _ string) ([]WebhookTarget, error) {
	f.matched++
	return []WebhookTarget{f.target}, nil
}
func (f *deliveryRepo) RecordDelivery(_ context.Context, _ uuid.UUID, status *int) error {
	f.stati = append(f.stati, status)
	return nil
}

func TestDispatcherBackoffTable(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{0, 100 * time.Millisecond},
		{1, 200 * time.Millisecond},
		{2, 400 * time.Millisecond},
		{3, 800 * time.Millisecond},
		{7, 10 * time.Second}, // capped
		{20, 10 * time.Second},
	}
	for _, tt := range tests {
		if got := ExponentialBackoff(tt.attempt); got != tt.want {
			t.Fatalf("attempt %d = %v want %v", tt.attempt, got, tt.want)
		}
	}
}

func TestWebhookWantsFilter(t *testing.T) {
	w := &domain.Webhook{Events: []string{"case.indexed", "export.ready"}}
	tests := []struct {
		typ  string
		want bool
	}{
		{"case.indexed", true},
		{"export.ready", true},
		{"batch.completed", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := w.Wants(tt.typ); got != tt.want {
			t.Fatalf("Wants(%q) = %v want %v", tt.typ, got, tt.want)
		}
	}
}

func TestDispatcherHMACHeaderFormat(t *testing.T) {
	var gotSig, gotCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-Signature")
		gotCT = r.Header.Get("Content-Type")
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	secret := "whsec_1234567890abcdef"
	wh := &domain.Webhook{ID: uuid.New(), URL: srv.URL, Events: []string{"case.indexed"}}
	repo := &deliveryRepo{target: WebhookTarget{Webhook: wh, Secret: secret}}
	h := hub.NewHub()
	d := NewDispatcher(repo, h, srv.Client(), DispatcherConfig{MaxTries: 1, Timeout: time.Second})

	e := hub.NewEvent(hub.TypeCaseIndexed, map[string]any{"case_id": "1"})
	d.deliverAll(context.Background(), e)

	if !strings.HasPrefix(gotSig, "sha256=") || len(gotSig) != len("sha256=")+64 {
		t.Fatalf("X-Signature = %q want sha256=<64 hex>", gotSig)
	}
	if gotCT != "application/json" {
		t.Fatalf("Content-Type = %q want application/json", gotCT)
	}
	if len(repo.stati) != 1 || repo.stati[0] == nil || *repo.stati[0] != 200 {
		t.Fatalf("last_delivery_status = %v want [200]", repo.stati)
	}
}

func TestDispatcherRetryOn500ThenSuccess(t *testing.T) {
	var calls int64
	var sigs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt64(&calls, 1)
		sigs = append(sigs, r.Header.Get("X-Signature"))
		_, _ = io.Copy(io.Discard, r.Body)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	secret := "whsec_retry_success_1234"
	wh := &domain.Webhook{ID: uuid.New(), URL: srv.URL, Events: []string{"case.indexed"}}
	repo := &deliveryRepo{target: WebhookTarget{Webhook: wh, Secret: secret}}
	h := hub.NewHub()
	var delivered *bool
	d := NewDispatcher(repo, h, srv.Client(), DispatcherConfig{
		MaxTries: 3, Timeout: 2 * time.Second,
		OnDelivery: func(_ string, ok bool) { b := ok; delivered = &b },
	})

	e := hub.NewEvent(hub.TypeCaseIndexed, map[string]any{"case_id": "9"})
	d.deliverAll(context.Background(), e)

	if atomic.LoadInt64(&calls) != 2 {
		t.Fatalf("calls = %d want 2 (500 then success)", calls)
	}
	if delivered == nil || !*delivered {
		t.Fatalf("onDelivery delivered = %v want true", delivered)
	}
	for _, s := range sigs {
		if !strings.HasPrefix(s, "sha256=") {
			t.Fatalf("sig = %q missing sha256= prefix", s)
		}
	}
}

func TestDispatcherGivesUpAfterMaxTries(t *testing.T) {
	var calls int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	secret := "whsec_giveup_after_max_12"
	wh := &domain.Webhook{ID: uuid.New(), URL: srv.URL, Events: []string{"case.indexed"}}
	repo := &deliveryRepo{target: WebhookTarget{Webhook: wh, Secret: secret}}
	h := hub.NewHub()
	var delivered *bool
	const maxTries = 2
	d := NewDispatcher(repo, h, srv.Client(), DispatcherConfig{
		MaxTries: maxTries, Timeout: 2 * time.Second,
		OnDelivery: func(_ string, ok bool) { b := ok; delivered = &b },
	})

	e := hub.NewEvent(hub.TypeCaseIndexed, map[string]any{"case_id": "x"})
	d.deliverAll(context.Background(), e)

	if atomic.LoadInt64(&calls) != maxTries {
		t.Fatalf("calls = %d want %d (give up)", calls, maxTries)
	}
	if delivered == nil || *delivered {
		t.Fatalf("onDelivery delivered = %v want false", delivered)
	}
	if len(repo.stati) != 1 || repo.stati[0] == nil || *repo.stati[0] != 500 {
		t.Fatalf("last_delivery_status = %v want [500]", repo.stati)
	}
}
