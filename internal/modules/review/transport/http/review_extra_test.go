// Review transport edge cases: assignee=me, claim passthrough, approve with
// missing_ok, correctFields BIN validation, release idempotency.
// Layer: Interface Adapters (HTTP transport). No Docker/DB: reuses the stub
// harness from review_test.go (newReviewFixture, doReview).
package http

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestReviewList_AssigneeMe200(t *testing.T) {
	app, _ := newReviewFixture()
	tests := []struct {
		name   string
		target string
	}{
		{name: "assignee me", target: "/api/v1/review-tasks/?assignee=me"},
		{name: "assignee me with status", target: "/api/v1/review-tasks/?assignee=me&status=open"},
		{name: "assignee uuid", target: "/api/v1/review-tasks/?assignee=" + uuid.NewString()},
		{name: "combined filters", target: "/api/v1/review-tasks/?status=open&assignee=me&limit=10"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, body := doReview(t, app, http.MethodGet, tt.target, nil, nil)
			if got != 200 {
				t.Fatalf("status = %d want 200 body=%s", got, body)
			}
			if !strings.Contains(body, `"items"`) {
				t.Fatalf("body must carry items: %s", body)
			}
		})
	}
}

func TestReviewList_BadAssignee400(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodGet, "/api/v1/review-tasks/?assignee=not-a-uuid", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestReviewList_BadBatchID400(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodGet, "/api/v1/review-tasks/?batch_id=xyz", nil, nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestReviewClaim_AlreadyClaimedPassthrough(t *testing.T) {
	app, taskID := newReviewFixture()
	target := "/api/v1/review-tasks/" + taskID.String() + "/claim"
	got, _ := doReview(t, app, http.MethodPost, target, nil, nil)
	if got != 200 {
		t.Fatalf("first claim status = %d want 200", got)
	}
	// Stub is idempotent: a second claim by the same actor still succeeds
	// (the real service extends the lease; a foreign claimer gets 409).
	got2, body := doReview(t, app, http.MethodPost, target, nil, nil)
	if got2 != 200 {
		t.Fatalf("second claim status = %d want 200 body=%s", got2, body)
	}
	if !strings.Contains(body, `"claimed"`) {
		t.Fatalf("claimed task must read status claimed: %s", body)
	}
}

func TestReviewApprove_WithMissingOK(t *testing.T) {
	app, taskID := newReviewFixture()
	// Claim first so the task exists; stub approve ignores ownership.
	_, _ = doReview(t, app, http.MethodPost, "/api/v1/review-tasks/"+taskID.String()+"/claim", nil, nil)
	got, body := doReview(t, app, http.MethodPost,
		"/api/v1/review-tasks/"+taskID.String()+"/approve",
		[]byte(`{"missing_ok":["applicant"],"comment":"accepted"}`), nil)
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, taskID.String()) {
		t.Fatalf("body must echo task_id: %s", body)
	}
}

func TestReviewApprove_EmptyBody200(t *testing.T) {
	app, taskID := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost,
		"/api/v1/review-tasks/"+taskID.String()+"/approve", nil, nil)
	if got != 200 {
		t.Fatalf("empty-body approve status = %d want 200", got)
	}
}

func TestReviewApprove_InvalidJSON400(t *testing.T) {
	app, taskID := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost,
		"/api/v1/review-tasks/"+taskID.String()+"/approve", []byte(`{"missing_ok":`), nil)
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}

func TestReviewApprove_UnknownID404(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost,
		"/api/v1/review-tasks/"+uuid.NewString()+"/approve", []byte(`{}`), nil)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestReviewRelease_IdempotentOpen(t *testing.T) {
	app, taskID := newReviewFixture()
	// Seed task is open; the stub release is idempotent and returns 200
	// (the real service would 409 on an unclaimed task — transport keeps
	// the 200 passthrough so operators can retry safely).
	target := "/api/v1/review-tasks/" + taskID.String() + "/release"
	got, body := doReview(t, app, http.MethodPost, target, nil, nil)
	if got != 200 {
		t.Fatalf("first release status = %d want 200 body=%s", got, body)
	}
	got2, _ := doReview(t, app, http.MethodPost, target, nil, nil)
	if got2 != 200 {
		t.Fatalf("second release status = %d want 200 (idempotent)", got2)
	}
}

func TestReviewRelease_UnknownID404(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPost, "/api/v1/review-tasks/"+uuid.NewString()+"/release", nil, nil)
	if got != 404 {
		t.Fatalf("status = %d want 404", got)
	}
}

func TestReviewCorrectFields_BadBIN422(t *testing.T) {
	app, _ := newReviewFixture()
	got, body := doReview(t, app, http.MethodPatch,
		"/api/v1/extractions/"+uuid.NewString()+"/fields",
		[]byte(`{"fields":{"applicant_bin":{"value":"123"}}}`), map[string]string{"If-Match": `"v1"`})
	if got != 422 {
		t.Fatalf("status = %d want 422 body=%s", got, body)
	}
	if !strings.Contains(body, "validation_failed") {
		t.Fatalf("body must carry validation_failed code: %s", body)
	}
}

func TestReviewCorrectFields_BadDate422(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPatch,
		"/api/v1/extractions/"+uuid.NewString()+"/fields",
		[]byte(`{"fields":{"contract_date":{"value":"not-a-date"}}}`), map[string]string{"If-Match": `"v1"`})
	if got != 422 {
		t.Fatalf("status = %d want 422", got)
	}
}

func TestReviewCorrectFields_EmptyFields422(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPatch,
		"/api/v1/extractions/"+uuid.NewString()+"/fields",
		[]byte(`{"fields":{}}`), map[string]string{"If-Match": `"v1"`})
	if got != 422 {
		t.Fatalf("status = %d want 422", got)
	}
}

func TestReviewCorrectFields_BadJSON400(t *testing.T) {
	app, _ := newReviewFixture()
	got, _ := doReview(t, app, http.MethodPatch,
		"/api/v1/extractions/"+uuid.NewString()+"/fields",
		[]byte(`{"fields":`), map[string]string{"If-Match": `"v1"`})
	if got != 400 {
		t.Fatalf("status = %d want 400", got)
	}
}
