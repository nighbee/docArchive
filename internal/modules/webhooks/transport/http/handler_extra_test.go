// Webhooks transport edge cases: bad JSON variants, empty events,
// http URL outside prod, missing secret, repo error mapping.
// Layer: Interface Adapters (HTTP transport). No Docker/DB: reuses fakes
// from handler_test.go (webhookTestApp, doWebhook, whTestRepo).
package http

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	webhookdomain "docarchive/internal/modules/webhooks/domain"
)

func TestWebhookCreate_ExtraEdges(t *testing.T) {
	tests := []struct {
		name    string
		body    []byte
		want    int
		repoErr error
	}{
		{name: "empty body 400", body: []byte{}, want: 400},
		{name: "truncated 400", body: []byte(`{"url":`), want: 400},
		{name: "scalar json 400", body: []byte(`42`), want: 400},
		{name: "null object 422 (empty url/events)", body: []byte(`null`), want: 422},
		{name: "empty object 422", body: []byte(`{}`), want: 422},
		{name: "empty url 422", body: []byte(`{"url":"","events":["case.indexed"],"secret":"whsec_1234567890abcdef"}`), want: 422},
		{name: "empty events 422", body: []byte(`{"url":"https://hooks.example.test/e","events":[],"secret":"whsec_1234567890abcdef"}`), want: 422},
		{name: "missing secret 422", body: []byte(`{"url":"https://hooks.example.test/e","events":["case.indexed"]}`), want: 422},
		{name: "http url allowed outside prod 201", body: []byte(`{"url":"http://localhost:9999/e","events":["case.indexed"],"secret":"whsec_1234567890abcdef"}`), want: 201},
		{name: "ftp scheme 422", body: []byte(`{"url":"ftp://hooks.example.test/e","events":["case.indexed"],"secret":"whsec_1234567890abcdef"}`), want: 422},
		{name: "repo error 500", body: []byte(`{"url":"https://hooks.example.test/e","events":["case.indexed"],"secret":"whsec_1234567890abcdef"}`), want: 500, repoErr: errors.New("db down")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &whTestRepo{}
			if tt.repoErr != nil {
				repo.createErr = tt.repoErr
			}
			app := webhookTestApp(repo, false)
			got, _ := doWebhook(t, app, http.MethodPost, "/api/v1/webhooks/", tt.body)
			if got != tt.want {
				t.Fatalf("status = %d want %d", got, tt.want)
			}
		})
	}
}

func TestWebhookCreate_ProgBatchEventRejected(t *testing.T) {
	// batch.progress is SSE-only (not webhook-subscribable): 422.
	app := webhookTestApp(&whTestRepo{}, false)
	got, _ := doWebhook(t, app, http.MethodPost, "/api/v1/webhooks/",
		[]byte(`{"url":"https://hooks.example.test/e","events":["batch.progress"],"secret":"whsec_1234567890abcdef"}`))
	if got != 422 {
		t.Fatalf("status = %d want 422", got)
	}
}

func TestWebhookList_WithItems(t *testing.T) {
	repo := &whTestRepo{}
	id := uuid.New()
	repo.items = map[uuid.UUID]*webhookdomain.Webhook{
		id: {ID: id, URL: "https://hooks.example.test/e", Events: []string{"case.indexed"}},
	}
	app := webhookTestApp(repo, false)
	got, body := doWebhook(t, app, http.MethodGet, "/api/v1/webhooks/", nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, "hooks.example.test") {
		t.Fatalf("list must echo the seeded webhook: %s", body)
	}
}
