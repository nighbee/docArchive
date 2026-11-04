package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/domain"
	"docarchive/internal/platform/auditlog"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
)

// ObjectStore is the MinIO port the uploads flow needs (presign + HEAD/GET).
// Implemented by an adapter in internal/app (storage.Client).
type ObjectStore interface {
	PresignPutURL(ctx context.Context, key, contentType string) (string, time.Time, error)
	Put(ctx context.Context, key, filename, contentType string, body []byte) error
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

	auditPool postgres.Beginner
	audit     auditlog.WriteFunc
}

// WithAudit enables upload journaling (upload.complete, upload.multipart,
// upload.archive, registry_import.stage). Each row is written in its own
// transaction after the uploads it describes have committed.
func (s *UploadService) WithAudit(pool postgres.Beginner, w auditlog.WriteFunc) *UploadService {
	s.auditPool = pool
	s.audit = w
	return s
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

// pendingUpload is one verified ticket awaiting document creation.
type pendingUpload struct {
	token  string
	parsed *domain.ParsedUpload
}

// CompleteUploads verifies objects + sha, creates documents, enqueues preprocess.
func (s *UploadService) CompleteUploads(ctx context.Context, batchID uuid.UUID, uploadIDs []string, closeBatch bool) (*domain.CompleteResult, error) {
	b, err := s.batches.Get(ctx, batchID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	res := &domain.CompleteResult{BatchID: batchID}
	var pend []pendingUpload
	for _, tok := range uploadIDs {
		p, err := domain.ParseUploadID(s.hmac, tok, now)
		if err != nil {
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: tok, Code: "not_found"})
			continue
		}
		if p.BatchID != batchID {
			return nil, kernel.BadRequest("upload ticket belongs to another batch")
		}
		pend = append(pend, pendingUpload{token: tok, parsed: p})
	}
	// Group-aware completion: one_file_one_doc creates one document per
	// upload; by_folder merges uploads whose clientRef shares a folder
	// prefix ("1245-21/договор.pdf" + "1245-21/заявление.jpg" → ONE document
	// titled with the folder, pages ordered by filename). Merging is
	// idempotent: the folder document is found by (batch_id, folder title);
	// the first file creates it, later files AppendPage (page_count bump).
	// Per-file sha is still verified before any merge.
	folders := map[string][]pendingUpload{}
	var singles []pendingUpload
	for _, p := range pend {
		if b.Grouping == domain.GroupByFolder {
			if folder, ok := folderOf(p.parsed.ClientRef); ok {
				folders[folder] = append(folders[folder], p)
				continue
			}
		}
		singles = append(singles, p)
	}
	completeOne := func(p pendingUpload, folder string) error {
		key := uploadObjectKey(batchID, p.parsed.ClientRef, p.parsed.Filename)
		raw, err := s.objs.Get(ctx, key)
		if err != nil {
			//nolint:nilerr // handled: recorded as rejection, batch continues
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: p.token, Code: "not_found"})
			return nil
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != strings.ToLower(p.parsed.SHA256) {
			//nolint:nilerr // handled: recorded as rejection, batch continues
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: p.token, Code: "checksum_mismatch"})
			return nil
		}
		if folder != "" {
			return s.completeFolderFile(ctx, batchID, folder, p, raw, res)
		}
		d := &domain.Document{
			ID: uuid.New(), BatchID: batchID, Status: domain.DocUploaded,
			SHA256: strings.ToLower(p.parsed.SHA256), Filename: domain.SanitizeFilename(p.parsed.Filename),
			ContentType: p.parsed.ContentType, SizeBytes: int64(len(raw)), ObjectKey: key,
		}
		if err := s.docs.Create(ctx, s.pool, d); err != nil {
			if kernel.CodeOf(err) == kernel.CodeDuplicateDocument {
				res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: p.token, Code: "duplicate_document"})
				return nil
			}
			return err
		}
		res.Accepted++
		res.DocumentsCreated++
		if s.enqueuer != nil {
			payload := map[string]string{"document_id": d.ID.String()}
			_ = s.enqueuer(ctx, s.pool, queue.KindPreprocess, payload, "preprocess:"+d.ID.String())
		}
		return nil
	}
	for _, p := range singles {
		if err := completeOne(p, ""); err != nil {
			return nil, err
		}
	}
	for folder, group := range folders {
		// Deterministic order: sort by filename so pages are stable.
		for i := 1; i < len(group); i++ {
			for j := i; j > 0 && group[j].parsed.Filename < group[j-1].parsed.Filename; j-- {
				group[j], group[j-1] = group[j-1], group[j]
			}
		}
		for _, p := range group {
			if err := completeOne(p, folder); err != nil {
				return nil, err
			}
		}
	}
	if closeBatch {
		if err := s.batches.Close(ctx, batchID); err != nil {
			return nil, err
		}
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "upload.complete", "batch", batchID.String(),
		map[string]any{"accepted": res.Accepted, "documents_created": res.DocumentsCreated,
			"rejected": len(res.Rejected), "close_batch": closeBatch}); err != nil {
		return nil, err
	}
	return res, nil
}

// completeFolderFile merges one verified file into its folder document:
// first file creates the folder document (title = folder, sha/object of the
// first file, page_count 1); later files AppendPage (count/size bump) and
// share the single preprocess job (dedup_key on the document id keeps it
// idempotent across retries and duplicate complete() calls).
func (s *UploadService) completeFolderFile(ctx context.Context, batchID uuid.UUID, folder string, p pendingUpload, raw []byte, res *domain.CompleteResult) error {
	title := domain.SanitizeFilename(folder)
	if existing, err := s.docs.FindByBatchAndTitle(ctx, s.pool, batchID, title); err == nil && existing != nil {
		if _, err := s.docs.AppendPage(ctx, s.pool, existing.ID, int64(len(raw))); err != nil {
			return err
		}
		res.Accepted++
		return nil
	} else if err != nil && kernel.CodeOf(err) != kernel.CodeNotFound {
		return err
	}
	d := &domain.Document{
		ID: uuid.New(), BatchID: batchID, Status: domain.DocUploaded,
		SHA256: strings.ToLower(p.parsed.SHA256), Filename: title,
		ContentType: p.parsed.ContentType, SizeBytes: int64(len(raw)),
		ObjectKey: uploadObjectKey(batchID, p.parsed.ClientRef, p.parsed.Filename),
		PageCount: intPtr(1),
	}
	if err := s.docs.Create(ctx, s.pool, d); err != nil {
		// Lost race: another complete() created the folder doc concurrently.
		if kernel.CodeOf(err) == kernel.CodeDuplicateDocument {
			if existing, ferr := s.docs.FindByBatchAndTitle(ctx, s.pool, batchID, title); ferr == nil && existing != nil {
				if _, aerr := s.docs.AppendPage(ctx, s.pool, existing.ID, int64(len(raw))); aerr != nil {
					return aerr
				}
				res.Accepted++
				return nil
			}
		}
		if kernel.CodeOf(err) == kernel.CodeDuplicateDocument {
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: p.token, Code: "duplicate_document"})
			return nil
		}
		return err
	}
	res.Accepted++
	res.DocumentsCreated++
	if s.enqueuer != nil {
		payload := map[string]string{"document_id": d.ID.String()}
		_ = s.enqueuer(ctx, s.pool, queue.KindPreprocess, payload, "preprocess:"+d.ID.String())
	}
	return nil
}

// folderOf splits "folder/rest/of/path" clientRefs for by_folder grouping.
func folderOf(clientRef string) (string, bool) {
	if i := strings.IndexAny(clientRef, "/\\"); i > 0 {
		folder := domain.SanitizeFilename(clientRef[:i])
		if folder != "" && folder != "upload.bin" {
			return folder, true
		}
	}
	return "", false
}

// uploadObjectKey mirrors RequestUploads key layout exactly:
// raw/{batch}/{shortRef(clientRef)}/{filename}.
func uploadObjectKey(batchID uuid.UUID, clientRef, filename string) string {
	return fmt.Sprintf("raw/%s/%s/%s", batchID, shortRef(clientRef), filename)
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

// MultipartFile is one uploaded part (transport reads bytes, service persists).
type MultipartFile struct {
	Filename    string
	ContentType string
	Size        int64
	Body        []byte
	Path        string // optional folder prefix for by_folder grouping
}

// MultipartResult mirrors CompleteResult for the small-volume path.
type MultipartResult = domain.CompleteResult

// ZipResult extends CompleteResult with archive-level accounting: skipped
// members are rejected per-member (code), so operators see exactly which
// archive entries did not become documents and why.
type ZipResult struct {
	domain.CompleteResult
	ArchiveName   string
	MembersTotal  int
	MembersStored int
}

// StoreZipArchive ingests a ZIP of scans (PRD FR-1, plan 2.1): unpacks to
// validated members, stores each as a MultipartFile through the SAME
// StoreMultipart path (sha verify, dedup, type/size checks, by_folder
// grouping via the archive-internal path as clientRef). It is the only
// archive entry point: nested zips and non-scan members are skipped, never
// recursed.
//
// Guards: magic check (caller), member cap (500), total cap (2 GiB),
// per-member cap (200 MiB), Zip-Slip rejection, magic-byte type sniffing.
func (s *UploadService) StoreZipArchive(ctx context.Context, batchID uuid.UUID, archiveName string, body []byte) (*ZipResult, error) {
	if !isZip(body) {
		return nil, kernel.UnsupportedMediaType("only .zip scan archives are accepted")
	}
	res := &ZipResult{ArchiveName: domain.SanitizeFilename(archiveName)}
	res.BatchID = batchID
	members, rejected := unpackZipMembers(body, domain.MaxZipMembers, domain.MaxZipTotalBytes)
	res.Rejected = append(res.Rejected, rejected...)
	for _, m := range members {
		res.MembersTotal++
		name := m.Path[strings.LastIndex(m.Path, "/")+1:]
		files := []MultipartFile{{
			Filename:    name,
			ContentType: m.ContentType,
			Size:        int64(len(m.Body)),
			Body:        m.Body,
			Path:        dirOf(m.Path),
		}}
		sub, err := s.storeMultipart(ctx, batchID, files)
		if err != nil {
			// StoreMultipart only errors on batch-level failures (unknown
			// batch, storage down); per-file problems come back as rejections.
			return nil, err
		}
		if len(sub.Rejected) > 0 {
			for _, r := range sub.Rejected {
				res.Rejected = append(res.Rejected, domain.CompleteRejection{
					UploadID: m.Path, Code: r.Code,
				})
			}
			continue
		}
		res.MembersStored++
		res.Accepted += sub.Accepted
		res.DocumentsCreated += sub.DocumentsCreated
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "upload.archive", "batch", batchID.String(),
		map[string]any{"archive": res.ArchiveName, "members_total": res.MembersTotal,
			"members_stored": res.MembersStored, "documents_created": res.DocumentsCreated}); err != nil {
		return nil, err
	}
	return res, nil
}

// dirOf returns the folder prefix of an archive path ("" for top-level files);
// empty means one_file_one_doc semantics in StoreMultipart.
func dirOf(path string) string {
	if i := strings.LastIndex(path, "/"); i > 0 {
		return path[:i]
	}
	return ""
}

// unpackZipMembers extracts validated scan members from a zip archive.
// Rejections carry member-scoped UploadID "<path>" so operators can find the
// offending entry. Pure apart from zip parsing (no I/O, no DB).
func unpackZipMembers(body []byte, maxMembers int, maxTotal int64) ([]domain.ZipMember, []domain.CompleteRejection) {
	var rejected []domain.CompleteRejection
	reject := func(id, code string) {
		rejected = append(rejected, domain.CompleteRejection{UploadID: id, Code: code})
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		reject("archive", "unreadable_archive")
		return nil, rejected
	}
	var out []domain.ZipMember
	var total int64
	for _, f := range zr.File {
		if len(out) >= maxMembers {
			reject("archive", "too_many_members")
			break
		}
		if f.FileInfo().IsDir() {
			continue
		}
		path, ok := domain.SanitizeZipPath(f.Name)
		if !ok {
			reject(f.Name, "unsafe_path")
			continue
		}
		// Zip-bomb guard: declared size first (no decompression yet), then a
		// capped reader so lying headers cannot overrun memory.
		if f.UncompressedSize64 > uint64(domain.MaxZipMemberBytes) {
			reject(path, "member_too_large")
			continue
		}
		rc, err := f.Open()
		if err != nil {
			reject(path, "unreadable_member")
			continue
		}
		member, err := io.ReadAll(io.LimitReader(rc, int64(domain.MaxZipMemberBytes)+1))
		_ = rc.Close()
		if err != nil {
			reject(path, "unreadable_member")
			continue
		}
		if int64(len(member)) > int64(domain.MaxZipMemberBytes) {
			reject(path, "member_too_large")
			continue
		}
		total += int64(len(member))
		if total > maxTotal {
			reject(path, "archive_too_large")
			break
		}
		ct := domain.SniffZipContentType(member)
		if ct == "" {
			reject(path, "unsupported_member_type")
			continue
		}
		sum := sha256.Sum256(member)
		out = append(out, domain.ZipMember{
			Path:        path,
			Body:        member,
			ContentType: ct,
			SHA256:      hex.EncodeToString(sum[:]),
		})
	}
	return out, rejected
}

// StoreMultipart persists ≤20 small files directly (no presign round-trip):
// validates type/size, uploads to MinIO raw/{batch}/{ref}/{file}, verifies by
// re-read, creates documents + enqueues preprocess. 413/415 surface here.
func (s *UploadService) StoreMultipart(ctx context.Context, batchID uuid.UUID, files []MultipartFile) (*domain.CompleteResult, error) {
	res, err := s.storeMultipart(ctx, batchID, files)
	if err != nil {
		return nil, err
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "upload.multipart", "batch", batchID.String(),
		map[string]any{"files": len(files), "accepted": res.Accepted,
			"documents_created": res.DocumentsCreated, "rejected": len(res.Rejected)}); err != nil {
		return nil, err
	}
	return res, nil
}

// storeMultipart does the work of StoreMultipart without journaling, so the
// zip path can write one archive-level row instead of one row per member.
func (s *UploadService) storeMultipart(ctx context.Context, batchID uuid.UUID, files []MultipartFile) (*domain.CompleteResult, error) {
	if len(files) == 0 {
		return nil, kernel.BadRequest("no files uploaded")
	}
	if len(files) > 20 {
		return nil, kernel.BadRequest("multipart limited to 20 files; use presigned uploads for bulk")
	}
	if _, err := s.batches.Get(ctx, batchID); err != nil {
		return nil, err
	}
	res := &domain.CompleteResult{BatchID: batchID}
	for i, f := range files {
		name := domain.SanitizeFilename(f.Filename)
		ct := f.ContentType
		if ct == "" {
			ct = sniffContentType(name)
		}
		if !domain.AllowedContentTypes[ct] {
			return nil, kernel.UnsupportedMediaType("unsupported file type: "+name)
		}
		if f.Size <= 0 || f.Size > domain.MaxFileBytes {
			return nil, kernel.PayloadTooLarge("file exceeds 200 MiB: "+name)
		}
		if int64(len(f.Body)) != f.Size {
			return nil, kernel.BadRequest("body size mismatch: "+name)
		}
		sum := sha256.Sum256(f.Body)
		sha := hex.EncodeToString(sum[:])
		clientRef := f.Path
		if clientRef == "" {
			clientRef = "m-" + itoa(i)
		} else {
			clientRef = clientRef + "/" + name
		}
		if dup, derr := s.docs.GetBySHA256(ctx, sha); derr == nil && dup != nil {
			res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: name, Code: "duplicate_document"})
			continue
		}
		key := fmt.Sprintf("raw/%s/%s/%s", batchID, shortRef(clientRef), name)
		if err := s.objs.Put(ctx, key, name, ct, f.Body); err != nil {
			return nil, kernel.DependencyUnavailable("storage unavailable", err)
		}
		d := &domain.Document{
			ID: uuid.New(), BatchID: batchID, Status: domain.DocUploaded,
			SHA256: sha, Filename: name, ContentType: ct, SizeBytes: int64(len(f.Body)), ObjectKey: key,
		}
		if err := s.docs.Create(ctx, s.pool, d); err != nil {
			if kernel.CodeOf(err) == kernel.CodeDuplicateDocument {
				res.Rejected = append(res.Rejected, domain.CompleteRejection{UploadID: name, Code: "duplicate_document"})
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

func itoa(i int) string { return fmt.Sprintf("%d", i) }

func intPtr(n int) *int { return &n }

func sniffContentType(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".pdf"):
		return "application/pdf"
	case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	case strings.HasSuffix(lower, ".tif"), strings.HasSuffix(lower, ".tiff"):
		return "image/tiff"
	default:
		return "application/octet-stream"
	}
}

// RegistryImportResult is the POST .../registry-import 202 payload.
type RegistryImportResult struct {
	ImportID  string
	RowsTotal int
	Status    string
}

// MultipartReader is the readable side of an uploaded part.
type MultipartReader interface {
	io.Reader
	Close() error
}

// StagedUpload is an opened multipart file (transport passes an adapter
// around *multipart.FileHeader; Fiber's Filename is a field, not a method,
// so the transport adapts it explicitly).
type StagedUpload struct {
	Filename string
	Size     int64
	Open     func() (MultipartReader, error)
}

// StageRegistryImport validates the mapping, streams the xlsx to MinIO
// imports/{batch}/{importID}.xlsx, and enqueues a registry_import job for the
// worker (row parsing happens there, where DB access is transactional).
// RowsTotal is 0 at accept time; the worker updates it (status endpoint is the
// batch progress). Returns 202-shaped result.
func (s *UploadService) StageRegistryImport(ctx context.Context, batchID uuid.UUID, fh StagedUpload, mappingJSON string) (*RegistryImportResult, error) {
	var m domain.RegistryMapping
	if err := json.Unmarshal([]byte(mappingJSON), &m); err != nil {
		// Accept both {"sheet","header_row","columns"} and raw columns map.
		var cols map[string]string
		if err2 := json.Unmarshal([]byte(mappingJSON), &cols); err2 != nil || len(cols) == 0 {
			return nil, kernel.BadRequest("mapping must be JSON with columns")
		}
		m = domain.RegistryMapping{HeaderRow: 1, Columns: cols}
	}
	if err := domain.ValidateRegistryMapping(m); err != nil {
		return nil, err
	}
	if _, err := s.batches.Get(ctx, batchID); err != nil {
		return nil, err
	}
	f, err := fh.Open()
	if err != nil {
		return nil, kernel.BadRequest("cannot read upload")
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, domain.MaxFileBytes+1))
	if err != nil {
		return nil, kernel.BadRequest("cannot read upload")
	}
	if int64(len(body)) > domain.MaxFileBytes {
		return nil, kernel.PayloadTooLarge("file exceeds 200 MiB")
	}
	if !isZip(body) {
		return nil, kernel.UnsupportedMediaType("only .xlsx registry files are supported")
	}
	importID := "imp_" + uuid.NewString()[:8]
	key := fmt.Sprintf("imports/%s/%s.xlsx", batchID, importID)
	if err := s.objs.Put(ctx, key, fh.Filename, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", body); err != nil {
		return nil, kernel.DependencyUnavailable("storage unavailable", err)
	}
	if s.enqueuer != nil {
		payload := map[string]string{"batch_id": batchID.String(), "import_id": importID, "object_key": key, "mapping": mappingJSON}
		_ = s.enqueuer(ctx, s.pool, queue.KindRegistryImport, payload, "registry-import:"+importID)
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "registry_import.stage", "batch", batchID.String(),
		map[string]any{"import_id": importID, "filename": fh.Filename}); err != nil {
		return nil, err
	}
	return &RegistryImportResult{ImportID: importID, RowsTotal: 0, Status: "queued"}, nil
}

// isZip reports whether body starts with the ZIP magic (xlsx is a zip).
func isZip(body []byte) bool {
	return len(body) >= 4 && body[0] == 'P' && body[1] == 'K' && body[2] == 3 && body[3] == 4
}
