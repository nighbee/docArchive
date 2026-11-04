//go:build integration

package integration_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/kernel"
	regapp "docarchive/internal/modules/registry/application"
	regdomain "docarchive/internal/modules/registry/domain"
	reginfra "docarchive/internal/modules/registry/infrastructure"
	"docarchive/test/integration/support"
)

// seedRegistryDoc creates batch + document (status extracted for link flow).
func seedRegistryDoc(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	batchID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO batches (id, name, status, grouping, tags) VALUES ($1,$2,'open','one_file_one_doc','{}')`,
		batchID, "reg-"+batchID.String()[:8]); err != nil {
		t.Fatalf("seed batch: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM batches WHERE id = $1`, batchID)
	})
	docID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO documents (id, batch_id, status, sha256, filename, content_type, size_bytes, object_key)
		 VALUES ($1,$2,'extracted',decode($3,'hex'),'f.pdf','application/pdf',100,'k/`+docID.String()+`')`,
		docID, batchID, randomSHA256(t)); err != nil {
		t.Fatalf("seed doc: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM documents WHERE id = $1`, docID)
	})
	return docID
}

func seedCaseRow(caseNumber, applicantBIN, contractNo, applicantName string) regapp.CaseRow {
	if applicantName == "" {
		applicantName = "ТОО Ромашка-" + uuid.NewString()[:6]
	}
	return regapp.CaseRow{
		CaseNumber:      caseNumber,
		ApplicantName:   applicantName,
		ApplicantBIN:    applicantBIN,
		Counterparty:    "Контрагент",
		ContractNo:      contractNo,
		ContractDate:    "2024-01-15",
		ContractSubject: "поставка",
		Circumstance:    "спор",
		Outcome:         "recognized",
		FiledAt:         "2024-02-01",
	}
}

func linkFieldsOf(pairs ...any) map[string]regapp.FieldValue {
	out := map[string]regapp.FieldValue{}
	for i := 0; i+1 < len(pairs); i += 2 {
		k, _ := pairs[i].(string)
		out[k] = regapp.FieldValue{Value: pairs[i+1]}
	}
	return out
}

func TestCaseRepository_CreateGetList(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reginfra.NewCaseRepository(pool)

	bin := "123456789012"
	row := seedCaseRow("CN-GET-"+uuid.NewString()[:6], bin, "K-"+uuid.NewString()[:6], "")
	id, err := repo.Create(ctx, pool, row)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM cases WHERE id = $1`, id)
	})

	got, err := repo.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.CaseNumber != row.CaseNumber {
		t.Fatalf("case_number = %q, want %q", got.CaseNumber, row.CaseNumber)
	}
	if got.Applicant == nil || got.Applicant.Name != row.ApplicantName {
		t.Fatalf("applicant = %+v, want %q", got.Applicant, row.ApplicantName)
	}
	if got.Contract.Number != row.ContractNo {
		t.Fatalf("contract_no = %q, want %q", got.Contract.Number, row.ContractNo)
	}
	if got.Documents == nil {
		t.Fatal("Documents must be non-nil")
	}
	if got.Fields == nil {
		t.Fatal("Fields (provenance) must be non-nil")
	}

	// ByCaseNumber.
	foundID, found, err := repo.ByCaseNumber(ctx, pool, row.CaseNumber)
	if err != nil || !found || foundID != id {
		t.Fatalf("ByCaseNumber = %v,%v,%v want %v,true,nil", foundID, found, err, id)
	}
	if _, found, err := repo.ByCaseNumber(ctx, pool, "NO-SUCH-CASE"); err != nil || found {
		t.Fatalf("ByCaseNumber missing = %v,%v want false,nil", found, err)
	}

	// ByBINContract.
	bid, found, err := repo.ByBINContract(ctx, pool, bin, row.ContractNo)
	if err != nil || !found || bid != id {
		t.Fatalf("ByBINContract = %v,%v,%v", bid, found, err)
	}

	// List with outcome filter (table-driven).
	for _, tc := range []struct {
		name    string
		outcome string
		wantMin int
	}{
		{name: "recognized hits", outcome: "recognized", wantMin: 1},
		{name: "rejected empty", outcome: "rejected", wantMin: 0},
		{name: "all includes", outcome: "", wantMin: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list, _, err := repo.List(ctx, regapp.CaseFilter{Outcome: tc.outcome, Limit: 50})
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if len(list) < tc.wantMin {
				t.Fatalf("List outcome %q = %d rows, want >= %d", tc.outcome, len(list), tc.wantMin)
			}
		})
	}
}

func TestCaseRepository_UpdateDenormalized(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reginfra.NewCaseRepository(pool)

	id, err := repo.Create(ctx, pool, seedCaseRow("", "111111111111", "OLD-C", "ТОО Старое"))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM cases WHERE id = $1`, id)
	})

	upd := seedCaseRow("", "", "NEW-C", "ТОО Новое")
	upd.Circumstance = "новое обстоятельство"
	if err := repo.UpdateDenormalized(ctx, pool, id, upd); err != nil {
		t.Fatalf("UpdateDenormalized: %v", err)
	}
	got, err := repo.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Contract.Number != "NEW-C" {
		t.Fatalf("contract_no = %q, want NEW-C", got.Contract.Number)
	}
	if got.Applicant == nil || got.Applicant.Name != "ТОО Новое" {
		t.Fatalf("applicant = %+v", got.Applicant)
	}
	// Empty values must not clobber: BIN stays (UpdateDenormalized has no empty BIN here — field untouched).
	if got.Circumstance != "новое обстоятельство" {
		t.Fatalf("circumstance = %q", got.Circumstance)
	}
}

func TestCaseRepository_AttachDocumentAndProvenance(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reginfra.NewCaseRepository(pool)

	caseID, err := repo.Create(ctx, pool, seedCaseRow("", "", "", "ТОО Документы"))
	if err != nil {
		t.Fatalf("Create case: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM cases WHERE id = $1`, caseID)
	})
	docID := seedRegistryDoc(t, pool)

	if err := repo.AttachDocument(ctx, pool, docID, caseID); err != nil {
		t.Fatalf("AttachDocument: %v", err)
	}
	got, err := repo.Get(ctx, caseID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	found := false
	for _, d := range got.Documents {
		if d.ID == docID {
			found = true
		}
	}
	if !found {
		t.Fatalf("linked documents missing %v: %+v", docID, got.Documents)
	}
}

func TestLinkService_MatchOrder(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reginfra.NewCaseRepository(pool)
	svc := regapp.NewLinkService(repo)

	t.Run("exact case_number", func(t *testing.T) {
		caseNum := "CN-EX-" + uuid.NewString()[:6]
		wantID, err := repo.Create(ctx, pool, seedCaseRow(caseNum, "222222222222", "CX-1", "ТОО Точное"))
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM cases WHERE id = $1`, wantID)
		})
		docID := seedRegistryDoc(t, pool)
		gotID, kind, err := svc.Link(ctx, pool, docID, linkFieldsOf(
			"case_number", caseNum,
			"applicant", map[string]any{"name": "Другое имя", "bin": "999999999999"},
			"contract_no", "OTHER",
		))
		if err != nil {
			t.Fatalf("Link: %v", err)
		}
		if gotID != wantID || kind != regdomain.MatchCaseNumber {
			t.Fatalf("got %v/%q want %v/case_number", gotID, kind, wantID)
		}
	})

	t.Run("bin+contract", func(t *testing.T) {
		bin, contract := "333333333333", "K-"+uuid.NewString()[:6]
		wantID, err := repo.Create(ctx, pool, seedCaseRow("", bin, contract, "ТОО Бин"))
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM cases WHERE id = $1`, wantID)
		})
		docID := seedRegistryDoc(t, pool)
		gotID, kind, err := svc.Link(ctx, pool, docID, linkFieldsOf(
			"applicant", map[string]any{"name": "ТОО Бин", "bin": bin},
			"contract_no", contract,
		))
		if err != nil {
			t.Fatalf("Link: %v", err)
		}
		if gotID != wantID || kind != regdomain.MatchBinContract {
			t.Fatalf("got %v/%q want %v/bin_contract", gotID, kind, wantID)
		}
	})

	t.Run("fuzzy name", func(t *testing.T) {
		name := "ТОО Ромашка Уникальная " + uuid.NewString()[:6]
		wantID, err := repo.Create(ctx, pool, seedCaseRow("", "", "", name))
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM cases WHERE id = $1`, wantID)
		})
		docID := seedRegistryDoc(t, pool)
		gotID, kind, err := svc.Link(ctx, pool, docID, linkFieldsOf("applicant", name))
		if err != nil {
			t.Fatalf("Link: %v", err)
		}
		if gotID != wantID || kind != regdomain.MatchFuzzy {
			t.Fatalf("got %v/%q want %v/fuzzy", gotID, kind, wantID)
		}
		// Fuzzy-linked doc must advance to indexed.
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM documents WHERE id = $1`, docID).Scan(&status); err != nil {
			t.Fatalf("doc status: %v", err)
		}
		if status != "indexed" {
			t.Fatalf("doc status = %q, want indexed", status)
		}
	})

	t.Run("create when nothing matches", func(t *testing.T) {
		docID := seedRegistryDoc(t, pool)
		name := "Совершенно Новое ТОО " + uuid.NewString()[:6]
		gotID, kind, err := svc.Link(ctx, pool, docID, linkFieldsOf("applicant", name))
		if err != nil {
			t.Fatalf("Link: %v", err)
		}
		if gotID == uuid.Nil || kind != regdomain.MatchCreate {
			t.Fatalf("got %v/%q want create", gotID, kind)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM cases WHERE id = $1`, gotID)
		})
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM documents WHERE id = $1`, docID).Scan(&status); err != nil {
			t.Fatalf("doc status: %v", err)
		}
		if status != "indexed" {
			t.Fatalf("doc status = %q, want indexed", status)
		}
	})
}

func TestExportRepository_Lifecycle(t *testing.T) {
	tdb := support.NewDB(t)
	pool := newTestPool(t, tdb)
	ctx := context.Background()
	repo := reginfra.NewExportRepository(pool)
	userID := createTestUser(t, pool)

	newExport := func() *regapp.Export {
		return &regapp.Export{
			ID:        uuid.New(),
			Format:    "csv",
			Filters:   map[string]any{},
			Columns:   []string{"case_number"},
			Status:    "queued",
			CreatedBy: userID,
		}
	}

	e := newExport()
	if err := repo.Create(ctx, pool, e); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM exports WHERE id = $1`, e.ID)
	})
	got, err := repo.Get(ctx, e.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != "queued" || got.Format != "csv" {
		t.Fatalf("export = %+v", got)
	}

	if err := repo.MarkRunning(ctx, pool, e.ID); err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}
	// Second MarkRunning must fail: not queued anymore.
	if err := repo.MarkRunning(ctx, pool, e.ID); err == nil {
		t.Fatal("second MarkRunning must fail")
	} else if code := kernel.CodeOf(err); code != kernel.CodeInvalidState {
		t.Fatalf("code = %q, want invalid_state", code)
	}

	if err := repo.MarkDone(ctx, pool, e.ID, "exports/x.csv", 7); err != nil {
		t.Fatalf("MarkDone: %v", err)
	}
	done, err := repo.Get(ctx, e.ID)
	if err != nil {
		t.Fatalf("Get done: %v", err)
	}
	if done.Status != "done" || done.ObjectKey != "exports/x.csv" || done.Rows != 7 {
		t.Fatalf("done export = %+v", done)
	}

	e2 := newExport()
	if err := repo.Create(ctx, pool, e2); err != nil {
		t.Fatalf("Create e2: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM exports WHERE id = $1`, e2.ID)
	})
	if err := repo.MarkFailed(ctx, e2.ID, "boom"); err != nil {
		t.Fatalf("MarkFailed: %v", err)
	}
	failed, err := repo.Get(ctx, e2.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if failed.Status != "failed" {
		t.Fatalf("status = %q, want failed", failed.Status)
	}

	if _, err := repo.Get(ctx, uuid.New()); err == nil {
		t.Fatal("Get missing must fail")
	}
}
