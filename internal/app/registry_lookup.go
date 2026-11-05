package app

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	extractionapp "docarchive/internal/modules/extraction/application"
	registrydomain "docarchive/internal/modules/registry/domain"
	registryinfra "docarchive/internal/modules/registry/infrastructure"
	"docarchive/internal/platform/postgres"
)

// registryLookupAdapter implements the extraction RegistryLookup port (WP-X
// X.3) via the registry CaseRepository: exact case_number first, then
// applicant BIN + contract_no (a BIN alone is ambiguous). A case the
// document is already attached to is skipped: its columns may have been
// filled from this very document's earlier extraction (reprocess), which
// would only confirm itself.
type registryLookupAdapter struct {
	db postgres.Querier
}

var _ extractionapp.RegistryLookup = registryLookupAdapter{}

// caseFinder is the subset of registryinfra.CaseRepository the adapter uses
// (narrowed for tests).
type caseFinder interface {
	ByCaseNumber(ctx context.Context, q postgres.Querier, caseNumber string) (uuid.UUID, bool, error)
	ByBINContract(ctx context.Context, q postgres.Querier, bin, contractNo string) (uuid.UUID, bool, error)
	Get(ctx context.Context, id uuid.UUID) (*registrydomain.Case, error)
}

// LookupRegistry implements extractionapp.RegistryLookup.
func (a registryLookupAdapter) LookupRegistry(ctx context.Context, docID uuid.UUID, key extractionapp.RegistryKey) (map[string]any, bool, error) {
	return lookupRegistry(ctx, registryinfra.NewCaseRepository(a.db), a.db, docID, key)
}

func lookupRegistry(ctx context.Context, repo caseFinder, q postgres.Querier, docID uuid.UUID, key extractionapp.RegistryKey) (map[string]any, bool, error) {
	var (
		id    uuid.UUID
		found bool
		err   error
	)
	if key.CaseNumber != "" {
		id, found, err = repo.ByCaseNumber(ctx, q, key.CaseNumber)
		if err != nil {
			return nil, false, err
		}
	}
	if !found && key.ApplicantBIN != "" && key.ContractNo != "" {
		id, found, err = repo.ByBINContract(ctx, q, key.ApplicantBIN, key.ContractNo)
		if err != nil {
			return nil, false, err
		}
	}
	if !found {
		return nil, false, nil
	}
	c, err := repo.Get(ctx, id)
	if err != nil {
		if errors.Is(err, kernel.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	for _, d := range c.Documents {
		if d.ID == docID {
			return nil, false, nil
		}
	}
	return caseValues(c), true, nil
}

// caseValues renders a registry case in extraction-schema shape; empty
// columns are omitted (nothing to compare).
func caseValues(c *registrydomain.Case) map[string]any {
	out := map[string]any{}
	put := func(k, v string) {
		if v != "" {
			out[k] = v
		}
	}
	put("case_number", c.CaseNumber)
	if org := orgValue(c.Applicant); org != nil {
		out["applicant"] = org
	}
	if org := orgValue(c.Counterparty); org != nil {
		out["counterparty"] = org
	}
	put("contract_no", c.Contract.Number)
	if c.Contract.Date != nil {
		put("contract_date", *c.Contract.Date)
	}
	put("circumstance", c.Circumstance)
	put("outcome", c.Outcome)
	if c.FiledAt != nil {
		put("filed_at", c.FiledAt.Format("2006-01-02"))
	}
	return out
}

func orgValue(o *registrydomain.Organization) map[string]any {
	if o == nil {
		return nil
	}
	m := map[string]any{}
	if o.Name != "" {
		m["name"] = o.Name
	}
	if o.BIN != nil && *o.BIN != "" {
		m["bin"] = *o.BIN
	}
	if len(m) == 0 {
		return nil
	}
	return m
}
