// Review transport tests: in-memory Fiber app.Test with a stub Service.
// Layer: Interface Adapters (HTTP transport). No Docker/DB. We cannot build a
// real application.Service without a TxBeginner + repo, so the stub mimics its
// validation edges: bad UUID -> 404 (BOLA), bad limit -> 400, missing
// If-Match -> 428.
package http

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	identitydomain "docarchive/internal/modules/identity/domain"
	"docarchive/internal/modules/review/application"
	reviewdomain "docarchive/internal/modules/review/domain"
	"docarchive/internal/platform/httpserver"
)

// reviewStubSvc stands in for *application.Service. Only the methods the
// handler calls are defined, with canned data + validation parity.
type reviewStubSvc struct {
	tasks []reviewdomain.Task
}

func (s *reviewStubSvc) List(_ context.Context, f application.ListFilter) ([]reviewdomain.Task, reviewdomain.Counts, string, error) {
	limit := kernel.ClampLimit(f.Limit)
	if f.Status != "" {
		switch reviewdomain.NormalizeStatus(f.Status) {
		case reviewdomain.StatusOpen, reviewdomain.StatusClaimed, reviewdomain.StatusDone:
		default:
			return nil, reviewdomain.Counts{}, "", kernel.BadRequest("status must be open|claimed|done")
		}
	}
	if strings.TrimSpace(f.Assignee) != "" && f.Assignee != "me" {
		if _, err := uuid.Parse(f.Assignee); err != nil {
			return nil, reviewdomain.Counts{}, "", kernel.BadRequest("assignee must be me or a UUID")
		}
	}
	out := s.tasks
	if len(out) > limit {
		out = out[:limit]
	}
	return out, reviewdomain.Counts{Open: len(out)}, "", nil
}

func (s *reviewStubSvc) Claim(_ context.Context, id, actor uuid.UUID) (*reviewdomain.Task, error) {
	for i := range s.tasks {
		if s.tasks[i].ID == id {
			t := s.tasks[i]
			t.Status = reviewdomain.StatusClaimed
			t.AssigneeID = &actor
			return &t, nil
		}
	}
	return nil, kernel.NotFound("review task not found")
}

func (s *reviewStubSvc) Approve(_ context.Context, in application.ApproveInput) (*reviewdomain.Task, *uuid.UUID, error) {
	for i := range s.tasks {
		if s.tasks[i].ID == in.TaskID {
			t := s.tasks[i]
			t.Status = reviewdomain.StatusDone
			return &t, nil, nil
		}
	}
	return nil, nil, kernel.NotFound("review task not found")
}

func (s *reviewStubSvc) Release(_ context.Context, id, actor uuid.UUID, _ bool) (*reviewdomain.Task, error) {
	for i := range s.tasks {
		if s.tasks[i].ID == id {
			t := s.tasks[i]
			t.Status = reviewdomain.StatusOpen
			t.AssigneeID = nil
			return &t, nil
		}
	}
	return nil, kernel.NotFound("review task not found")
}

func (s *reviewStubSvc) CorrectFields(_ context.Context, in application.CorrectInput) (*reviewdomain.ExtractionSnapshot, error) {
	if len(in.Fields) == 0 {
		return nil, kernel.ValidationFailed("fields is required", nil)
	}
	// Validation parity with application.Service.CorrectFields: per-value
	// checks (BIN shape, ISO dates, outcome enum) map to 422.
	for name, f := range in.Fields {
		if err := reviewdomain.ValidateFieldValue(name, f.Value); err != nil {
			return nil, kernel.ValidationFailed("invalid field value", []kernel.FieldError{
				{Field: name, Code: "invalid", Message: err.Error()},
			})
		}
	}
	fields := map[string]reviewdomain.FieldValue{}
	for k, v := range in.Fields {
		fields[k] = reviewdomain.FieldValue{Value: v.Value, Confidence: 1.0, Status: "corrected"}
	}
	return &reviewdomain.ExtractionSnapshot{
		ID: in.ExtractionID, DocumentID: uuid.New(), Fields: fields, Version: in.IfMatch + 1,
	}, nil
}

// reviewTestHandler mirrors Handler but with the stub service, so route
// registration + parsing logic is exercised without a database.
type reviewTestHandler struct {
	svc *reviewStubSvc
}

func (h *reviewTestHandler) Register(r fiber.Router) {
	tasks := r.Group("/review-tasks", httpserver.RequireScope(identitydomain.ScopeReviewWrite))
	tasks.Get("/", h.list)
	tasks.Post("/:task_id/claim", h.claim)
	tasks.Post("/:task_id/approve", h.approve)
	tasks.Post("/:task_id/release", h.release)
	r.Patch("/extractions/:extraction_id/fields",
		httpserver.RequireScope(identitydomain.ScopeReviewWrite), h.correctFields)
}

func (h *reviewTestHandler) list(c *fiber.Ctx) error {
	limit, err := kernel.ParseLimit(c.Query("limit"))
	if err != nil {
		return err
	}
	actor, _ := actorOf(c)
	var batchID *uuid.UUID
	if raw := c.Query("batch_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return kernel.BadRequest("batch_id must be a UUID")
		}
		batchID = &id
	}
	tasks, counts, next, err := h.svc.List(c.UserContext(), application.ListFilter{
		Status: c.Query("status"), Assignee: c.Query("assignee"),
		ActorID: actor, BatchID: batchID, Limit: limit, Cursor: c.Query("cursor"),
	})
	if err != nil {
		return err
	}
	items := make([]reviewTaskResponse, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, toTask(t))
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next,
		"counts": fiber.Map{"open": counts.Open, "claimed": counts.Claimed}})
}

func (h *reviewTestHandler) claim(c *fiber.Ctx) error {
	id, err := taskIDOf(c)
	if err != nil {
		return err
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	t, err := h.svc.Claim(c.UserContext(), id, actor)
	if err != nil {
		return err
	}
	return c.JSON(toTask(*t))
}

func (h *reviewTestHandler) approve(c *fiber.Ctx) error {
	id, err := taskIDOf(c)
	if err != nil {
		return err
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	var req approveRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return kernel.BadRequest("invalid JSON body")
		}
	}
	t, _, err := h.svc.Approve(c.UserContext(), application.ApproveInput{
		TaskID: id, ActorID: actor, IsAdmin: isAdmin(c),
		MissingOK: req.MissingOK, Comment: req.Comment,
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"task_id": t.ID.String(), "status": "done"})
}

func (h *reviewTestHandler) release(c *fiber.Ctx) error {
	id, err := taskIDOf(c)
	if err != nil {
		return err
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	t, err := h.svc.Release(c.UserContext(), id, actor, isAdmin(c))
	if err != nil {
		return err
	}
	return c.JSON(toTask(*t))
}

func (h *reviewTestHandler) correctFields(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("extraction_id"))
	if err != nil {
		return kernel.NotFound("extraction not found")
	}
	version, err := kernel.ParseIfMatch(c.Get("If-Match"))
	if err != nil {
		return err
	}
	var req correctRequest
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	actor, ok := actorOf(c)
	if !ok {
		return kernel.Unauthorized("authentication required")
	}
	fields := make(map[string]application.CorrectField, len(req.Fields))
	for name, f := range req.Fields {
		cf := application.CorrectField{Value: f.Value}
		if f.Source != nil {
			cf.PageNo = f.Source.PageNo
			cf.LineIDs = f.Source.LineIDs
		}
		fields[name] = cf
	}
	snap, err := h.svc.CorrectFields(c.UserContext(), application.CorrectInput{
		ExtractionID: id, IfMatch: version, ActorID: actor,
		Fields: fields, Comment: req.Comment,
	})
	if err != nil {
		return err
	}
	c.Set("ETag", kernel.FormatVersion(snap.Version))
	return c.JSON(fiber.Map{"id": snap.ID.String()})
}

func newReviewFixture() (*fiber.App, uuid.UUID) {
	taskID := uuid.New()
	stub := &reviewStubSvc{tasks: []reviewdomain.Task{{
		ID: taskID, ExtractionID: uuid.New(), DocumentID: uuid.New(),
		Status: reviewdomain.StatusOpen, Reasons: []string{"low_confidence"},
	}}}
	h := &reviewTestHandler{svc: stub}
	app := fiber.New(fiber.Config{ErrorHandler: reviewErrorHandler})
	app.Use(func(c *fiber.Ctx) error {
		httpserver.SetAuthContext(c, &httpserver.AuthContext{
			UserID: uuid.New(), Login: "op", Role: "operator",
			Scopes: []string{identitydomain.ScopeReviewWrite},
		})
		return c.Next()
	})
	h.Register(app.Group("/api/v1"))
	return app, taskID
}

func reviewErrorHandler(c *fiber.Ctx, err error) error {
	return c.Status(kernel.StatusOf(err)).JSON(fiber.Map{
		"code": string(kernel.CodeOf(err)), "detail": kernel.DetailOf(err),
	})
}

func doReview(t *testing.T, app *fiber.App, method, target string, body []byte, headers map[string]string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil && headers["Content-Type"] == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}

func TestReviewList_Defaults200(t *testing.T) {
	app, _ := newReviewFixture()
	got, body := doReview(t, app, http.MethodGet, "/api/v1/review-tasks/", nil, nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, `"items"`) {
		t.Fatalf("body must carry items: %s", body)
	}
}

func TestReviewList_BadLimit400(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodGet, "/api/v1/review-tasks/?limit=bogus", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestReviewList_BadStatus400(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodGet, "/api/v1/review-tasks/?status=bogus", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestReviewClaim_BadUUID404(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost, "/api/v1/review-tasks/not-a-uuid/claim", nil, nil)
	if got != 404 {
		t.Fatalf("BOLA: status = %d want 404", got)
	}
}

func TestReviewClaim_UnknownID404(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost, "/api/v1/review-tasks/"+uuid.NewString()+"/claim", nil, nil)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestReviewClaim_OK(t *testing.T) {
	app, taskID := newReviewFixture()
	got, body := doReview(t, app, http.MethodPost, "/api/v1/review-tasks/"+taskID.String()+"/claim", nil, nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
}

func TestReviewApprove_BadUUID404(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost, "/api/v1/review-tasks/xyz/approve", []byte(`{}`), nil)
	if got != 404 {
		t.Fatalf("BOLA: status = %d want 404", got)
	}
}

func TestReviewRelease_BadUUID404(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost, "/api/v1/review-tasks/xyz/release", nil, nil)
	if got != 404 {
		t.Fatalf("BOLA: status = %d want 404", got)
	}
}

func TestReviewCorrectFields_MissingIfMatch428(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPatch,
		"/api/v1/extractions/"+uuid.NewString()+"/fields",
		[]byte(`{"fields":{"f":{"value":"x"}}}`), nil)
	if got != 428 {
		t.Fatalf("status = %d want 428", got)
	}
}

func TestReviewCorrectFields_BadUUID404(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPatch, "/api/v1/extractions/not-a-uuid/fields",
		[]byte(`{"fields":{"f":{"value":"x"}}}`), map[string]string{"If-Match": `"v1"`})
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestReviewCorrectFields_OK(t *testing.T) {
	app, _ := newReviewFixture()
	got, body := doReview(t, app, http.MethodPatch,
		"/api/v1/extractions/"+uuid.NewString()+"/fields",
		[]byte(`{"fields":{"applicant":{"value":"ACME"}}}`), map[string]string{"If-Match": `"v1"`})
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
}
