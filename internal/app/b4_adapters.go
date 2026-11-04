package app

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ingestjobs "docarchive/internal/modules/ingest/transport/jobs"
	ocrapp "docarchive/internal/modules/ocr/application"
	registryapp "docarchive/internal/modules/registry/application"
	registryinfra "docarchive/internal/modules/registry/infrastructure"
	reviewapp "docarchive/internal/modules/review/application"
	extractiondomain "docarchive/internal/modules/extraction/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
	"docarchive/internal/platform/storage"
)

// registryAudit adapts the audit service Write to the registry Auditor port.
// Registry passes its module-local DB (always a pgx.Tx at runtime); audit
// takes pgx.Tx directly.
type registryAudit struct {
	write func(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error
}

// Write implements registryapp.Auditor.
func (a registryAudit) Write(ctx context.Context, tx registryapp.DB, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	gx, ok := tx.(pgx.Tx)
	if !ok {
		// pgx.Tx is a struct (not pointer) — a *pgx.Tx never occurs;
		// anything else is a wiring bug.
		return context.DeadlineExceeded
	}
	return a.write(ctx, gx, actor, action, entity, entityID, diff)
}

// reviewAudit adapts the audit service Write to the review Auditor port.
type reviewAudit struct {
	write func(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error
}

// Write implements reviewapp.Auditor.
func (a reviewAudit) Write(ctx context.Context, tx reviewapp.DB, actor *uuid.UUID, action, entity, entityID string, diff map[string]any) error {
	gx, ok := tx.(pgx.Tx)
	if !ok {
		return context.DeadlineExceeded
	}
	return a.write(ctx, gx, actor, action, entity, entityID, diff)
}

var (
	_ registryapp.Auditor = registryAudit{}
	_ reviewapp.Auditor   = reviewAudit{}
)

// pgxBeginner adapts *pgxpool.Pool to the modules' TxBeginner port.
type pgxBeginner struct {
	pool *pgxpool.Pool
}

// Begin implements application.TxBeginner.
func (b pgxBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	return b.pool.Begin(ctx)
}

// exportEnqueuer submits export jobs through the platform queue.
type exportEnqueuer struct {
	pool  *pgxpool.Pool
	queue *queue.Queue
}

// EnqueueExport implements application.Enqueuer.
func (e exportEnqueuer) EnqueueExport(ctx context.Context, tx postgres.Querier, exportID uuid.UUID) error {
	payload := map[string]string{"export_id": exportID.String()}
	return queue.Enqueue(ctx, tx, queue.KindExport, payload, "export:"+exportID.String())
}

// objectStore adapts the platform S3 client to the registry ObjectStore port.
type objectStore struct {
	client *storage.Client
}

// Put implements application.ObjectStore.
func (s objectStore) Put(ctx context.Context, key string, body []byte, contentType string) error {
	return s.client.Put(ctx, key, contentType, body)
}

// PresignedGet implements application.ObjectStore.
func (s objectStore) PresignedGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.client.PresignGetString(ctx, key, ttl)
}

var (
	_ registryapp.Enqueuer    = exportEnqueuer{}
	_ registryapp.ObjectStore = objectStore{}
	_ ocrapp.ObjectStore      = ocrObjectStore{}
	_ ingestjobs.CaseUpserter = registryCaseUpserter{}
)

// registryCaseUpserter adapts the registry CaseRepository to the ingest
// registry-import job port (field names differ; mapping lives here).
type registryCaseUpserter struct {
	repo *registryinfra.CaseRepository
}

// UpsertRegistryRow implements ingestjobs.CaseUpserter.
func (a registryCaseUpserter) UpsertRegistryRow(ctx context.Context, q postgres.Querier, row ingestjobs.RegistryRow) error {
	return a.repo.UpsertRegistryRow(ctx, q, row.CaseNumber, row.Applicant, row.ApplicantBIN, row.FiledAt, row.Counterparty)
}

// ocrObjectStore adapts the platform S3 client to the OCR ObjectStore port
// (Get for originals, Put for page images + ocr/*.json artifacts).
type ocrObjectStore struct {
	client *storage.Client
}

// Get implements ocrapp.ObjectStore.
func (s ocrObjectStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.client.Get(ctx, key)
}

// Put implements ocrapp.ObjectStore.
func (s ocrObjectStore) Put(ctx context.Context, key, contentType string, body []byte) error {
	return s.client.Put(ctx, key, contentType, body)
}

// ocrObjectStoreAsGet exposes the Get-only surface for the registry-import
// job handler (which only downloads the staged xlsx).
func ocrObjectStoreAsGet(client *storage.Client) ingestjobs.ObjectStore {
	return ocrObjectStore{client: client}
}

// linkCaseAdapter implements extraction CaseLinker via the registry case
// repository: exact case_number -> applicant BIN + contract_no -> pg_trgm
// fuzzy -> create; then denormalize columns + attach document.
// It also serves queue.KindLinkCase jobs: reload the latest extraction
// fields and link them (recovery path when extract completed without linking).
type linkCaseAdapter struct{}

// LinkCase implements extraction/application.CaseLinker by delegating to the
// registry LinkService (match order lives there, single implementation).
func (a linkCaseAdapter) LinkCase(ctx context.Context, q postgres.Querier, docID uuid.UUID, fields map[string]extractiondomain.FieldValue) (uuid.UUID, bool, error) {
	linker := registryapp.NewLinkService(registryinfra.NewCaseRepository(q))
	adapted := make(map[string]registryapp.FieldValue, len(fields))
	for k, v := range fields {
		adapted[k] = registryapp.FieldValue{Value: v.Value, Confidence: v.Confidence}
	}
	caseID, _, err := linker.Link(ctx, q, docID, adapted)
	if err != nil {
		return uuid.Nil, false, err
	}
	return caseID, true, nil
}

var errBadLinkPayload = errBadPayload("invalid link_case payload")

func errBadPayload(msg string) error { return &linkPayloadError{msg: msg} }

type linkPayloadError struct{ msg string }

func (e *linkPayloadError) Error() string { return e.msg }

// Handle runs one link_case job: load the latest extraction fields from the
// DB and link them. Jobs for documents without any extraction complete as
// no-ops (nothing to link yet).
func (a linkCaseAdapter) Handle(ctx context.Context, job queue.Job) (queue.Commit, error) {
	var p registryapp.JobPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil, errBadLinkPayload
	}
	docID, err := uuid.Parse(p.DocumentID)
	if err != nil {
		return nil, errBadLinkPayload
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		var fieldsRaw []byte
		err := tx.QueryRow(ctx, `SELECT fields FROM extractions WHERE document_id = $1 ORDER BY created_at DESC LIMIT 1`, docID).Scan(&fieldsRaw)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return queue.Complete(ctx, tx, job.ID)
			}
			return err
		}
		var decoded map[string]struct {
			Value      any     `json:"value"`
			Confidence float64 `json:"confidence"`
		}
		if err := json.Unmarshal(fieldsRaw, &decoded); err != nil {
			return err
		}
		fields := make(map[string]registryapp.FieldValue, len(decoded))
		for k, v := range decoded {
			fields[k] = registryapp.FieldValue{Value: v.Value, Confidence: v.Confidence}
		}
		linker := registryapp.NewLinkService(registryinfra.NewCaseRepository(tx))
		if _, _, err := linker.Link(ctx, tx, docID, fields); err != nil {
			return err
		}
		return queue.Complete(ctx, tx, job.ID)
	}, nil
}
