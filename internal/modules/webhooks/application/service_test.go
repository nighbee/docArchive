// Package application tests the webhooks Service CRUD passthrough, the
// ExponentialBackoff math and the Wants event filter. Live delivery tries
// real HTTP and sleeps between retries, so deliverOne/tryPost are covered by
// integration tests; only the pure/time-free helpers run here.
package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/webhooks/domain"
)

// --- fakes (usecase-layer ports, in-memory) ---

type fakeWebhookRepo struct {
	created   []*domain.Webhook
	createErr error
	gotSecret string
	listOut   []domain.Webhook
	listErr   error
	deleted   []uuid.UUID
	deleteErr error
	matching  []WebhookTarget
	matchErr  error
	recorded  map[uuid.UUID]*int
	recCalls  int
}

func (f *fakeWebhookRepo) Create(_ context.Context, w *domain.Webhook, secret string) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, w)
	f.gotSecret = secret
	return nil
}

func (f *fakeWebhookRepo) List(context.Context) ([]domain.Webhook, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]domain.Webhook(nil), f.listOut...), nil
}

func (f *fakeWebhookRepo) Delete(_ context.Context, id uuid.UUID) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeWebhookRepo) Matching(_ context.Context, _ string) ([]WebhookTarget, error) {
	if f.matchErr != nil {
		return nil, f.matchErr
	}
	return append([]WebhookTarget(nil), f.matching...), nil
}

func (f *fakeWebhookRepo) RecordDelivery(_ context.Context, id uuid.UUID, status *int) error {
	f.recCalls++
	if f.recorded == nil {
		f.recorded = map[uuid.UUID]*int{}
	}
	f.recorded[id] = status
	return nil
}

func validWebhookInput() domain.NewWebhookInput {
	return domain.NewWebhookInput{
		URL:       "https://hooks.example.test/events",
		Events:    []string{"case.indexed"},
		Secret:    "super-secret-value-1",
		CreatedBy: uuid.New(),
	}
}

// --- Service CRUD ---

func TestWebhookCreateHappy(t *testing.T) {
	ctx := context.Background()
	repo := &fakeWebhookRepo{}
	svc := NewService(repo, false)
	got, err := svc.Create(ctx, validWebhookInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ID == uuid.Nil || len(got.Events) != 1 {
		t.Fatalf("bad webhook: %+v", got)
	}
	if len(repo.created) != 1 || repo.gotSecret != "super-secret-value-1" {
		t.Fatalf("repo must persist webhook + secret holder (secret=%q)", repo.gotSecret)
	}
}

func TestWebhookCreateValidation(t *testing.T) {
	ctx := context.Background()
	svc := NewService(&fakeWebhookRepo{}, false)
	tests := []struct {
		name   string
		mutate func(*domain.NewWebhookInput)
		code   kernel.ErrorCode
	}{
		{name: "bad url", mutate: func(in *domain.NewWebhookInput) { in.URL = "not-a-url" }, code: kernel.CodeValidationFailed},
		{name: "plain http rejected in prod", mutate: func(in *domain.NewWebhookInput) { in.URL = "http://hooks.example.test/e" }, code: kernel.CodeValidationFailed},
		{name: "no events", mutate: func(in *domain.NewWebhookInput) { in.Events = nil }, code: kernel.CodeValidationFailed},
		{name: "unknown event", mutate: func(in *domain.NewWebhookInput) { in.Events = []string{"nope.happened"} }, code: kernel.CodeValidationFailed},
		{name: "short secret", mutate: func(in *domain.NewWebhookInput) { in.Secret = "tiny" }, code: kernel.CodeValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := validWebhookInput()
			if tt.name == "plain http rejected in prod" {
				svc := NewService(&fakeWebhookRepo{}, true)
				if _, err := svc.Create(ctx, func() domain.NewWebhookInput { tt.mutate(&in); return in }()); kernel.CodeOf(err) != tt.code {
					t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
				}
				return
			}
			tt.mutate(&in)
			if _, err := svc.Create(ctx, in); kernel.CodeOf(err) != tt.code {
				t.Fatalf("code = %q, want %q (%v)", kernel.CodeOf(err), tt.code, err)
			}
		})
	}
}

func TestWebhookCreateRepoError(t *testing.T) {
	repo := &fakeWebhookRepo{createErr: errors.New("db down")}
	svc := NewService(repo, false)
	if _, err := svc.Create(context.Background(), validWebhookInput()); err == nil {
		t.Fatal("want repo error")
	}
}

func TestWebhookList(t *testing.T) {
	ctx := context.Background()
	t.Run("passthrough", func(t *testing.T) {
		repo := &fakeWebhookRepo{listOut: []domain.Webhook{{ID: uuid.New()}, {ID: uuid.New()}}}
		svc := NewService(repo, false)
		got, err := svc.List(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("webhooks = %d, want 2", len(got))
		}
	})
	t.Run("nil becomes empty", func(t *testing.T) {
		svc := NewService(&fakeWebhookRepo{}, false)
		got, err := svc.List(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("nil repo output must become empty slice, got %#v", got)
		}
	})
	t.Run("repo error", func(t *testing.T) {
		svc := NewService(&fakeWebhookRepo{listErr: errors.New("db down")}, false)
		if _, err := svc.List(ctx); err == nil {
			t.Fatal("want repo error")
		}
	})
}

func TestWebhookDelete(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	t.Run("happy", func(t *testing.T) {
		repo := &fakeWebhookRepo{}
		svc := NewService(repo, false)
		if err := svc.Delete(ctx, id); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(repo.deleted) != 1 || repo.deleted[0] != id {
			t.Fatalf("deleted = %v", repo.deleted)
		}
	})
	t.Run("repo 404 passes through", func(t *testing.T) {
		svc := NewService(&fakeWebhookRepo{deleteErr: kernel.ErrNotFound}, false)
		if err := svc.Delete(ctx, id); kernel.CodeOf(err) != kernel.CodeNotFound {
			t.Fatalf("want not_found, got %v", err)
		}
	})
}

// --- ExponentialBackoff ---

func TestExponentialBackoff(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 0, want: 100 * time.Millisecond},
		{attempt: 1, want: 200 * time.Millisecond},
		{attempt: 2, want: 400 * time.Millisecond},
		{attempt: 3, want: 800 * time.Millisecond},
		{attempt: 7, want: 10 * time.Second}, // capped
		{attempt: 20, want: 10 * time.Second},
	}
	for _, tt := range tests {
		if got := ExponentialBackoff(tt.attempt); got != tt.want {
			t.Fatalf("attempt %d = %v, want %v", tt.attempt, got, tt.want)
		}
	}
}

func TestDispatcherDefaults(t *testing.T) {
	repo := &fakeWebhookRepo{}
	d := NewDispatcher(repo, nil, nil, DispatcherConfig{})
	if d.maxTries != 8 {
		t.Fatalf("maxTries = %d, want default 8", d.maxTries)
	}
	if d.timeout != 10*time.Second {
		t.Fatalf("timeout = %v, want default 10s", d.timeout)
	}
	d2 := NewDispatcher(repo, nil, nil, DispatcherConfig{MaxTries: 2, Timeout: time.Second})
	if d2.maxTries != 2 || d2.timeout != time.Second {
		t.Fatalf("explicit config must win: %+v", d2)
	}
}

// --- Wants event filter (domain helper the dispatcher relies on) ---

func TestWebhookWants(t *testing.T) {
	w := &domain.Webhook{Events: []string{"case.indexed", "export.ready"}}
	tests := []struct {
		typ  string
		want bool
	}{
		{typ: "case.indexed", want: true},
		{typ: "export.ready", want: true},
		{typ: "review_task.created", want: false},
		{typ: "", want: false},
	}
	for _, tt := range tests {
		if got := w.Wants(tt.typ); got != tt.want {
			t.Fatalf("Wants(%q) = %v, want %v", tt.typ, got, tt.want)
		}
	}
}
