// Package application tests LinkService match-order with a fake CaseStore.
package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
)

type fakeLinkCaseStore struct {
	byNumber   map[string]uuid.UUID
	byBIN      map[string]uuid.UUID
	byFuzzy    map[string]uuid.UUID
	created    []CaseRow
	updated    map[uuid.UUID]CaseRow
	attached   [][2]uuid.UUID // (doc, case)
	indexed    []uuid.UUID
	numberErr  error
	binErr     error
	fuzzyErr   error
	createErr  error
	updateErr  error
	attachErr  error
	indexedErr error
	calls      []string
}

func (f *fakeLinkCaseStore) ByCaseNumber(_ context.Context, _ postgres.Querier, n string) (uuid.UUID, bool, error) {
	f.calls = append(f.calls, "ByCaseNumber")
	if f.numberErr != nil {
		return uuid.Nil, false, f.numberErr
	}
	id, ok := f.byNumber[n]
	return id, ok, nil
}

func (f *fakeLinkCaseStore) ByBINContract(_ context.Context, _ postgres.Querier, bin, contract string) (uuid.UUID, bool, error) {
	f.calls = append(f.calls, "ByBINContract")
	if f.binErr != nil {
		return uuid.Nil, false, f.binErr
	}
	id, ok := f.byBIN[bin+"\x00"+contract]
	return id, ok, nil
}

func (f *fakeLinkCaseStore) ByFuzzyName(_ context.Context, _ postgres.Querier, name string, _ float64) (uuid.UUID, bool, error) {
	f.calls = append(f.calls, "ByFuzzyName")
	if f.fuzzyErr != nil {
		return uuid.Nil, false, f.fuzzyErr
	}
	id, ok := f.byFuzzy[name]
	return id, ok, nil
}

func (f *fakeLinkCaseStore) Create(_ context.Context, _ postgres.Querier, row CaseRow) (uuid.UUID, error) {
	f.calls = append(f.calls, "Create")
	if f.createErr != nil {
		return uuid.Nil, f.createErr
	}
	id := uuid.New()
	f.created = append(f.created, row)
	return id, nil
}

func (f *fakeLinkCaseStore) UpdateDenormalized(_ context.Context, _ postgres.Querier, caseID uuid.UUID, row CaseRow) error {
	f.calls = append(f.calls, "UpdateDenormalized")
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.updated == nil {
		f.updated = map[uuid.UUID]CaseRow{}
	}
	f.updated[caseID] = row
	return nil
}

func (f *fakeLinkCaseStore) AttachDocument(_ context.Context, _ postgres.Querier, docID, caseID uuid.UUID) error {
	f.calls = append(f.calls, "AttachDocument")
	if f.attachErr != nil {
		return f.attachErr
	}
	f.attached = append(f.attached, [2]uuid.UUID{docID, caseID})
	return nil
}

func (f *fakeLinkCaseStore) SetDocumentIndexed(_ context.Context, _ postgres.Querier, docID uuid.UUID) error {
	f.calls = append(f.calls, "SetDocumentIndexed")
	if f.indexedErr != nil {
		return f.indexedErr
	}
	f.indexed = append(f.indexed, docID)
	return nil
}

func linkFields(pairs ...any) map[string]FieldValue {
	out := map[string]FieldValue{}
	for i := 0; i+1 < len(pairs); i += 2 {
		k, _ := pairs[i].(string)
		out[k] = FieldValue{Value: pairs[i+1]}
	}
	return out
}

func countCall(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

func TestLinkExactMatchFirst(t *testing.T) {
	ctx := context.Background()
	caseID := uuid.New()
	docID := uuid.New()
	store := &fakeLinkCaseStore{
		byNumber: map[string]uuid.UUID{"A-1": caseID},
		byBIN:    map[string]uuid.UUID{"123456789012\x00CNT-9": uuid.New()},
		byFuzzy:  map[string]uuid.UUID{"ТОО Ромашка": uuid.New()},
	}
	svc := NewLinkService(store)
	gotID, kind, err := svc.Link(ctx, nil, docID, linkFields(
		"case_number", "A-1",
		"applicant", map[string]any{"name": "ТОО Ромашка", "bin": "123456789012"},
		"contract_no", "CNT-9",
	))
	if err != nil {
		t.Fatalf("Link: %v", err)
	}
	if gotID != caseID || kind != domain.MatchCaseNumber {
		t.Fatalf("want exact match %v/%q, got %v/%q", caseID, domain.MatchCaseNumber, gotID, kind)
	}
	if countCall(store.calls, "ByBINContract") != 0 || countCall(store.calls, "ByFuzzyName") != 0 {
		t.Fatalf("exact hit must short-circuit, calls=%v", store.calls)
	}
	if countCall(store.calls, "AttachDocument") != 1 || countCall(store.calls, "SetDocumentIndexed") != 1 {
		t.Fatalf("attach+index must run, calls=%v", store.calls)
	}
}

func TestLinkBINContractFallback(t *testing.T) {
	ctx := context.Background()
	caseID := uuid.New()
	docID := uuid.New()
	store := &fakeLinkCaseStore{
		byBIN:   map[string]uuid.UUID{"123456789012\x00CNT-7": caseID},
		byFuzzy: map[string]uuid.UUID{"ТОО Ромашка": uuid.New()},
	}
	svc := NewLinkService(store)
	gotID, kind, err := svc.Link(ctx, nil, docID, linkFields(
		"applicant", map[string]any{"name": "ТОО Ромашка", "bin": "123456789012"},
		"contract_no", "CNT-7",
	))
	if err != nil {
		t.Fatalf("Link: %v", err)
	}
	if gotID != caseID || kind != domain.MatchBinContract {
		t.Fatalf("want bin_contract %v/%q, got %v/%q", caseID, domain.MatchBinContract, gotID, kind)
	}
	if countCall(store.calls, "ByFuzzyName") != 0 {
		t.Fatalf("bin hit must skip fuzzy, calls=%v", store.calls)
	}
}

func TestLinkFuzzyThenCreate(t *testing.T) {
	ctx := context.Background()
	t.Run("fuzzy hit marks low confidence", func(t *testing.T) {
		caseID := uuid.New()
		docID := uuid.New()
		store := &fakeLinkCaseStore{byFuzzy: map[string]uuid.UUID{"ТОО Поле": caseID}}
		svc := NewLinkService(store)
		gotID, kind, err := svc.Link(ctx, nil, docID, linkFields("applicant", "ТОО Поле"))
		if err != nil {
			t.Fatalf("Link: %v", err)
		}
		if gotID != caseID || kind != domain.MatchFuzzy {
			t.Fatalf("want fuzzy %v/%q, got %v/%q", caseID, domain.MatchFuzzy, gotID, kind)
		}
		row, ok := store.updated[caseID]
		if !ok {
			t.Fatal("fuzzy hit must update denormalized row")
		}
		if !row.LowConfidence {
			t.Fatal("fuzzy match must set LowConfidence")
		}
	})
	t.Run("nothing found creates", func(t *testing.T) {
		docID := uuid.New()
		store := &fakeLinkCaseStore{}
		svc := NewLinkService(store)
		gotID, kind, err := svc.Link(ctx, nil, docID, linkFields("applicant", "Новый Клиент"))
		if err != nil {
			t.Fatalf("Link: %v", err)
		}
		if gotID == uuid.Nil || kind != domain.MatchCreate {
			t.Fatalf("want create, got %v/%q", gotID, kind)
		}
		if len(store.created) != 1 {
			t.Fatalf("want 1 create, calls=%v", store.calls)
		}
		if len(store.attached) != 1 || store.attached[0][0] != docID || store.attached[0][1] != gotID {
			t.Fatalf("attach wrong: %+v", store.attached)
		}
	})
}

func TestLinkErrorPropagation(t *testing.T) {
	ctx := context.Background()
	docID := uuid.New()
	boom := errors.New("db down")
	tests := []struct {
		name   string
		store  *fakeLinkCaseStore
		fields map[string]FieldValue
	}{
		{name: "ByCaseNumber", store: &fakeLinkCaseStore{numberErr: boom}, fields: linkFields("case_number", "A-9")},
		{name: "ByBINContract", store: &fakeLinkCaseStore{binErr: boom}, fields: linkFields("applicant", map[string]any{"name": "N", "bin": "123456789012"}, "contract_no", "C-1")},
		{name: "ByFuzzyName", store: &fakeLinkCaseStore{fuzzyErr: boom}, fields: linkFields("applicant", "Кто-то")},
		{name: "Create", store: &fakeLinkCaseStore{createErr: boom}, fields: linkFields("applicant", "Совсем новый")},
		{name: "AttachDocument", store: &fakeLinkCaseStore{}, fields: nil},
	}
	tests[4].store.attachErr = boom
	tests[4].fields = linkFields("case_number", "A-1")
	tests[4].store.byNumber = map[string]uuid.UUID{"A-1": uuid.New()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewLinkService(tt.store)
			if _, _, err := svc.Link(ctx, nil, docID, tt.fields); !errors.Is(err, boom) {
				t.Fatalf("want %v, got %v", boom, err)
			}
		})
	}
}
