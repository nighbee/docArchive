package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	extractionapp "docarchive/internal/modules/extraction/application"
	registrydomain "docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
)

type fakeCaseFinder struct {
	byNumber map[string]uuid.UUID
	byBIN    map[string]uuid.UUID // bin+"|"+contract
	cases    map[uuid.UUID]*registrydomain.Case
	err      error
	calls    []string
}

func (f *fakeCaseFinder) ByCaseNumber(_ context.Context, _ postgres.Querier, n string) (uuid.UUID, bool, error) {
	f.calls = append(f.calls, "number:"+n)
	id, ok := f.byNumber[n]
	return id, ok, f.err
}

func (f *fakeCaseFinder) ByBINContract(_ context.Context, _ postgres.Querier, bin, contract string) (uuid.UUID, bool, error) {
	f.calls = append(f.calls, "bin:"+bin+"|"+contract)
	id, ok := f.byBIN[bin+"|"+contract]
	return id, ok, f.err
}

func (f *fakeCaseFinder) Get(_ context.Context, id uuid.UUID) (*registrydomain.Case, error) {
	c, ok := f.cases[id]
	if !ok {
		return nil, kernel.ErrNotFound
	}
	return c, nil
}

func TestLookupRegistry(t *testing.T) {
	caseID, otherID, docID := uuid.New(), uuid.New(), uuid.New()
	bin := "123456789013"
	date := "2021-01-15"
	filed := time.Date(2021, 3, 1, 0, 0, 0, 0, time.UTC)
	c := &registrydomain.Case{
		ID: caseID, CaseNumber: "1245/21", FiledAt: &filed,
		Applicant:    &registrydomain.Organization{Name: "ТОО «Пример»", BIN: &bin},
		Counterparty: &registrydomain.Organization{Name: "АО «КТЖ»"},
		Contract:     registrydomain.Contract{Number: "К-42", Date: &date},
		Outcome:      "recognized",
	}
	self := &registrydomain.Case{ID: otherID, CaseNumber: "7/22",
		Documents: []registrydomain.CaseDocument{{ID: docID}}}
	f := &fakeCaseFinder{
		byNumber: map[string]uuid.UUID{"1245/21": caseID, "7/22": otherID},
		byBIN:    map[string]uuid.UUID{bin + "|К-42": caseID},
		cases:    map[uuid.UUID]*registrydomain.Case{caseID: c, otherID: self},
	}
	want := map[string]any{
		"case_number":   "1245/21",
		"applicant":     map[string]any{"name": "ТОО «Пример»", "bin": bin},
		"counterparty":  map[string]any{"name": "АО «КТЖ»"},
		"contract_no":   "К-42",
		"contract_date": "2021-01-15",
		"outcome":       "recognized",
		"filed_at":      "2021-03-01",
	}
	ctx := context.Background()

	got, found, err := lookupRegistry(ctx, f, nil, docID, extractionapp.RegistryKey{CaseNumber: "1245/21"})
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Fatalf("by case number: %v %v %v", got, found, err)
	}
	got, found, err = lookupRegistry(ctx, f, nil, docID, extractionapp.RegistryKey{CaseNumber: "9/99", ApplicantBIN: bin, ContractNo: "К-42"})
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Fatalf("BIN+contract fallback: %v %v %v", got, found, err)
	}
	if _, found, _ := lookupRegistry(ctx, f, nil, docID, extractionapp.RegistryKey{ApplicantBIN: bin}); found {
		t.Fatal("BIN alone is ambiguous and must not match")
	}
	if _, found, _ := lookupRegistry(ctx, f, nil, docID, extractionapp.RegistryKey{CaseNumber: "7/22"}); found {
		t.Fatal("a case the document is already linked to must be skipped")
	}
	f.err = errors.New("db down")
	if _, _, err := lookupRegistry(ctx, f, nil, docID, extractionapp.RegistryKey{CaseNumber: "1245/21"}); err == nil {
		t.Fatal("repository errors must surface (the service treats them as advisory)")
	}
}

func TestCaseValuesOmitsEmpty(t *testing.T) {
	empty := ""
	got := caseValues(&registrydomain.Case{Applicant: &registrydomain.Organization{BIN: &empty}})
	if len(got) != 0 {
		t.Fatalf("empty case must render no values, got %v", got)
	}
}
