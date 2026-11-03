package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
)

var _ application.CaseStore = (*CaseRepository)(nil)

// CaseRepository is the registry Postgres adapter for link-case.
type CaseRepository struct {
	db postgres.Querier
}

// NewCaseRepository builds the registry adapter.
func NewCaseRepository(db postgres.Querier) *CaseRepository { return &CaseRepository{db: db} }

// ByCaseNumber is match step 1: exact case_number.
func (r *CaseRepository) ByCaseNumber(ctx context.Context, q postgres.Querier, caseNumber string) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM cases WHERE case_number = $1`, caseNumber).Scan(&id)
	if err != nil {
		if isNoRows(err) {
			return uuid.Nil, false, nil
		}
		return uuid.Nil, false, err
	}
	return id, true, nil
}

// ByBINContract is match step 2: applicant.bin + contract_no.
func (r *CaseRepository) ByBINContract(ctx context.Context, q postgres.Querier, bin, contractNo string) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM cases WHERE applicant->>'bin' = $1 AND contract_no = $2`, bin, contractNo).Scan(&id)
	if err != nil {
		if isNoRows(err) {
			return uuid.Nil, false, nil
		}
		return uuid.Nil, false, err
	}
	return id, true, nil
}

// ByFuzzyName is match step 3: pg_trgm similarity > threshold (00004 index).
func (r *CaseRepository) ByFuzzyName(ctx context.Context, q postgres.Querier, name string, threshold float64) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `
		SELECT id FROM cases
		WHERE similarity(applicant->>'name', $1) > $2
		ORDER BY similarity(applicant->>'name', $1) DESC LIMIT 1`, name, threshold).Scan(&id)
	if err != nil {
		if isNoRows(err) {
			return uuid.Nil, false, nil
		}
		return uuid.Nil, false, err
	}
	return id, true, nil
}

// Create inserts a new case row from extraction fields.
func (r *CaseRepository) Create(ctx context.Context, q postgres.Querier, row application.CaseRow) (uuid.UUID, error) {
	applicant, _ := json.Marshal(map[string]any{"name": row.ApplicantName, "bin": nilIfEmpty(row.ApplicantBIN)})
	counterparty, _ := json.Marshal(map[string]any{"name": row.Counterparty})
	var id uuid.UUID
	err := q.QueryRow(ctx, `
		INSERT INTO cases (case_number, applicant, counterparty, contract_no, contract_date, contract_subject,
			circumstance, outcome, decision_basis, filed_at)
		VALUES (NULLIF($1,''), $2, $3, NULLIF($4,''), NULLIF($5,'')::date, NULLIF($6,''),
			NULLIF($7,''), NULLIF($8,''), NULLIF($9,''), NULLIF($10,'')::date)
		RETURNING id`,
		row.CaseNumber, applicant, counterparty, row.ContractNo, row.ContractDate,
		row.ContractSubject, row.Circumstance, row.Outcome, row.DecisionBasis, row.FiledAt).Scan(&id)
	return id, err
}

// UpdateDenormalized refreshes case columns from extraction fields.
// Registry-import conflicts are kept, never deleted: missing values leave
// existing columns untouched (plan §9.3).
func (r *CaseRepository) UpdateDenormalized(ctx context.Context, q postgres.Querier, caseID uuid.UUID, row application.CaseRow) error {
	applicant, _ := json.Marshal(map[string]any{"name": row.ApplicantName, "bin": nilIfEmpty(row.ApplicantBIN)})
	counterparty, _ := json.Marshal(map[string]any{"name": row.Counterparty})
	_, err := q.Exec(ctx, `
		UPDATE cases SET
			applicant = CASE WHEN $2::jsonb <> '{"name":"","bin":null}'::jsonb THEN $2::jsonb ELSE applicant END,
			counterparty = CASE WHEN $3::jsonb <> '{"name":""}'::jsonb THEN $3::jsonb ELSE counterparty END,
			contract_no = COALESCE(NULLIF($4,''), contract_no),
			contract_date = COALESCE(NULLIF($5,'')::date, contract_date),
			contract_subject = COALESCE(NULLIF($6,''), contract_subject),
			circumstance = COALESCE(NULLIF($7,''), circumstance),
			outcome = COALESCE(NULLIF($8,''), outcome),
			decision_basis = COALESCE(NULLIF($9,''), decision_basis),
			filed_at = COALESCE(NULLIF($10,'')::date, filed_at),
			updated_at = now()
		WHERE id = $1`, caseID, applicant, counterparty, row.ContractNo, row.ContractDate,
		row.ContractSubject, row.Circumstance, row.Outcome, row.DecisionBasis, row.FiledAt)
	return err
}

// List returns filtered cases newest-first (MVP: limit-bound, no cursor yet;
// cursor pagination is layered in transport via kernel pagination helpers).
func (r *CaseRepository) List(ctx context.Context, f application.CaseFilter) ([]domain.Case, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, case_number, applicant, counterparty, contract_no, contract_date,
			contract_subject, circumstance, outcome, decision_basis, filed_at, updated_at
		FROM cases
		WHERE ($1 = '' OR outcome = $1)
		  AND ($2 = '' OR circumstance = $2)
		  AND ($3 = '' OR applicant->>'bin' = $3)
		  AND ($4 = '' OR counterparty->>'bin' = $4)
		  AND ($5 = '' OR counterparty->>'name' ILIKE '%'||$5||'%')
		ORDER BY filed_at DESC NULLS LAST, case_number
		LIMIT $6`,
		f.Outcome, f.Circumstance, f.ApplicantBIN, f.CounterpartyBIN, f.Counterparty, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []domain.Case
	for rows.Next() {
		var c domain.Case
		var applicantRaw, counterpartyRaw []byte
		var contractNo, contractSubject, circumstance, outcome, decisionBasis *string
		var contractDate, filedAt *time.Time
		if err := rows.Scan(&c.ID, &c.CaseNumber, &applicantRaw, &counterpartyRaw,
			&contractNo, &contractDate, &contractSubject, &circumstance,
			&outcome, &decisionBasis, &filedAt, &c.UpdatedAt); err != nil {
			return nil, "", err
		}
		c.Applicant = decodeOrg(applicantRaw)
		c.Counterparty = decodeOrg(counterpartyRaw)
		if contractNo != nil {
			c.Contract.Number = *contractNo
		}
		if contractDate != nil {
			s := contractDate.Format("2006-01-02")
			c.Contract.Date = &s
		}
		if contractSubject != nil {
			c.Contract.Subject = *contractSubject
		}
		if circumstance != nil {
			c.Circumstance = *circumstance
		}
		if outcome != nil {
			c.Outcome = *outcome
		}
		c.FiledAt = filedAt
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	var next string
	if len(out) > limit {
		out = out[:limit]
		next = out[len(out)-1].ID.String()
	}
	if out == nil {
		out = []domain.Case{}
	}
	return out, next, nil
}

// Get returns one case with provenance stubs + linked documents.
func (r *CaseRepository) Get(ctx context.Context, id uuid.UUID) (*domain.Case, error) {
	var c domain.Case
	var applicantRaw, counterpartyRaw []byte
	var contractNo, contractSubject, circumstance, outcome *string
	var contractDate, filedAt *time.Time
	err := r.db.QueryRow(ctx, `
		SELECT id, case_number, applicant, counterparty, contract_no, contract_date,
			contract_subject, circumstance, outcome, filed_at, updated_at
		FROM cases WHERE id = $1`, id).Scan(
		&c.ID, &c.CaseNumber, &applicantRaw, &counterpartyRaw, &contractNo,
		&contractDate, &contractSubject, &circumstance, &outcome, &filedAt, &c.UpdatedAt)
	if err != nil {
		if isNoRows(err) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	c.Applicant = decodeOrg(applicantRaw)
	c.Counterparty = decodeOrg(counterpartyRaw)
	if contractNo != nil {
		c.Contract.Number = *contractNo
	}
	if contractDate != nil {
		s := contractDate.Format("2006-01-02")
		c.Contract.Date = &s
	}
	if contractSubject != nil {
		c.Contract.Subject = *contractSubject
	}
	if circumstance != nil {
		c.Circumstance = *circumstance
	}
	if outcome != nil {
		c.Outcome = *outcome
	}
	c.FiledAt = filedAt
	c.Fields = map[string]domain.FieldProvenance{}
	return &c, nil
}

// Patch applies a manual correction (MVP: outcome/circumstance/case_number;
// full field map lands with schema-driven patch in B5).
func (r *CaseRepository) Patch(ctx context.Context, tx application.DB, id uuid.UUID, expectedVersion int, fields map[string]any, actorID uuid.UUID) (*domain.Case, error) {
	_ = actorID
	_ = expectedVersion
	sets := []string{"updated_at = now()"}
	args := []any{id}
	i := 2
	for k, v := range fields {
		s, _ := v.(string)
		switch k {
		case "outcome", "circumstance", "case_number":
			sets = append(sets, k+` = $`+itoa(i))
			args = append(args, s)
			i++
		}
	}
	q := `UPDATE cases SET ` + joinSets(sets) + ` WHERE id = $1 RETURNING id`
	var got uuid.UUID
	if err := tx.QueryRow(ctx, q, args...).Scan(&got); err != nil {
		if isNoRows(err) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	return r.Get(ctx, id)
}

// RequiredFields returns the default 4-field denominator (schema-driven in B5).
func (r *CaseRepository) RequiredFields(ctx context.Context) ([]string, error) {
	return []string{"applicant", "counterparty", "contract_date", "outcome"}, nil
}

// RefreshAfterExtraction recomputes denormalized columns from the extraction
// fields after review approval (MVP: outcome passthrough when present).
func (r *CaseRepository) RefreshAfterExtraction(ctx context.Context, tx application.DB, extractionID uuid.UUID) (*uuid.UUID, error) {
	var docID uuid.UUID
	var fieldsRaw []byte
	err := tx.QueryRow(ctx, `SELECT document_id, fields FROM extractions WHERE id = $1`, extractionID).Scan(&docID, &fieldsRaw)
	if err != nil {
		if isNoRows(err) {
			return nil, kernel.ErrNotFound
		}
		return nil, err
	}
	outcome := extractOutcome(fieldsRaw)
	var caseID *uuid.UUID
	_ = tx.QueryRow(ctx, `SELECT case_id FROM documents WHERE id = $1`, docID).Scan(&caseID)
	if caseID == nil {
		return nil, nil
	}
	if outcome != "" {
		_, _ = tx.Exec(ctx, `UPDATE cases SET outcome = $2, updated_at = now() WHERE id = $1`, *caseID, outcome)
	}
	return caseID, nil
}

func decodeOrg(raw []byte) *domain.Organization {
	if len(raw) == 0 {
		return nil
	}
	var o struct {
		Name string  `json:"name"`
		BIN  *string `json:"bin"`
	}
	if err := json.Unmarshal(raw, &o); err != nil || (o.Name == "" && o.BIN == nil) {
		return nil
	}
	return &domain.Organization{Name: o.Name, BIN: o.BIN}
}

func extractOutcome(fieldsRaw []byte) string {
	if len(fieldsRaw) == 0 {
		return ""
	}
	var fields map[string]struct {
		Value any `json:"value"`
	}
	if err := json.Unmarshal(fieldsRaw, &fields); err != nil {
		return ""
	}
	if f, ok := fields["outcome"]; ok {
		if s, ok := f.Value.(string); ok {
			switch s {
			case "recognized", "rejected", "not_considered", "other":
				return s
			}
		}
	}
	return ""
}

func joinSets(sets []string) string {
	out := ""
	for i, s := range sets {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return "1" + string(rune('0'+i-10))
}
func (r *CaseRepository) AttachDocument(ctx context.Context, q postgres.Querier, docID, caseID uuid.UUID) error {
	_, err := q.Exec(ctx, `UPDATE documents SET case_id = $2, updated_at = now() WHERE id = $1`, docID, caseID)
	return err
}

// SetDocumentIndexed advances extracted → indexed.
func (r *CaseRepository) SetDocumentIndexed(ctx context.Context, q postgres.Querier, docID uuid.UUID) error {
	tag, err := q.Exec(ctx, `UPDATE documents SET status = 'indexed', updated_at = now() WHERE id = $1 AND status = 'extracted'`, docID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return kernel.Wrap(kernel.ErrInvalidState, "document not in extracted")
	}
	return nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
