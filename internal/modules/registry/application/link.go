// Package application implements the registry use cases and declares the ports (interfaces) it needs from infrastructure.
package application

import (
	"context"

	"github.com/google/uuid"

	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
)

// FieldValue is the extraction field at the jobs seam (converted from the
// extraction module's type by the transport/jobs adapter so modules never
// import each other directly).
type FieldValue struct {
	Value      any
	Confidence float64
}

// CaseStore executes the match-order SQL + case upserts.
type CaseStore interface {
	ByCaseNumber(ctx context.Context, q postgres.Querier, caseNumber string) (uuid.UUID, bool, error)
	ByBINContract(ctx context.Context, q postgres.Querier, bin, contractNo string) (uuid.UUID, bool, error)
	ByFuzzyName(ctx context.Context, q postgres.Querier, name string, threshold float64) (uuid.UUID, bool, error)
	Create(ctx context.Context, q postgres.Querier, row CaseRow) (uuid.UUID, error)
	UpdateDenormalized(ctx context.Context, q postgres.Querier, caseID uuid.UUID, row CaseRow) error
	AttachDocument(ctx context.Context, q postgres.Querier, docID, caseID uuid.UUID) error
	SetDocumentIndexed(ctx context.Context, q postgres.Querier, docID uuid.UUID) error
}

// CaseRow carries denormalized case columns from extraction fields.
type CaseRow struct {
	CaseNumber      string
	ApplicantName   string
	ApplicantBIN    string
	Counterparty    string
	ContractNo      string
	ContractDate    string
	ContractSubject string
	Circumstance    string
	Outcome         string
	DecisionBasis   string
	FiledAt         string
	LowConfidence   bool
}

// LinkService attaches a document to a case following the match order:
// case_number exact → applicant.bin+contract_no → fuzzy name (>0.8) → create.
// Emits case.indexed via the queue payload event (log for now; SSE hub is B5).
type LinkService struct {
	cases CaseStore
}

// NewLinkService wires the link-case use case.
func NewLinkService(cases CaseStore) *LinkService { return &LinkService{cases: cases} }

// Link matches or creates a case, updates denormalized columns, attaches the
// document and advances it to indexed. Returns the case ID for logging.
func (s *LinkService) Link(ctx context.Context, q postgres.Querier, docID uuid.UUID, fields map[string]FieldValue) (uuid.UUID, domain.MatchKind, error) {
	row := toCaseRow(fields)
	var (
		caseID uuid.UUID
		kind   domain.MatchKind
		found  bool
		err    error
	)
	switch {
	case row.CaseNumber != "":
		if caseID, found, err = s.cases.ByCaseNumber(ctx, q, row.CaseNumber); err != nil {
			return uuid.Nil, "", err
		}
		kind = domain.MatchCaseNumber
	}
	if !found && row.ApplicantBIN != "" && row.ContractNo != "" {
		if caseID, found, err = s.cases.ByBINContract(ctx, q, row.ApplicantBIN, row.ContractNo); err != nil {
			return uuid.Nil, "", err
		}
		kind = domain.MatchBinContract
	}
	if !found && row.ApplicantName != "" {
		if caseID, found, err = s.cases.ByFuzzyName(ctx, q, row.ApplicantName, domain.FuzzyThreshold); err != nil {
			return uuid.Nil, "", err
		}
		kind = domain.MatchFuzzy
		row.LowConfidence = true
	}
	if !found {
		row.LowConfidence = row.LowConfidence || row.CaseNumber == ""
		if caseID, err = s.cases.Create(ctx, q, row); err != nil {
			return uuid.Nil, "", err
		}
		kind = domain.MatchCreate
	} else if err := s.cases.UpdateDenormalized(ctx, q, caseID, row); err != nil {
		return uuid.Nil, "", err
	}
	if err := s.cases.AttachDocument(ctx, q, docID, caseID); err != nil {
		return uuid.Nil, "", err
	}
	if err := s.cases.SetDocumentIndexed(ctx, q, docID); err != nil {
		return uuid.Nil, "", err
	}
	return caseID, kind, nil
}

func toCaseRow(fields map[string]FieldValue) CaseRow {
	asDomain := make(map[string]domain.FieldValue, len(fields))
	for k, v := range fields {
		asDomain[k] = domain.FieldValue{Value: v.Value, Confidence: v.Confidence}
	}
	name, bin := domain.ApplicantOf(asDomain)
	str := func(n string) string {
		if v, ok := fields[n]; ok {
			if s, ok := v.Value.(string); ok {
				return s
			}
		}
		return ""
	}
	return CaseRow{
		CaseNumber:      str("case_number"),
		ApplicantName:   name,
		ApplicantBIN:    bin,
		Counterparty:    counterpartyName(fields),
		ContractNo:      str("contract_no"),
		ContractDate:    str("contract_date"),
		ContractSubject: str("contract_subject"),
		Circumstance:    str("circumstance"),
		Outcome:         str("outcome"),
		DecisionBasis:   str("decision_basis"),
		FiledAt:         str("filed_at"),
	}
}

func counterpartyName(fields map[string]FieldValue) string {
	v, ok := fields["counterparty"]
	if !ok {
		return ""
	}
	switch t := v.Value.(type) {
	case string:
		return t
	case map[string]any:
		if n, ok := t["name"].(string); ok {
			return n
		}
	}
	return ""
}

// JobPayload is the link_case worker payload.
type JobPayload struct {
	DocumentID string `json:"document_id"`
	TraceID    string `json:"trace_id,omitempty"`
}
