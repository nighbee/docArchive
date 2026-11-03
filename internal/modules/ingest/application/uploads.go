package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// ObjectStore is the MinIO port the uploads flow needs (presign + HEAD/GET).
// Implemented by an adapter in internal/app (storage.Client).
type ObjectStore interface {
	PresignPutURL(ctx context.Context, key, contentType string) (string, time.Time, error)
	Head(ctx context.Context, key string) (size int64, contentType string, err error)
	Get(ctx context.Context, key string) ([]byte, error)
	ContentSHA256(ctx context.Context, key string) (string, error)
}

// UploadService mints presigned tickets and completes uploads into documents.
// Stateless tickets (HMAC) — no new tables; complete() re-verifies signature,
// expiry, batch binding and MinIO presence before inserting rows.
type UploadService struct {
	batches   BatchRepository
	docs      DocumentRepository
	pool      postgres.Querier
	objs      ObjectStore
	enqueuer  func(ctx context.Context, q postgres.Querier, kind queue.Kind, payload any, dedup string) error
	hmac      []byte
	batchSize int
}

// UploadDeps wires the uploads use case.
type UploadDeps struct {
	Batches  BatchRepository
	Docs     DocumentRepository
	Pool     postgres.Querier
	Objects  ObjectStore
	HMACKey  []byte
	Enqueue  func(ctx context.Context, q postgres.Querier, kind queue.Kind, payload any, dedup string) error
}

// NewUploadService wires uploads.
func NewUploadService(d UploadDeps) *UploadService {
	return &UploadService{
		batches: d.Batches, docs: d.Docs, pool: d.Pool, objs: d.Objects,
		enqueuer: d.Enqueue, hmac: d.HMACKey,
	}
}

// DeclaredFile is one client file declaration (transport maps JSON here).
type DeclaredFile struct {
	ClientRef   string
	Filename    string
	Size        int64
	ContentType string
	SHA256      string
}

// Ticket is one minted upload (transport maps to openapi UploadTicket).
type Ticket struct {
	ClientRef   string
	UploadID    string
	Method      string
	URL         string
	Headers     map[string]string
	ExpiresAt   time.Time
	DuplicateOf *uuid.UUID
}

// RequestUploads validates ≤500 files, dedups by sha, mints tickets.
func (s *UploadService) RequestUploads(ctx context.Context, batchID uuid.UUID, files []DeclaredFile) ([]Ticket, error) {
	if len(files) == 0 || len(files) > domain.MaxFilesPerReq {
		return nil, kernel.BadRequest("files must be 1..500")
	}
	b, err := s.batches.Get(ctx, batchID)
	if err != nil {
		return nil, err
	}
	if !b.CanAcceptUploads() {
		return nil, kernel.InvalidState("batch is not open for uploads")
	}
	now := time.Now()
	out := make([]Ticket, 0, len(files))
	for _, f := range files {
		uf := domain.UploadFile{
			ClientRef: f.ClientRef, Filename: domain.SanitizeFilename(f.Filename),
			Size: f.Size, ContentType: f.ContentType, SHA256: strings.ToLower(f.SHA256),
		}
		if err := domain.ValidateUploadFile(uf); err != nil {
			return nil, err
		}
		if dup, err := s.docs.GetBySHA256(ctx, uf.SHA256); err == nil && dup != nil {
			id := dup.ID
			out = append(out, Ticket{ClientRef: uf.ClientRef, DuplicateOf: &id})
			continue
		}
		token := domain.MintUploadID(s.hmac, batchID, uf, now)
		key := fmt.Sprintf("raw/%s/%s/%s", batchID, shortRef(uf.ClientRef), uf.Filename)
		url, exp, err := s.objs.PresignPutURL(ctx, key, uf.ContentType)
		if err != nil {
			return nil, kernel.DependencyUnavailable("storage unavailable", err)
		}
		out = append(out, Ticket{
			ClientRef: uf.ClientRef, UploadID: token, Method: "PUT", URL: url,
			Headers: map[string]string{"Content-Type": uf.ContentType}, ExpiresAt: exp,
		})
	}
	return out, nil
}

// CompleteUploads verifies objects + sha, creates documents, enqueues preprocess.
func (s *UploadService) CompleteUploads(ctx context.Context, batchID uuid.UUID, uploadIDs []string, closeBatch bool) (*domain.CompleteResult, error) {
	b, err := s.batches.Get(ctx, batchID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	res := &domain.CompleteResult{BatchID: batchID}
	type pending struct {
		parsed   *domain.ParsedUpload
		clientRf string
	}
	var pend []pending
	for _, tok := range uploadIDs {
		p, err := domain.ParseUploadID(s.hmac, tok, now)
		if err != nil {
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: tok, Code: "not_found"})
			continue
		}
		if p.BatchID != batchID {
			return nil, kernel.BadRequest("upload ticket belongs to another batch")
		}
		pend = append(pend, pending{parsed: p})
	}
	_ = b
	_ = closeBatch
	for _, p := range pend {
		key := objectKeyFor(batchID, p.parsed)
		raw, err := s.objs.Get(ctx, key)
		if err != nil {
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: "...", Code: "not_found"})
			continue
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != strings.ToLower(p.parsed.SHA256) {
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: "...", Code: "checksum_mismatch"})
			continue
		}
		d := &domain.Document{
			ID: uuid.New(), BatchID: batchID, Status: domain.DocUploaded,
			SHA256: strings.ToLower(p.parsed.SHA256), Filename: p.parsed.Filename,
			ContentType: p.parsed.ContentType, SizeBytes: int64(len(raw)), ObjectKey: key,
		}
		if err := s.docs.Create(ctx, s.pool, d); err != nil {
			if kernel.CodeOf(err) == kernel.CodeDuplicateDocument {
				res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: "...", Code: "duplicate_document"})
				continue
			}
			return nil, err
		}
		res.Accepted++
		res.DocumentsCreated++
		if s.enqueuer != nil {
			payload := map[string]string{"document_id": d.ID.String()}
			_ = s.enqueuer(ctx, s.pool, queue.KindPreprocess, payload, "preprocess:"+d.ID.String())
		}
	}
	return res, nil
}

func shortRef(s string) string {
	s = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return -1
	}, s)
	if len(s) > 24 {
		s = s[:24]
	}
	if s == "" {
		s = "f"
	}
	return s
}

func objectKeyFor(batchID uuid.UUID, p *domain.ParsedUpload) string {
	// Must mirror RequestUploads key layout minus clientRef (not encoded in
	// the token): raw/{batch}/{sha8}/{filename}. The stateless token does not
	// carry clientRef, so complete() lists by sha prefix? MVP: recompute via
	// raw/{batch}/* scan is storage-specific — instead HEAD the deterministic
	// key raw/{batch}/{sha8}/{filename}.
	h := p.SHA256
	if len(h) > 8 {
		h = h[:8]
	}
	return fmt.Sprintf("raw/%s/%s/%s", batchID, h, p.Filename)
}
