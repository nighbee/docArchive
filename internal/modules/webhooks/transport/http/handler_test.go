// Webhooks transport tests: in-memory Fiber app.Test with a real
// *application.Service backed by a stub repository. No Docker/DB.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/webhooks/application"
	webhookdomain "docarchive/internal/modules/webhooks/domain"
	"docarchive/internal/platform/httpserver"
)

// --- fakes ---

type whTestRepo struct {
	items     map[uuid.UUID]*webhookdomain.Webhook
	createErr error
	listErr   error
	deleteErr error
	listOut   []webhookdomain.Webhook
}

func (f *whTestRepo) Create(_ context.Context, w *webhookdomain.Webhook, _ string) error {
	if f.createErr != nil {
		return f.createErr
	}
	if f.items == nil {
		f.items = map[uuid.UUID]*webhookdomain.Webhook{}
	}
	cp := *w
	f.items[w.ID] = &cp
	return nil
}

func (f *whTestRepo) List(context.Context) ([]webhookdomain.Webhook, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if f.listOut != nil {
		return append([]webhookdomain.Webhook(nil), f.listOut...), nil
	}
	out := make([]webhookdomain.Webhook, 0)
	for _, w := range f.items {
		out = append(out, *w)
	}
	return out, nil
}

func (f *whTestRepo) Delete(_ context.Context, id uuid.UUID) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.items[id]; !ok {
		return kernel.ErrNotFound
	}
	delete(f.items, id)
	return nil
}

func (f *whTestRepo) Matching(_ context.Context, _ string) ([]application.WebhookTarget, error) {
	return nil, nil
}

func (f *whTestRepo) RecordDelivery(_ context.Context, _ uuid.UUID, _ *int) error {
	return nil
}

// --- fixture ---

func webhookTestApp(repo *whTestRepo, isProd bool) *fiber.App {
	svc := application.NewService(repo, isProd)
	h := NewHandler(svc)
	app := fiber.New(fiber.Config{ErrorHandler: func(c *fiber.Ctx, err error) error {
		return c.Status(kernel.StatusOf(err)).JSON(fiber.Map{
			"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
		})
	}})
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "admin", Role: "admin",
			Scopes: []string{"apikeys:write"},
		})
		return c.Next()
	})
	h.Register(app.Group("/api/v1"))
	return app
}

func doWebhook(t *testing.T, app *fiber.App, method, target string, body []byte) (int, string) {
	t.Helper()
	var rdr *bytes.Reader
	if body == nil {
		rdr = bytes.NewReader(nil)
	} else {
		rdr = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(buf)
}

func TestWebhookList_200Empty(t *testing.T) {
	app := webhookTestApp(&whTestRepo{}, false)
	got, body := doWebhook(t, app, http.MethodGet, "/api/v1/webhooks/", nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	var items []any
	if err := json.Unmarshal([]byte(body), &items); err != nil {
		t.Fatalf("decode: %v body=%s", err, body)
	}
	if len(items) != 0 {
		t.Fatalf("items = %s", body)
	}
}

func TestWebhookList_RepoError500(t *testing.T) {
	app := webhookTestApp(&whTestRepo{listErr: errors.New("db down")}, false)
	got, _ := doWebhook(t, app, http.MethodGet, "/api/v1/webhooks/", nil)
	if got != 500 {
		t.Fatalf("status = %d want 500", got)
	}
}

func TestWebhookCreate_InvalidJSON400(t *testing.T) {
	app := webhookTestApp(&whTestRepo{}, false)
	got, _ := doWebhook(t, app, http.MethodPost, "/api/v1/webhooks/", []byte(`{not-json`))
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestWebhookCreate_BadURL422(t *testing.T) {
	app := webhookTestApp(&whTestRepo{}, false)
	got, body := doWebhook(t, app, http.MethodPost, "/api/v1/webhooks/",
		[]byte(`{"url":"not-a-url","events":["case.indexed"],"secret":"whsec_1234567890abcdef"}`))
	if got != 422 {
		t.Fatalf("status = %d want 422 body=%s", got, body)
	}
}

func TestWebhookCreate_ShortSecret422(t *testing.T) {
	app := webhookTestApp(&whTestRepo{}, false)
	got, body := doWebhook(t, app, http.MethodPost, "/api/v1/webhooks/",
		[]byte(`{"url":"https://hooks.example.test/e","events":["case.indexed"],"secret":"tiny"}`))
	if got != 422 {
		t.Fatalf("status = %d want 422 body=%s", got, body)
	}
}

func TestWebhookCreate_UnknownEvent422(t *testing.T) {
	app := webhookTestApp(&whTestRepo{}, false)
	got, body := doWebhook(t, app, http.MethodPost, "/api/v1/webhooks/",
		[]byte(`{"url":"https://hooks.example.test/e","events":["nope.happened"],"secret":"whsec_1234567890abcdef"}`))
	if got != 422 {
		t.Fatalf("status = %d want 422 body=%s", got, body)
	}
}

func TestWebhookCreate_Happy201SetsLocation(t *testing.T) {
	repo := &whTestRepo{}
	app := webhookTestApp(repo, false)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/",
		bytes.NewReader([]byte(`{"url":"https://hooks.example.test/e","events":["case.indexed"],"secret":"whsec_1234567890abcdef"}`)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 201 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d want 201 body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get("Location") == "" {
		t.Fatal("201 must set Location")
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["url"] != "https://hooks.example.test/e" {
		t.Fatalf("url = %v", out["url"])
	}
	if _, hasSecret := out["secret"]; hasSecret {
		t.Fatal("response must not echo the secret")
	}
}

func TestWebhookDelete_BadID404(t *testing.T) {
	app := webhookTestApp(&whTestRepo{}, false)
	got, _ := doWebhook(t, app, http.MethodDelete, "/api/v1/webhooks/not-a-uuid", nil)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestWebhookDelete_Absent404(t *testing.T) {
	app := webhookTestApp(&whTestRepo{}, false)
	got, _ := doWebhook(t, app, http.MethodDelete, "/api/v1/webhooks/"+uuid.NewString(), nil)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestWebhookDelete_OK204(t *testing.T) {
	repo := &whTestRepo{}
	id := uuid.New()
	repo.items = map[uuid.UUID]*webhookdomain.Webhook{
		id: {ID: id, URL: "https://hooks.example.test/e", Events: []string{"case.indexed"}},
	}
	app := webhookTestApp(repo, false)
	got, _ := doWebhook(t, app, http.MethodDelete, "/api/v1/webhooks/"+id.String(), nil)
	if got != 204 {
		t.Fatalf("status = %d want 204", got)
	}
}
