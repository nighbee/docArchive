package infrastructure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/audit/application"
	"docarchive/internal/modules/audit/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.Store = (*AuditRepository)(nil)

// AuditRepository is the pgx adapter. audit_log is append-only (trigger +
// REVOKE in migrations); there is deliberately no update/delete method.
type AuditRepository struct {
	db postgres.Querier
}

func NewAuditRepository(db postgres.Querier) *AuditRepository {
	return &AuditRepository{db: db}
}

// Append writes one entry using tx so it commits with the mutation.
func (r *AuditRepository) Append(ctx context.Context, tx postgres.Querier, e domain.Entry) error {
	diff, err := json.Marshal(e.Diff)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_log (actor_id, action, entity, entity_id, diff, request_id)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		e.ActorID, e.Action, e.Entity, nullIfEmpty(e.EntityID), diff, nullIfEmpty(e.IP))
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// List filters with keyset pagination over (at, id).
func (r *AuditRepository) List(ctx context.Context, f domain.Filter) ([]domain.Entry, string, error) {
	limit := kernel.ClampLimit(f.Limit)
	args := []any{}
	where := []string{"1=1"}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.ActorID != nil {
		add("actor_id = $%d", *f.ActorID)
	}
	if f.Action != "" {
		add("action = $%d", f.Action)
	}
	if f.Entity != "" {
		add("entity = $%d", f.Entity)
	}
	if f.EntityID != "" {
		add("entity_id = $%d", f.EntityID)
	}
	if f.From != nil {
		add("audit_log.at >= $%d", *f.From)
	}
	if f.To != nil {
		add("audit_log.at <= $%d", *f.To)
	}
	if f.Cursor.ID != 0 {
		args = append(args, f.Cursor.At, f.Cursor.ID)
		where = append(where, fmt.Sprintf("(audit_log.at, audit_log.id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	args = append(args, limit+1)
	q := fmt.Sprintf(`
		SELECT audit_log.id, audit_log.at, audit_log.actor_id, COALESCE(users.login, ''),
		       audit_log.action, audit_log.entity, COALESCE(audit_log.entity_id, ''),
		       COALESCE(audit_log.diff, '{}'), COALESCE(audit_log.request_id, '')
		FROM audit_log LEFT JOIN users ON users.id = audit_log.actor_id
		WHERE %s ORDER BY audit_log.at DESC, audit_log.id DESC LIMIT $%d`,
		strings.Join(where, " AND "), len(args))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []domain.Entry
	for rows.Next() {
		var e domain.Entry
		var actorID *uuid.UUID
		var diffRaw []byte
		if err := rows.Scan(&e.ID, &e.At, &actorID, &e.ActorLogin, &e.Action,
			&e.Entity, &e.EntityID, &diffRaw, &e.IP); err != nil {
			return nil, "", err
		}
		e.ActorID = actorID
		if len(diffRaw) > 0 {
			var diff map[string]any
			if err := json.Unmarshal(diffRaw, &diff); err == nil {
				e.Diff = diff
			}
		}
		if err := rows.Err(); err != nil {
			return nil, "", err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	_ = pgx.ErrNoRows
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		next = encodeCursor(last.At, last.ID)
	}
	return out, next, nil
}

func encodeCursor(at time.Time, id int64) string {
	body, _ := json.Marshal(map[string]any{"at": at.UTC().Format(time.RFC3339Nano), "id": id})
	return base64.RawURLEncoding.EncodeToString(body)
}

// DecodeCursor parses the list cursor for transport use.
func DecodeCursor(cursor string) (domain.DecodedCursor, error) {
	if cursor == "" {
		return domain.DecodedCursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return domain.DecodedCursor{}, kernel.BadRequest("malformed cursor")
	}
	var v struct {
		At string `json:"at"`
		ID int64  `json:"id"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.ID == 0 {
		return domain.DecodedCursor{}, kernel.BadRequest("malformed cursor")
	}
	at, err := time.Parse(time.RFC3339Nano, v.At)
	if err != nil {
		return domain.DecodedCursor{}, kernel.BadRequest("malformed cursor time")
	}
	return domain.DecodedCursor{At: at, ID: v.ID}, nil
}
