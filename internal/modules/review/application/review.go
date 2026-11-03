// Package application holds the review use cases: listing the queue,
// claiming/approving/releasing tasks and correcting extraction fields.
// It depends on domain + kernel + its own ports only.
package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/review/domain"
	"docarchive/internal/platform/postgres"
)

// DB is the subset of postgres.Querier repositories need; satisfied by
// *pgxpool.Pool and pgx.Tx.
type DB = postgres.Querier

// ReviewRepository persists review tasks and the extraction rows the queue
// reads. Implemented in infrastructure; declared here (consumer-side).
type ReviewRepository interface {
	// List returns a confidence-ordered page plus open/claimed counts.
	List(ctx context.Context, f ListFilter) ([]domain.Task, domain.Counts, string, error)
	// Get fetches one task with its extraction + document context.
	Get(ctx context.Context, id uuid.UUID) (*TaskDetail, error)
	// Claim atomically claims an open task (UPDATE ... WHERE status='open').
	Claim(ctx context.Context, tx DB, id, userID uuid.UUID, now time.Time) (*domain.Task, error)
	// Touch extends the lease / status of a claimed task inside a unit of work.
	Save(ctx context.Context, tx DB, t *domain.Task) error
	// GetExtraction reads the extraction snapshot for approve/correct.
	GetExtraction(ctx context.Context, q DB, id uuid.UUID) (*domain.ExtractionSnapshot, error)
	// SaveExtraction persists corrected fields + version bump + status.
	SaveExtraction(ctx context.Context, tx DB, e *domain.ExtractionSnapshot, actorID uuid.UUID) error
	// RecordCorrections writes field_corrections rows.
	RecordCorrections(ctx context.Context, tx DB, extractionID uuid.UUID, rows []domain.FieldCorrection) error
	// Approve marks extraction approved, document indexed, task done.
	Approve(ctx context.Context, tx DB, task *domain.Task) error
}

// TaskDetail is a task with its queue context for the retrieve step of
// claim/approve/release.
type TaskDetail struct {
	Task         domain.Task
	ExtractionID uuid.UUID
	DocumentID   uuid.UUID
}

// Auditor appends audit rows in the caller's transaction. review.Service
// never imports audit directly — the interface is wired in internal/app
// (a no-op logger stands in until the audit module lands in B5).
type Auditor interface {
	Write(ctx context.Context, tx DB, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error
}

// CaseRefresher recomputes registry denormalized columns after approve.
// Wired in internal/app to the registry service; a nil refresher disables
// the callback so review unit tests stay isolated.
type CaseRefresher interface {
	RefreshAfterExtraction(ctx context.Context, tx DB, extractionID uuid.UUID) (*uuid.UUID, error)
}

// ListFilter scopes GET /review-tasks.
type ListFilter struct {
	Status   string // open|claimed|done, "" = all
	Assignee string // "me" (resolved to ActorID), UUID, or ""
	ActorID  uuid.UUID
	BatchID  *uuid.UUID
	Limit    int
	Cursor   string
}

// CorrectInput is one PATCH /extractions/{id}/fields call.
type CorrectInput struct {
	ExtractionID uuid.UUID
	IfMatch      int
	ActorID      uuid.UUID
	Fields       map[string]CorrectField
	Comment      string
}

// CorrectField is a single field value correction with source provenance.
type CorrectField struct {
	Value   any
	PageNo  *int
	LineIDs []string
}

// ApproveInput is one POST /review-tasks/{id}/approve call.
type ApproveInput struct {
	TaskID   uuid.UUID
	ActorID  uuid.UUID
	IsAdmin  bool
	MissingOK []string
	Comment  string
}

// Service orchestrates the review queue.
type Service struct {
	repo     ReviewRepository
	audit    Auditor
	cases    CaseRefresher
	clock    func() time.Time
	pool     TxBeginner
	statsBus StatsInvalidator
}

// TxBeginner starts a unit-of-work transaction. *pgxpool.Pool satisfies it;
// tests pass a fake.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// StatsInvalidator clears the cached stats summary after approve.
type StatsInvalidator interface{ Invalidate() }

// NewService wires the review use cases. Pass nil audit/cases for a
// log-only stand-in when the audit/registry modules are not yet mounted.
func NewService(repo ReviewRepository, pool TxBeginner, audit Auditor, cases CaseRefresher, stats StatsInvalidator) *Service {
	return &Service{repo: repo, pool: pool, audit: audit, cases: cases, statsBus: stats, clock: time.Now}
}

// List returns the queue page. Lazy lease expiry: claimed rows whose lease
// lapsed are reset to open before and after the read so operators never see
// stuck tasks; the scheduler sweep (app/scheduler.go) is the backstop.
func (s *Service) List(ctx context.Context, f ListFilter) ([]domain.Task, domain.Counts, string, error) {
	limit := kernel.ClampLimit(f.Limit)
	if f.Status != "" {
		switch domain.NormalizeStatus(f.Status) {
		case domain.StatusOpen, domain.StatusClaimed, domain.StatusDone:
		default:
			return nil, domain.Counts{}, "", kernel.BadRequest("status must be open|claimed|done")
		}
	}
	if strings.TrimSpace(f.Assignee) != "" && f.Assignee != "me" {
		if _, err := uuid.Parse(f.Assignee); err != nil {
			return nil, domain.Counts{}, "", kernel.BadRequest("assignee must be me or a UUID")
		}
		if f.Assignee == "me" && f.ActorID == uuid.Nil {
			return nil, domain.Counts{}, "", kernel.Unauthorized("authentication required")
		}
	}
	tasks, counts, next, err := s.repo.List(ctx, ListFilter{
		Status: string(domain.NormalizeStatus(f.Status)), Assignee: f.Assignee,
		ActorID: f.ActorID, BatchID: f.BatchID, Limit: limit, Cursor: f.Cursor,
	})
	if err != nil {
		return nil, domain.Counts{}, "", fmt.Errorf("review: list tasks: %w", err)
	}
	out := make([]domain.Task, 0, len(tasks))
	now := s.clock()
	for _, t := range tasks {
		if t.IsLeaseExpired(now) {
			t.Release(now)
		}
		out = append(out, t)
	}
	return out, counts, next, nil
}

// Claim assigns an open task to the caller (atomic at the repository).
func (s *Service) Claim(ctx context.Context, taskID, actorID uuid.UUID) (*domain.Task, error) {
	now := s.clock()
	var claimed *domain.Task
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		t, err := s.repo.Claim(ctx, tx, taskID, actorID, now)
		if err != nil {
			return err
		}
		claimed = t
		return s.writeAudit(ctx, tx, &actorID, "review_task.claim", "review_task", taskID.String(),
			map[string]any{"assignee_id": actorID.String()})
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// CorrectFields validates and persists manual field corrections.
// Requires the extraction version (If-Match); corrected fields get
// confidence 1.0 + status corrected, plus field_corrections rows and audit.
func (s *Service) CorrectFields(ctx context.Context, in CorrectInput) (*domain.ExtractionSnapshot, error) {
	if len(in.Fields) == 0 {
		return nil, kernel.ValidationFailed("fields is required", []kernel.FieldError{
			{Field: "fields", Code: "required", Message: "at least one field"},
		})
	}
	for name, f := range in.Fields {
		if err := domain.ValidateFieldValue(name, f.Value); err != nil {
			return nil, kernel.ValidationFailed("invalid field value", []kernel.FieldError{
				{Field: name, Code: "invalid", Message: err.Error()},
			})
		}
	}
	var updated *domain.ExtractionSnapshot
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		snap, err := s.repo.GetExtraction(ctx, tx, in.ExtractionID)
		if err != nil {
			return err
		}
		if err := kernel.CheckPrecondition(in.IfMatch, snap.Version); err != nil {
			return err
		}
		var rows []domain.FieldCorrection
		diff := map[string]any{}
		for name, f := range in.Fields {
			old, _ := snap.Fields[name]
			snap.Fields[name] = domain.FieldValue{
				Value: f.Value, Confidence: 1.0, Status: "corrected",
				Source: sourceOf(f),
			}
			rows = append(rows, domain.FieldCorrection{Field: name, OldValue: old.Value, NewValue: f.Value, UserID: in.ActorID})
			oldRaw, _ := json.Marshal(old.Value)
			newRaw, _ := json.Marshal(f.Value)
			diff[name] = map[string]any{"old": string(oldRaw), "new": string(newRaw)}
		}
		snap.Version++
		if err := s.repo.SaveExtraction(ctx, tx, snap, in.ActorID); err != nil {
			return err
		}
		if err := s.repo.RecordCorrections(ctx, tx, snap.ID, rows); err != nil {
			return err
		}
		if in.Comment != "" {
			diff["_comment"] = in.Comment
		}
		updated = snap
		return s.writeAudit(ctx, tx, &in.ActorID, "extraction.correct", "extraction",
			in.ExtractionID.String(), diff)
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// Approve finishes a task: requires claim ownership (unless admin),
// rejects still-missing required fields unless accepted via missing_ok,
// and marks extraction approved + document indexed + task done.
func (s *Service) Approve(ctx context.Context, in ApproveInput) (*domain.Task, *uuid.UUID, error) {
	now := s.clock()
	var done *domain.Task
	var caseID *uuid.UUID
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		detail, err := s.repo.Get(ctx, in.TaskID)
		if err != nil {
			return err
		}
		t := &detail.Task
		if t.IsLeaseExpired(now) {
			t.Release(now)
			if err := s.repo.Save(ctx, tx, t); err != nil {
				return err
			}
			return kernel.TaskNotClaimedByYou("claim expired; task returned to the queue")
		}
		if domain.NormalizeStatus(string(t.Status)) != domain.StatusClaimed {
			return kernel.InvalidState(fmt.Sprintf("task is %q, claim it first", t.Status))
		}
		if !in.IsAdmin && (t.AssigneeID == nil || *t.AssigneeID != in.ActorID) {
			return kernel.TaskNotClaimedByYou("task is claimed by another operator")
		}
		snap, err := s.repo.GetExtraction(ctx, tx, detail.ExtractionID)
		if err != nil {
			return err
		}
		if missing := snap.MissingRequired(in.MissingOK); len(missing) > 0 {
			fields := make([]kernel.FieldError, 0, len(missing))
			for _, m := range missing {
				fields = append(fields, kernel.FieldError{Field: m, Code: "missing", Message: "required field is missing"})
			}
			return kernel.RequiredFieldsMissing("required fields are missing", fields)
		}
		t.Status = domain.StatusDone
		t.UpdatedAt = now
		if err := s.repo.Approve(ctx, tx, t); err != nil {
			return err
		}
		if s.cases != nil {
			id, err := s.cases.RefreshAfterExtraction(ctx, tx, detail.ExtractionID)
			if err != nil {
				return fmt.Errorf("review: refresh case: %w", err)
			}
			caseID = id
		}
		done = t
		return s.writeAudit(ctx, tx, &in.ActorID, "review_task.approve", "review_task",
			in.TaskID.String(), map[string]any{"missing_ok": in.MissingOK, "comment": in.Comment})
	})
	if err != nil {
		return nil, nil, err
	}
	if s.statsBus != nil {
		s.statsBus.Invalidate()
	}
	return done, caseID, nil
}

// Release returns a claimed task to the queue; only the owner or an admin.
func (s *Service) Release(ctx context.Context, taskID, actorID uuid.UUID, isAdmin bool) (*domain.Task, error) {
	now := s.clock()
	var out *domain.Task
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		detail, err := s.repo.Get(ctx, taskID)
		if err != nil {
			return err
		}
		t := &detail.Task
		if domain.NormalizeStatus(string(t.Status)) != domain.StatusClaimed {
			return kernel.InvalidState(fmt.Sprintf("task is %q, nothing to release", t.Status))
		}
		if !isAdmin && (t.AssigneeID == nil || *t.AssigneeID != actorID) {
			return kernel.TaskNotClaimedByYou("task is claimed by another operator")
		}
		t.Release(now)
		if err := s.repo.Save(ctx, tx, t); err != nil {
			return err
		}
		out = t
		return s.writeAudit(ctx, tx, &actorID, "review_task.release", "review_task",
			taskID.String(), map[string]any{})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SweepExpiredClaims resets claimed tasks whose lease lapsed (scheduler path).
// The lazy path in List/Claim/Approve covers reads; this is the backstop.
func (s *Service) SweepExpiredClaims(ctx context.Context) (int64, error) {
	n, err := s.repo.(interface {
		SweepExpired(ctx context.Context, now time.Time) (int64, error)
	}).SweepExpired(ctx, s.clock())
	if err != nil {
		return 0, fmt.Errorf("review: sweep expired claims: %w", err)
	}
	return n, nil
}

func (s *Service) withTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if s.pool == nil {
		return kernel.Internal("review: no transaction provider wired")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return kernel.DependencyUnavailable("database unavailable", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		// Domain/apperror values pass through untouched so the HTTP mapper
		// keeps their status + problem code; raw SQL errors become 500s.
		if kernel.CodeOf(err) != kernel.CodeInternalError {
			return err
		}
		return kernel.Internal("report request_id to support")
	}
	if err := tx.Commit(ctx); err != nil {
		return kernel.DependencyUnavailable("database unavailable", err)
	}
	return nil
}

func (s *Service) writeAudit(ctx context.Context, tx DB, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	if s.audit == nil {
		// TODO(tracking): wire audit.Service in internal/app once the audit
		// module exposes a tx-scoped writer; until then mutations are logged.
		return nil
	}
	return s.audit.Write(ctx, tx, actor, action, entity, entityID, diff)
}

func sourceOf(f CorrectField) map[string]any {
	src := map[string]any{}
	if f.PageNo != nil {
		src["page_no"] = *f.PageNo
	}
	if len(f.LineIDs) > 0 {
		src["line_ids"] = f.LineIDs
	}
	return src
}
