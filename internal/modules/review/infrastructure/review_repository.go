// Package infrastructure implements the review ports with pgx.
//
// Status mapping: 00001_init.sql used review_tasks.status
// open|claimed|approved; migration 00003 renamed it to open|claimed|done to
// match api/openapi.yaml. Reads accept both spellings (approved -> done);
// writes always use done.
package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/review/application"
	"docarchive/internal/modules/review/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.ReviewRepository = (*ReviewRepository)(nil)

// ReviewRepository is the pgx adapter for the review queue.
type ReviewRepository struct {
	db postgres.Querier
}

// NewReviewRepository builds the adapter. Pass *pgxpool.Pool for reads;
// mutating calls take their own tx.
func NewReviewRepository(db postgres.Querier) *ReviewRepository {
	return &ReviewRepository{db: db}
}

// List returns the confidence-ordered page plus open/claimed counts.
// Sort is fixed: COALESCE(extractions.overall_confidence, 2) ASC, id ASC
// (NULL confidence sorts last), with keyset pagination over that tuple.
func (r *ReviewRepository) List(ctx context.Context, f application.ListFilter) ([]domain.Task, domain.Counts, string, error) {
	args := []any{}
	where := []string{"1=1"}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}

	if f.Status != "" {
		switch domain.NormalizeStatus(f.Status) {
		case domain.StatusOpen:
			add("rt.status = $%d", domain.StatusOpen.DBValue())
		case domain.StatusClaimed:
			add("rt.status = $%d", domain.StatusClaimed.DBValue())
		case domain.StatusDone:
			// Defensive: pre-00003 rows still read as approved until migrated.
			where = append(where, "rt.status IN ('done','approved')")
		default:
			return nil, domain.Counts{}, "", kernel.BadRequest("status must be open|claimed|done")
		}
	}
	if strings.TrimSpace(f.Assignee) != "" {
		if f.Assignee == "me" {
			add("rt.assignee_id = $%d", f.ActorID)
		} else if id, err := uuid.Parse(f.Assignee); err == nil {
			add("rt.assignee_id = $%d", id)
		} else {
			return nil, domain.Counts{}, "", kernel.BadRequest("assignee must be me or a UUID")
		}
	}
	if f.BatchID != nil {
		add("d.batch_id = $%d", *f.BatchID)
	}

	// Keyset over (COALESCE(confidence,2), rt.id) ASC.
	cursorConf := 0.0
	var cursorID uuid.UUID
	if strings.TrimSpace(f.Cursor) != "" {
		c, id, err := domain.DecodeListCursor(f.Cursor)
		if err != nil {
			return nil, domain.Counts{}, "", err
		}
		cursorConf, cursorID = c, id
		where = append(where, fmt.Sprintf("(COALESCE(e.overall_confidence, 2), rt.id) > ($%d, $%d)",
			len(args)+1, len(args)+2))
		args = append(args, cursorConf, cursorID)
	}

	limit := kernel.ClampLimit(f.Limit)
	args = append(args, limit+1)

	q := fmt.Sprintf(`
		SELECT rt.id, rt.extraction_id, e.document_id, d.batch_id, rt.reason,
		       rt.status, rt.assignee_id, rt.claimed_at, rt.lease_expires_at,
		       e.overall_confidence, rt.created_at, rt.updated_at
		FROM review_tasks rt
		JOIN extractions e ON e.id = rt.extraction_id
		JOIN documents d ON d.id = e.document_id
		WHERE %s
		ORDER BY COALESCE(e.overall_confidence, 2) ASC, rt.id ASC
		LIMIT $%d`, strings.Join(where, " AND "), len(args))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, domain.Counts{}, "", mapErr(err)
	}
	defer rows.Close()

	var tasks []domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, domain.Counts{}, "", mapErr(err)
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Counts{}, "", mapErr(err)
	}

	next := ""
	if len(tasks) > limit {
		tasks = tasks[:limit]
		last := tasks[len(tasks)-1]
		next = domain.EncodeListCursor(last.OverallConfidence, last.ID)
	}

	counts, err := r.counts(ctx, f)
	if err != nil {
		return nil, domain.Counts{}, "", err
	}
	if tasks == nil {
		tasks = []domain.Task{}
	}
	return tasks, counts, next, nil
}

func (r *ReviewRepository) counts(ctx context.Context, f application.ListFilter) (domain.Counts, error) {
	args := []any{}
	where := []string{"1=1"}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if strings.TrimSpace(f.Assignee) != "" {
		if f.Assignee == "me" {
			add("rt.assignee_id = $%d", f.ActorID)
		} else if id, err := uuid.Parse(f.Assignee); err == nil {
			add("rt.assignee_id = $%d", id)
		}
	}
	if f.BatchID != nil {
		add("d.batch_id = $%d", *f.BatchID)
	}
	q := fmt.Sprintf(`
		SELECT
		  COUNT(*) FILTER (WHERE rt.status = 'open'),
		  COUNT(*) FILTER (WHERE rt.status = 'claimed')
		FROM review_tasks rt
		JOIN extractions e ON e.id = rt.extraction_id
		JOIN documents d ON d.id = e.document_id
		WHERE %s`, strings.Join(where, " AND "))
	var c domain.Counts
	if err := r.db.QueryRow(ctx, q, args...).Scan(&c.Open, &c.Claimed); err != nil {
		return domain.Counts{}, mapErr(err)
	}
	return c, nil
}

// Get fetches one task with extraction/document context.
func (r *ReviewRepository) Get(ctx context.Context, id uuid.UUID) (*application.TaskDetail, error) {
	var d application.TaskDetail
	var t domain.Task
	err := r.db.QueryRow(ctx, `
		SELECT rt.id, rt.extraction_id, e.document_id, d.batch_id, rt.reason,
		       rt.status, rt.assignee_id, rt.claimed_at, rt.lease_expires_at,
		       e.overall_confidence, rt.created_at, rt.updated_at
		FROM review_tasks rt
		JOIN extractions e ON e.id = rt.extraction_id
		JOIN documents d ON d.id = e.document_id
		WHERE rt.id = $1`, id).Scan(
		&t.ID, &t.ExtractionID, &t.DocumentID, &t.BatchID, new(string),
		new(string), &t.AssigneeID, &t.ClaimedAt, &t.LeaseExpiresAt,
		&t.OverallConfidence, &t.CreatedAt, &t.UpdatedAt)
	_ = d
	_ = t
	_ = err
	// Full scan is done via scanTask below to keep column order in one place.
	row := r.db.QueryRow(ctx, `
		SELECT rt.id, rt.extraction_id, e.document_id, d.batch_id, rt.reason,
		       rt.status, rt.assignee_id, rt.claimed_at, rt.lease_expires_at,
		       e.overall_confidence, rt.created_at, rt.updated_at
		FROM review_tasks rt
		JOIN extractions e ON e.id = rt.extraction_id
		JOIN documents d ON d.id = e.document_id
		WHERE rt.id = $1`, id)
	task, err := scanTaskRow(row)
	if err != nil {
		if isNoRows(err) {
			return nil, kernel.NotFound("review task not found")
		}
		return nil, mapErr(err)
	}
	return &application.TaskDetail{Task: task, ExtractionID: task.ExtractionID, DocumentID: task.DocumentID}, nil
}

// Claim atomically claims an open (or lease-expired) task.
// UPDATE ... WHERE status='open' guarantees exactly one winner under
// concurrency; a live claim by someone else returns task_already_claimed
// with the assignee in details; a re-claim by the owner extends the lease.
func (r *ReviewRepository) Claim(ctx context.Context, tx application.DB, id, userID uuid.UUID, now time.Time) (*domain.Task, error) {
	lease := now.Add(domain.LeaseDuration)
	// Fast path: open or lease-expired rows are claimable by anyone.
	row := tx.QueryRow(ctx, `
		UPDATE review_tasks SET status = 'claimed', assignee_id = $2,
		       claimed_at = $3, lease_expires_at = $4, updated_at = $3
		WHERE id = $1 AND (status = 'open' OR
		  (status = 'claimed' AND (lease_expires_at IS NULL OR lease_expires_at <= $3 OR
		    (claimed_at IS NULL OR claimed_at <= $3 - make_interval(secs => 1800)))))
		RETURNING id`, id, userID, now, lease)
	var claimedID uuid.UUID
	if err := row.Scan(&claimedID); err == nil {
		return r.getTx(ctx, tx, id)
	} else if !isNoRows(err) {
		return nil, mapErr(err)
	}
	// Slow path: the task is live-claimed or finished. Read it to decide.
	cur, err := r.getTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	switch domain.NormalizeStatus(string(cur.Status)) {
	case domain.StatusClaimed:
		if cur.AssigneeID != nil && *cur.AssigneeID == userID {
			// Owner re-claim extends the lease without resetting claimed_at.
			if _, err := tx.Exec(ctx, `
				UPDATE review_tasks SET lease_expires_at = $2, updated_at = $3
				WHERE id = $1 AND status = 'claimed' AND assignee_id = $4`,
				id, lease, now, userID); err != nil {
				return nil, mapErr(err)
			}
			return r.getTx(ctx, tx, id)
		}
		assignee := ""
		if cur.AssigneeID != nil {
			assignee = cur.AssigneeID.String()
		}
		return nil, kernel.TaskAlreadyClaimed("task already claimed",
			map[string]any{"assignee_id": assignee})
	case domain.StatusDone:
		return nil, kernel.InvalidState("task is already done")
	case domain.StatusOpen:
		// Lost a race between the UPDATE and the SELECT; surface as a
		// conflict so the caller retries instead of seeing a stale open row.
		return nil, kernel.TaskAlreadyClaimed("task already claimed", map[string]any{})
	default:
		return nil, kernel.InvalidState(fmt.Sprintf("cannot claim task in status %q", cur.Status))
	}
}

// Save persists status/assignee/lease changes (release, expiry reset).
func (r *ReviewRepository) Save(ctx context.Context, tx application.DB, t *domain.Task) error {
	tag, err := tx.Exec(ctx, `
		UPDATE review_tasks SET status = $2, assignee_id = $3, claimed_at = $4,
		       lease_expires_at = $5, updated_at = $6 WHERE id = $1`,
		t.ID, t.Status.DBValue(), t.AssigneeID, t.ClaimedAt, t.LeaseExpiresAt, t.UpdatedAt)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.NotFound("review task not found")
	}
	return nil
}

// GetExtraction reads the extraction plus its schema's required fields.
func (r *ReviewRepository) GetExtraction(ctx context.Context, q application.DB, id uuid.UUID) (*domain.ExtractionSnapshot, error) {
	var snap domain.ExtractionSnapshot
	var fieldsRaw []byte
	var required []string
	var version int
	var status string
	err := q.QueryRow(ctx, `
		SELECT e.id, e.document_id, e.schema_id, e.fields, e.status, e.version,
		       COALESCE(s.required_fields, '{}')
		FROM extractions e LEFT JOIN extraction_schemas s ON s.id = e.schema_id
		WHERE e.id = $1`, id).Scan(
		&snap.ID, &snap.DocumentID, &snap.SchemaID, &fieldsRaw, &status, &version, &required)
	if isNoRows(err) {
		return nil, kernel.NotFound("extraction not found")
	}
	if err != nil {
		return nil, mapErr(err)
	}
	fields := map[string]domain.FieldValue{}
	if len(fieldsRaw) > 0 {
		var raw map[string]struct {
			Value      any            `json:"value"`
			Confidence float64        `json:"confidence"`
			Status     string         `json:"status"`
			Source     map[string]any `json:"source"`
		}
		if err := json.Unmarshal(fieldsRaw, &raw); err != nil {
			return nil, kernel.Internal("report request_id to support")
		}
		for k, v := range raw {
			fields[k] = domain.FieldValue{Value: v.Value, Confidence: v.Confidence, Status: v.Status, Source: v.Source}
		}
	}
	snap.Fields = fields
	snap.Status = status
	snap.Version = version
	snap.RequiredFields = required
	return &snap, nil
}

// SaveExtraction persists corrected fields with an atomic version bump:
// concurrent writers get 412 precondition_failed instead of lost updates.
func (r *ReviewRepository) SaveExtraction(ctx context.Context, tx application.DB, e *domain.ExtractionSnapshot, _ uuid.UUID) error {
	fieldsRaw, err := json.Marshal(e.Fields)
	if err != nil {
		return kernel.Internal("report request_id to support")
	}
	oldVersion := e.Version - 1
	tag, err := tx.Exec(ctx, `
		UPDATE extractions SET fields = $2, version = $3, updated_at = now()
		WHERE id = $1 AND version = $4`, e.ID, fieldsRaw, e.Version, oldVersion)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.PreconditionFailed("extraction was modified concurrently").WithDetails(
			map[string]any{"etag": kernel.FormatVersion(oldVersion + 1)})
	}
	return nil
}

// RecordCorrections writes field_corrections rows.
func (r *ReviewRepository) RecordCorrections(ctx context.Context, tx application.DB, extractionID uuid.UUID, rows []domain.FieldCorrection) error {
	for _, c := range rows {
		oldRaw, _ := json.Marshal(c.OldValue)
		newRaw, _ := json.Marshal(c.NewValue)
		if _, err := tx.Exec(ctx, `
			INSERT INTO field_corrections (extraction_id, field, old_value, new_value, user_id)
			VALUES ($1, $2, $3, $4, $5)`,
			extractionID, c.Field, oldRaw, newRaw, c.UserID); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// Approve marks extraction approved, document indexed and task done.
func (r *ReviewRepository) Approve(ctx context.Context, tx application.DB, task *domain.Task) error {
	if _, err := tx.Exec(ctx, `UPDATE extractions SET status = 'approved', updated_at = now() WHERE id = $1`,
		task.ExtractionID); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET status = 'indexed', updated_at = now() WHERE id = $1`,
		task.DocumentID); err != nil {
		return mapErr(err)
	}
	tag, err := tx.Exec(ctx, `UPDATE review_tasks SET status = 'done', updated_at = now() WHERE id = $1`, task.ID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return kernel.NotFound("review task not found")
	}
	return nil
}

// SweepExpired resets claimed tasks whose lease lapsed (scheduler backstop;
// the lazy path in Service covers reads).
func (r *ReviewRepository) SweepExpired(ctx context.Context, now time.Time) (int64, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE review_tasks SET status = 'open', assignee_id = NULL,
		       claimed_at = NULL, lease_expires_at = NULL, updated_at = $1
		WHERE status = 'claimed' AND (lease_expires_at IS NULL OR lease_expires_at <= $1 OR
		  (claimed_at IS NULL OR claimed_at <= $1 - make_interval(secs => 1800)))`, now)
	if err != nil {
		return 0, mapErr(err)
	}
	return tag.RowsAffected(), nil
}

func (r *ReviewRepository) getTx(ctx context.Context, q application.DB, id uuid.UUID) (*domain.Task, error) {
	row := q.QueryRow(ctx, `
		SELECT rt.id, rt.extraction_id, e.document_id, d.batch_id, rt.reason,
		       rt.status, rt.assignee_id, rt.claimed_at, rt.lease_expires_at,
		       e.overall_confidence, rt.created_at, rt.updated_at
		FROM review_tasks rt
		JOIN extractions e ON e.id = rt.extraction_id
		JOIN documents d ON d.id = e.document_id
		WHERE rt.id = $1`, id)
	t, err := scanTaskRow(row)
	if err != nil {
		if isNoRows(err) {
			return nil, kernel.NotFound("review task not found")
		}
		return nil, mapErr(err)
	}
	return &t, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanTask(rows pgx.Rows) (domain.Task, error) {
	var t domain.Task
	var reason string
	var status string
	var batchID *uuid.UUID
	err := rows.Scan(&t.ID, &t.ExtractionID, &t.DocumentID, &batchID, &reason,
		&status, &t.AssigneeID, &t.ClaimedAt, &t.LeaseExpiresAt,
		&t.OverallConfidence, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return domain.Task{}, err
	}
	t.BatchID = batchID
	t.Status = domain.NormalizeStatus(status)
	t.Reasons = splitReasons(reason)
	return t, nil
}

func scanTaskRow(row pgx.Row) (domain.Task, error) {
	var t domain.Task
	var reason string
	var status string
	var batchID *uuid.UUID
	err := row.Scan(&t.ID, &t.ExtractionID, &t.DocumentID, &batchID, &reason,
		&status, &t.AssigneeID, &t.ClaimedAt, &t.LeaseExpiresAt,
		&t.OverallConfidence, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return domain.Task{}, err
	}
	t.BatchID = batchID
	t.Status = domain.NormalizeStatus(status)
	t.Reasons = splitReasons(reason)
	return t, nil
}

// splitReasons turns the single DB reason column into the API reasons array.
func splitReasons(reason string) []string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return []string{}
	}
	parts := strings.Split(reason, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isNoRows(err error) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(interface{ Error() string }); ok {
		_ = e
	}
	return strings.Contains(err.Error(), "no rows in result set")
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if kernel.CodeOf(err) != kernel.CodeInternalError {
		return err
	}
	// Never leak raw SQL text: constraint/connection details stay server-side.
	return kernel.Internal("report request_id to support")
}
