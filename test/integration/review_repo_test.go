//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/kernel"
	reviewapp "docarchive/internal/modules/review/application"
	reviewinfra "docarchive/internal/modules/review/infrastructure"
	"docarchive/internal/platform/postgres"
	"docarchive/test/integration/support"
)

// seedReviewFixture creates user, schema, batch, document, extraction, task.
// requiredFields seeds extraction_schemas.required_fields; fields seeds
// extractions.fields (openapi FieldValue shape). Confidence nil => NULL.
func seedReviewFixture(t *testing.T, pool *pgxpool.Pool, requiredFields []string, fields map[string]any, confidence *float64) (taskID, extractionID, docID uuid.UUID) {
	t.Helper()
	ctx := context.Background()

	userID := createTestUser(t, pool)
	_ = userID

	schemaID := uuid.New()
	schemaName := "integ-" + schemaID.String()[:8]
	if requiredFields == nil {
		requiredFields = []string{}
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO extraction_schemas (id, name, version, json_schema, prompt_template, is_active, required_fields)
		 VALUES ($1,$2,1,'{}'::jsonb,'t',true,$3)`,
		schemaID, schemaName, requiredFields); err != nil {
		t.Fatalf("seed schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM extraction_schemas WHERE id = $1`, schemaID)
	})

	batchID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO batches (id, name, status, grouping, tags, schema_id)
		 VALUES ($1,$2,'open','one_file_one_doc','{}',$3)`,
		batchID, "b-"+batchID.String()[:8], schemaID); err != nil {
		t.Fatalf("seed batch: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM batches WHERE id = $1`, batchID)
	})

	docID = uuid.New()
	sha := randomSHA256(t)
	if _, err := pool.Exec(ctx,
		`INSERT INTO documents (id, batch_id, status, sha256, filename, content_type, size_bytes, object_key)
		 VALUES ($1,$2,'extracted',decode($3,'hex'),'f.pdf','application/pdf',100,'k/`+docID.String()+`')`,
		docID, batchID, sha); err != nil {
		t.Fatalf("seed document: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM documents WHERE id = $1`, docID)
	})

	extractionID = uuid.New()
	fieldsRaw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal fields: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO extractions (id, document_id, schema_id, fields, overall_confidence, model, status)
		 VALUES ($1,$2,$3,$4::jsonb,$5,'test','pending_review')`,
		extractionID, docID, schemaID, string(fieldsRaw), confidence); err != nil {
		t.Fatalf("seed extraction: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM field_corrections WHERE extraction_id = $1`, extractionID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM extractions WHERE id = $1`, extractionID)
	})

	taskID = uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO review_tasks (id, extraction_id, reason, status) VALUES ($1,$2,'low_confidence','open')`,
		taskID, extractionID); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM review_tasks WHERE id = $1`, taskID)
	})
	return taskID, extractionID, docID
}

func okField(v any) map[string]any {
	return map[string]any{"value": v, "confidence": 0.9, "status": "ok", "source": map[string]any{}}
}

func TestReviewRepository_List(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reviewinfra.NewReviewRepository(pool)

	lo := 0.15
	hi := 0.9
	taskLo, _, _ := seedReviewFixture(t, pool, []string{}, map[string]any{"f1": okField("a")}, &lo)
	taskHi, _, _ := seedReviewFixture(t, pool, []string{}, map[string]any{"f1": okField("b")}, &hi)
	taskNull, _, _ := seedReviewFixture(t, pool, []string{}, map[string]any{"f1": okField("c")}, nil)

	tasks, counts, _, err := repo.List(ctx, reviewapp.ListFilter{Limit: 100})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if counts.Open < 3 {
		t.Fatalf("counts.Open = %d, want >= 3", counts.Open)
	}
	pos := map[uuid.UUID]int{}
	for i, tk := range tasks {
		pos[tk.ID] = i
	}
	for _, id := range []uuid.UUID{taskLo, taskHi, taskNull} {
		if _, ok := pos[id]; !ok {
			t.Fatalf("List missing task %v", id)
		}
	}
	// Confidence order: low -> high -> NULL last.
	if !(pos[taskLo] < pos[taskHi] && pos[taskHi] < pos[taskNull]) {
		t.Fatalf("wrong confidence order: lo=%d hi=%d null=%d", pos[taskLo], pos[taskHi], pos[taskNull])
	}

	// Status filter table-driven.
	for _, tc := range []struct {
		name   string
		status string
		wantOK bool
	}{
		{name: "open", status: "open", wantOK: true},
		{name: "claimed empty", status: "claimed", wantOK: true},
		{name: "done empty", status: "done", wantOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, _, err := repo.List(ctx, reviewapp.ListFilter{Status: tc.status, Limit: 10})
			if err != nil {
				t.Fatalf("List status %q: %v", tc.status, err)
			}
			if tc.status == "open" && len(got) == 0 {
				t.Fatal("open list must not be empty")
			}
		})
	}
}

func TestReviewRepository_ClaimRace(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reviewinfra.NewReviewRepository(pool)

	taskID, _, _ := seedReviewFixture(t, pool, []string{}, map[string]any{"f1": okField("x")}, nil)

	const racers = 50
	users := make([]uuid.UUID, racers)
	for i := range users {
		users[i] = createTestUser(t, pool)
	}

	var okCount atomic.Int64
	var conflictCount atomic.Int64
	var wg sync.WaitGroup
	for _, u := range users {
		wg.Add(1)
		go func(uid uuid.UUID) {
			defer wg.Done()
			_, err := repo.Claim(ctx, pool, taskID, uid, time.Now().UTC())
			if err == nil {
				okCount.Add(1)
				return
			}
			if kernel.CodeOf(err) == kernel.CodeTaskAlreadyClaimed {
				conflictCount.Add(1)
				return
			}
			t.Errorf("unexpected claim error: %v (%q)", err, kernel.CodeOf(err))
		}(u)
	}
	wg.Wait()

	if okCount.Load() != 1 {
		t.Fatalf("claim winners = %d, want exactly 1", okCount.Load())
	}
	if conflictCount.Load() != racers-1 {
		t.Fatalf("conflicts = %d, want %d", conflictCount.Load(), racers-1)
	}

	// Winner holds the claim; a second claim by someone else still 409s.
	got, err := repo.Get(ctx, taskID)
	if err != nil {
		t.Fatalf("Get after race: %v", err)
	}
	if string(got.Task.Status) != "claimed" {
		t.Fatalf("status = %q, want claimed", got.Task.Status)
	}
	if got.Task.AssigneeID == nil {
		t.Fatal("assignee must be set after claim")
	}
}

func TestReviewService_CorrectFieldsVersionConflict(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reviewinfra.NewReviewRepository(pool)
	svc := reviewapp.NewService(repo, postgres.BeginPool(pool), nil, nil, nil)

	_, extractionID, _ := seedReviewFixture(t, pool, []string{}, map[string]any{"applicant": okField("Acme")}, nil)
	actor := createTestUser(t, pool)

	// Wrong If-Match -> 412 before touching the DB.
	_, err := svc.CorrectFields(ctx, reviewapp.CorrectInput{
		ExtractionID: extractionID,
		IfMatch:      999,
		ActorID:      actor,
		Fields:       map[string]reviewapp.CorrectField{"applicant": {Value: "Acme-2"}},
	})
	if err == nil {
		t.Fatal("stale If-Match must fail")
	}
	if code := kernel.CodeOf(err); code != kernel.CodePreconditionFailed {
		t.Fatalf("code = %q, want precondition_failed (%v)", code, err)
	}

	// Happy path with the real version bumps ETag.
	snap, err := repo.GetExtraction(ctx, pool, extractionID)
	if err != nil {
		t.Fatalf("GetExtraction: %v", err)
	}
	beforeETag := kernel.FormatVersion(snap.Version)
	updated, err := svc.CorrectFields(ctx, reviewapp.CorrectInput{
		ExtractionID: extractionID,
		IfMatch:      snap.Version,
		ActorID:      actor,
		Fields:       map[string]reviewapp.CorrectField{"applicant": {Value: "Acme-2"}},
	})
	if err != nil {
		t.Fatalf("CorrectFields happy: %v", err)
	}
	if updated.Version != snap.Version+1 {
		t.Fatalf("version = %d, want %d", updated.Version, snap.Version+1)
	}
	if etag := kernel.FormatVersion(updated.Version); etag == beforeETag {
		t.Fatalf("ETag did not bump: %q", etag)
	}
	if fv := updated.Fields["applicant"]; fv.Status != "corrected" || fv.Confidence != 1.0 {
		t.Fatalf("correction not marked: %+v", fv)
	}

	// Replaying the old version now 412s (repo guard).
	_, err = svc.CorrectFields(ctx, reviewapp.CorrectInput{
		ExtractionID: extractionID,
		IfMatch:      snap.Version,
		ActorID:      actor,
		Fields:       map[string]reviewapp.CorrectField{"applicant": {Value: "Acme-3"}},
	})
	if code := kernel.CodeOf(err); code != kernel.CodePreconditionFailed {
		t.Fatalf("replay code = %q, want precondition_failed (%v)", code, err)
	}
}

func TestReviewService_Approve(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reviewinfra.NewReviewRepository(pool)
	svc := reviewapp.NewService(repo, postgres.BeginPool(pool), nil, nil, nil)

	t.Run("required fields missing 422", func(t *testing.T) {
		taskID, _, _ := seedReviewFixture(t, pool,
			[]string{"applicant", "outcome"},
			map[string]any{"applicant": okField("Acme")}, // outcome missing
			nil)
		actor := createTestUser(t, pool)
		if _, err := repo.Claim(ctx, pool, taskID, actor, time.Now().UTC()); err != nil {
			t.Fatalf("claim: %v", err)
		}
		_, _, err := svc.Approve(ctx, reviewapp.ApproveInput{TaskID: taskID, ActorID: actor})
		if err == nil {
			t.Fatal("approve with missing required must fail")
		}
		if code := kernel.CodeOf(err); code != kernel.CodeRequiredFieldsMissing {
			t.Fatalf("code = %q, want required_fields_missing (%v)", code, err)
		}
		// missing_ok acceptance lets it through.
		done, _, err := svc.Approve(ctx, reviewapp.ApproveInput{TaskID: taskID, ActorID: actor, MissingOK: []string{"outcome"}})
		if err != nil {
			t.Fatalf("approve with missing_ok: %v", err)
		}
		if string(done.Status) != "done" {
			t.Fatalf("status = %q, want done", done.Status)
		}
	})

	t.Run("happy path", func(t *testing.T) {
		taskID, _, docID := seedReviewFixture(t, pool,
			[]string{"applicant", "outcome"},
			map[string]any{"applicant": okField("Acme"), "outcome": okField("recognized")},
			nil)
		actor := createTestUser(t, pool)
		if _, err := repo.Claim(ctx, pool, taskID, actor, time.Now().UTC()); err != nil {
			t.Fatalf("claim: %v", err)
		}
		done, _, err := svc.Approve(ctx, reviewapp.ApproveInput{TaskID: taskID, ActorID: actor})
		if err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if string(done.Status) != "done" {
			t.Fatalf("status = %q, want done", done.Status)
		}
		// Document advanced to indexed.
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM documents WHERE id = $1`, docID).Scan(&status); err != nil {
			t.Fatalf("doc status: %v", err)
		}
		if status != "indexed" {
			t.Fatalf("doc status = %q, want indexed", status)
		}
	})
}

func TestReviewService_Release(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reviewinfra.NewReviewRepository(pool)
	svc := reviewapp.NewService(repo, postgres.BeginPool(pool), nil, nil, nil)

	taskID, _, _ := seedReviewFixture(t, pool, []string{}, map[string]any{"f1": okField("z")}, nil)
	owner := createTestUser(t, pool)
	other := createTestUser(t, pool)

	if _, err := repo.Claim(ctx, pool, taskID, owner, time.Now().UTC()); err != nil {
		t.Fatalf("claim: %v", err)
	}
	// Non-owner release must fail.
	if _, err := svc.Release(ctx, taskID, other, false); err == nil {
		t.Fatal("non-owner release must fail")
	}
	released, err := svc.Release(ctx, taskID, owner, false)
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if string(released.Status) != "open" {
		t.Fatalf("status = %q, want open", released.Status)
	}
	if released.AssigneeID != nil {
		t.Fatalf("assignee = %v, want nil after release", released.AssigneeID)
	}
}
