package http

import (
	"io"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/ingest/application"
	"docarchive/internal/modules/ingest/domain"
)

// requestUploads implements POST /batches/{id}/uploads.
func (h *Handler) requestUploads(c *fiber.Ctx) error {
	if h.uploads == nil {
		return kernel.Internal("uploads service not wired")
	}
	batchID, err := uuid.Parse(c.Params("batch_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	var req struct {
		Files []struct {
			ClientRef   string `json:"client_ref"`
			Filename    string `json:"filename"`
			Size        int64  `json:"size"`
			ContentType string `json:"content_type"`
			SHA256      string `json:"sha256"`
		} `json:"files"`
	}
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	declared := make([]application.DeclaredFile, 0, len(req.Files))
	for _, f := range req.Files {
		declared = append(declared, application.DeclaredFile{
			ClientRef: f.ClientRef, Filename: f.Filename, Size: f.Size,
			ContentType: f.ContentType, SHA256: f.SHA256,
		})
	}
	tickets, err := h.uploads.RequestUploads(c.UserContext(), batchID, declared)
	if err != nil {
		return err
	}
	out := make([]fiber.Map, 0, len(tickets))
	for _, t := range tickets {
		if t.DuplicateOf != nil {
			out = append(out, fiber.Map{"client_ref": t.ClientRef, "duplicate_of": t.DuplicateOf.String()})
			continue
		}
		out = append(out, fiber.Map{
			"client_ref": t.ClientRef, "upload_id": t.UploadID, "method": t.Method,
			"url": t.URL, "headers": t.Headers, "expires_at": t.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z"),
		})
	}
	return c.JSON(fiber.Map{"uploads": out})
}

// completeUploads implements POST /batches/{id}/uploads/complete.
func (h *Handler) completeUploads(c *fiber.Ctx) error {
	if h.uploads == nil {
		return kernel.Internal("uploads service not wired")
	}
	batchID, err := uuid.Parse(c.Params("batch_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	var req struct {
		UploadIDs []string `json:"upload_ids"`
		Close     bool     `json:"close_batch"`
	}
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	res, err := h.uploads.CompleteUploads(c.UserContext(), batchID, req.UploadIDs, req.Close)
	if err != nil {
		return err
	}
	rej := make([]fiber.Map, 0, len(res.Rejected))
	for _, r := range res.Rejected {
		rej = append(rej, fiber.Map{"upload_id": r.UploadID, "code": r.Code})
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"accepted": res.Accepted, "rejected": rej,
		"documents_created": res.DocumentsCreated,
		"batch":             fiber.Map{"id": res.BatchID.String()},
	})
}

// uploadMultipart implements POST /batches/{id}/files (small-volume path).
func (h *Handler) uploadMultipart(c *fiber.Ctx) error {
	if h.uploads == nil {
		return kernel.Internal("uploads service not wired")
	}
	batchID, err := uuid.Parse(c.Params("batch_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	form, err := c.MultipartForm()
	if err != nil {
		return kernel.BadRequest("expected multipart/form-data")
	}
	files := form.File["file"]
	if len(files) == 0 {
		return kernel.BadRequest("no files uploaded")
	}
	if len(files) > 20 {
		return kernel.BadRequest("multipart limited to 20 files; use presigned uploads for bulk")
	}
	paths := form.Value["path"]
	parts := make([]application.MultipartFile, 0, len(files))
	for i, fh := range files {
		if fh.Size > domain.MaxFileBytes {
			return kernel.PayloadTooLarge("file exceeds 200 MiB: " + fh.Filename)
		}
		if ct := fh.Header.Get("Content-Type"); ct != "" && !domain.AllowedContentTypes[ct] {
			// Sniff fallback: extension check happens in the service.
			_ = ct
		}
		f, err := fh.Open()
		if err != nil {
			return kernel.BadRequest("cannot read upload: " + fh.Filename)
		}
		body, err := io.ReadAll(io.LimitReader(f, domain.MaxFileBytes+1))
		_ = f.Close()
		if err != nil {
			return kernel.BadRequest("cannot read upload: " + fh.Filename)
		}
		if int64(len(body)) > domain.MaxFileBytes {
			return kernel.PayloadTooLarge("file exceeds 200 MiB: " + fh.Filename)
		}
		path := ""
		if i < len(paths) {
			path = paths[i]
		}
		parts = append(parts, application.MultipartFile{
			Filename: fh.Filename, ContentType: fh.Header.Get("Content-Type"),
			Size: fh.Size, Body: body, Path: path,
		})
	}
	res, err := h.uploads.StoreMultipart(c.UserContext(), batchID, parts)
	if err != nil {
		return err
	}
	rej := make([]fiber.Map, 0, len(res.Rejected))
	for _, r := range res.Rejected {
		rej = append(rej, fiber.Map{"upload_id": r.UploadID, "code": r.Code})
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"accepted": res.Accepted, "rejected": rej,
		"documents_created": res.DocumentsCreated,
		"batch":             fiber.Map{"id": res.BatchID.String()},
	})
}

// uploadZipArchive implements POST /batches/{id}/archive (ZIP of scans,
// PRD FR-1): one multipart "file" field (.zip), unpacked by
// UploadService.StoreZipArchive with per-member validation.
func (h *Handler) uploadZipArchive(c *fiber.Ctx) error {
	if h.uploads == nil {
		return kernel.Internal("uploads service not wired")
	}
	batchID, err := uuid.Parse(c.Params("batch_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	fh, err := c.FormFile("file")
	if err != nil {
		return kernel.BadRequest("zip archive is required (multipart field \"file\")")
	}
	if !strings.HasSuffix(strings.ToLower(fh.Filename), ".zip") {
		return kernel.UnsupportedMediaType("only .zip scan archives are accepted")
	}
	if fh.Size > domain.MaxZipTotalBytes {
		return kernel.PayloadTooLarge("archive exceeds 2 GiB")
	}
	f, err := fh.Open()
	if err != nil {
		return kernel.BadRequest("cannot read upload: " + fh.Filename)
	}
	body, err := io.ReadAll(io.LimitReader(f, domain.MaxZipTotalBytes+1))
	_ = f.Close()
	if err != nil {
		return kernel.BadRequest("cannot read upload: " + fh.Filename)
	}
	if int64(len(body)) > domain.MaxZipTotalBytes {
		return kernel.PayloadTooLarge("archive exceeds 2 GiB")
	}
	res, err := h.uploads.StoreZipArchive(c.UserContext(), batchID, fh.Filename, body)
	if err != nil {
		return err
	}
	rej := make([]fiber.Map, 0, len(res.Rejected))
	for _, r := range res.Rejected {
		rej = append(rej, fiber.Map{"upload_id": r.UploadID, "code": r.Code})
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"accepted": res.Accepted, "rejected": rej,
		"documents_created": res.DocumentsCreated,
		"archive":           fiber.Map{"name": res.ArchiveName, "members_total": res.MembersTotal, "members_stored": res.MembersStored},
		"batch":             fiber.Map{"id": res.BatchID.String()},
	})
}

// registryImport implements POST /batches/{id}/registry-import (xlsx + mapping).
func (h *Handler) registryImport(c *fiber.Ctx) error {
	batchID, err := uuid.Parse(c.Params("batch_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	mapping := c.FormValue("mapping", "")
	if strings.TrimSpace(mapping) == "" {
		return kernel.BadRequest("mapping is required")
	}
	fh, err := c.FormFile("file")
	if err != nil {
		return kernel.BadRequest("file is required")
	}
	if fh.Size > domain.MaxFileBytes {
		return kernel.PayloadTooLarge("file exceeds 200 MiB")
	}
	name := strings.ToLower(fh.Filename)
	if !strings.HasSuffix(name, ".xlsx") {
		return kernel.UnsupportedMediaType("only .xlsx registry files are supported")
	}
	if h.uploads == nil {
		return kernel.Internal("uploads service not wired")
	}
	staged := application.StagedUpload{
		Filename: fh.Filename,
		Size:     fh.Size,
		Open: func() (application.MultipartReader, error) {
			f, err := fh.Open()
			if err != nil {
				return nil, err
			}
			return f, nil
		},
	}
	res, err := h.uploads.StageRegistryImport(c.UserContext(), batchID, staged, mapping)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"import_id": res.ImportID, "rows_total": res.RowsTotal, "status": res.Status,
	})
}

// listDocuments implements GET /documents.
func (h *Handler) listDocuments(c *fiber.Ctx) error {
	if h.docs == nil {
		return kernel.Internal("documents service not wired")
	}
	f := application.DocumentFilter{
		Statuses: c.Query("status", ""),
		DocType:  c.Query("doc_type", ""),
		Limit:    c.QueryInt("limit", 50),
		Cursor:   c.Query("cursor", ""),
	}
	if v := c.Query("batch_id", ""); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return kernel.BadRequest("invalid batch_id")
		}
		f.BatchID = &id
	}
	if v := c.Query("case_id", ""); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return kernel.BadRequest("invalid case_id")
		}
		f.CaseID = &id
	}
	docs, next, err := h.docs.List(c.UserContext(), f)
	if err != nil {
		return err
	}
	items := make([]fiber.Map, 0, len(docs))
	for _, d := range docs {
		items = append(items, docSummary(d))
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": nextOrNil(next)})
}

// getDocument implements GET /documents/{id} with ETag.
func (h *Handler) getDocument(c *fiber.Ctx) error {
	if h.docs == nil {
		return kernel.Internal("documents service not wired")
	}
	id, err := uuid.Parse(c.Params("document_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	d, err := h.docs.Get(c.UserContext(), id)
	if err != nil {
		return err
	}
	c.Set("ETag", kernel.FormatVersion(d.Version))
	return c.JSON(docDetail(d))
}

// patchDocument implements PATCH /documents/{id} (If-Match required).
func (h *Handler) patchDocument(c *fiber.Ctx) error {
	if h.docs == nil {
		return kernel.Internal("documents service not wired")
	}
	raw := c.Get("If-Match")
	ver, err := kernel.ParseIfMatch(raw)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("document_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	var req struct {
		DocType *string    `json:"doc_type"`
		CaseID  *uuid.UUID `json:"case_id"`
	}
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	dt := ""
	if req.DocType != nil {
		dt = *req.DocType
	}
	updated, err := h.svc.PatchDocument(c.UserContext(), id, ver, dt, req.CaseID)
	if err != nil {
		return err
	}
	c.Set("ETag", kernel.FormatVersion(updated.Version))
	return c.JSON(docDetail(updated))
}

// getPage implements GET /documents/{id}/pages/{n}.
func (h *Handler) getPage(c *fiber.Ctx) error {
	if h.docs == nil {
		return kernel.Internal("documents service not wired")
	}
	id, err := uuid.Parse(c.Params("document_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	n, err := strconv.Atoi(c.Params("page_no"))
	if err != nil || n < 1 {
		return kernel.BadRequest("invalid page_no")
	}
	v, err := h.docs.GetPage(c.UserContext(), id, n)
	if err != nil {
		return err
	}
	lines := make([]fiber.Map, 0, len(v.Lines))
	for _, l := range v.Lines {
		lines = append(lines, fiber.Map{"id": l.ID, "text": l.Text, "bbox": l.BBox, "confidence": l.Confidence})
	}
	var conf any
	if v.OcrConfidence != nil {
		conf = *v.OcrConfidence
	}
	return c.JSON(fiber.Map{
		"page_no": v.PageNo, "image_url": "presign://pages/" + id.String() + "/" + strconv.Itoa(n),
		"width": v.Width, "height": v.Height, "ocr_confidence": conf, "lines": lines,
	})
}

// getExtraction implements GET /documents/{id}/extraction: newest extraction
// row shaped as openapi Extraction, with ETag from extractions.version.
func (h *Handler) getExtraction(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("document_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	if h.extractOf == nil {
		return kernel.ErrNotFound
	}
	payload, etag, err := h.extractOf(c.UserContext(), id)
	if err != nil {
		return err
	}
	c.Set("ETag", etag)
	return c.JSON(payload)
}

// reprocess implements POST /documents/{id}/reprocess.
func (h *Handler) reprocess(c *fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("document_id"))
	if err != nil {
		return kernel.ErrNotFound
	}
	var req struct {
		FromStep string     `json:"from_step"`
		SchemaID *uuid.UUID `json:"schema_id"`
		Reason   string     `json:"reason"`
	}
	if err := c.BodyParser(&req); err != nil {
		return kernel.BadRequest("invalid JSON body")
	}
	if !domain.CanReprocessFrom(req.FromStep) {
		return kernel.ValidationFailed("unknown from_step", nil)
	}
	out, err := h.svc.Reprocess(c.UserContext(), id, req.FromStep)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"document_id": out.DocumentID.String(), "status": string(out.Status), "job_id": out.JobID,
	})
}

func docSummary(d domain.Document) fiber.Map {
	var oc any
	return fiber.Map{
		"id": d.ID.String(), "batch_id": d.BatchID.String(), "title": d.Filename,
		"doc_type": docTypeStr(d.DocType), "status": string(d.Status),
		"page_count": pageCount(d.PageCount), "overall_confidence": oc,
		"created_at": d.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
}

func docDetail(d *domain.Document) fiber.Map {
	m := docSummary(*d)
	m["sha256"] = d.SHA256
	return m
}

func docTypeStr(dt *domain.DocType) any {
	if dt == nil {
		return nil
	}
	return string(*dt)
}

func pageCount(n *int) any {
	if n == nil {
		return nil
	}
	return *n
}

func nextOrNil(next string) any {
	if next == "" {
		return nil
	}
	return next
}
