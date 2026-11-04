package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

// Upload limits and presign TTL per plan §6.2 (stateless tickets preferred,
// no new migration). Values mirror config.Upload + S3 TTLs.
const (
	MaxFileBytes     = 209715200 // 200 MiB per file
	MaxFilesPerReq   = 500
	PresignPutTTL    = 30 * time.Minute
	UploadIDLifetime = 35 * time.Minute
)

// AllowedContentTypes is the ingestion allowlist (openapi UploadFile).
var AllowedContentTypes = map[string]bool{
	"application/pdf": true,
	"image/jpeg":      true,
	"image/png":       true,
	"image/tiff":      true,
}

// UploadFile is one client-declared file in POST .../uploads.
type UploadFile struct {
	ClientRef   string
	Filename    string
	Size        int64
	ContentType string
	SHA256      string // lowercase hex
}

// ValidateUploadFile checks size/type/sha format. Pure.
func ValidateUploadFile(f UploadFile) error {
	var errs []kernel.FieldError
	if strings.TrimSpace(f.ClientRef) == "" {
		errs = append(errs, kernel.FieldError{Field: "client_ref", Code: "required", Message: "client_ref is required"})
	}
	if strings.TrimSpace(f.Filename) == "" {
		errs = append(errs, kernel.FieldError{Field: "filename", Code: "required", Message: "filename is required"})
	}
	if f.Size <= 0 || f.Size > MaxFileBytes {
		errs = append(errs, kernel.FieldError{Field: "size", Code: "range", Message: "size must be 1..209715200"})
	}
	if !AllowedContentTypes[f.ContentType] {
		errs = append(errs, kernel.FieldError{Field: "content_type", Code: "enum", Message: "application/pdf|image/jpeg|image/png|image/tiff"})
	}
	if !validSHA256(f.SHA256) {
		errs = append(errs, kernel.FieldError{Field: "sha256", Code: "format", Message: "must be 64 lowercase hex chars"})
	}
	if len(errs) > 0 {
		return &kernel.ValidationError{Detail: "invalid file declaration", Fields: errs}
	}
	return nil
}

// UploadTicket is one minted presigned PUT for the client.
type UploadTicket struct {
	ClientRef   string
	UploadID    string // stateless HMAC token (opaque to client)
	ObjectKey   string
	Method      string
	URL         string
	Headers     map[string]string
	ExpiresAt   time.Time
	DuplicateOf *uuid.UUID // set when sha256 already ingested
}

// CompleteResult is the POST .../uploads/complete response payload.
type CompleteResult struct {
	Accepted         int
	Rejected         []CompleteRejection
	DocumentsCreated int
	BatchID          uuid.UUID
}

// CompleteRejection is one upload_id that could not be completed.
type CompleteRejection struct {
	UploadID string
	Code     string // checksum_mismatch | not_found | duplicate_document
}

// validSHA256 reports whether s is 64 lowercase hex chars.
func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// MintUploadID creates a stateless, HMAC-signed ticket encoding
// batch+clientRef+sha+filename+contentType+expiry. No DB row is stored:
// complete() re-verifies the signature, expiry, batch binding and MinIO
// object presence. secret must be a server-side key (never exposed).
// Fields are length-prefixed so filenames may contain any character
// (including "|"); clientRef is included so complete() can reconstruct the
// exact object key minted in RequestUploads.
func MintUploadID(secret []byte, batchID uuid.UUID, f UploadFile, now time.Time) string {
	exp := now.Add(UploadIDLifetime).UTC().Unix()
	msg := encodeTicketFields([]string{batchID.String(), f.ClientRef, f.SHA256, f.Filename, f.ContentType, itoa64(exp)})
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(msg))
	sig := hex.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(msg + "." + sig))
}

// ParsedUpload is a verified MintUploadID payload.
type ParsedUpload struct {
	BatchID     uuid.UUID
	ClientRef   string
	SHA256      string
	Filename    string
	ContentType string
	ExpiresAt   time.Time
}

// encodeTicketFields length-prefixes each field ("len:value,") so arbitrary
// bytes in filenames never break parsing.
func encodeTicketFields(fields []string) string {
	var sb strings.Builder
	for _, f := range fields {
		fmt.Fprintf(&sb, "%d:%s,", len(f), f)
	}
	return sb.String()
}

// decodeTicketFields parses encodeTicketFields output.
func decodeTicketFields(raw string) ([]string, error) {
	var out []string
	for len(raw) > 0 {
		colon := strings.IndexByte(raw, ':')
		if colon < 0 {
			return nil, fmt.Errorf("malformed upload_id")
		}
		var ln int
		if _, err := fmt.Sscanf(raw[:colon], "%d", &ln); err != nil || ln < 0 {
			return nil, fmt.Errorf("malformed upload_id")
		}
		rest := raw[colon+1:]
		if len(rest) < ln+1 || rest[ln] != ',' {
			return nil, fmt.Errorf("malformed upload_id")
		}
		out = append(out, rest[:ln])
		raw = rest[ln+1:]
	}
	return out, nil
}

func itoa64(n int64) string { return fmt.Sprintf("%d", n) }

// ParseUploadID verifies signature + expiry and returns the payload.
// Batch mismatch vs the URL batch is checked by the caller (409 conflict).
func ParseUploadID(secret []byte, token string, now time.Time) (*ParsedUpload, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, fmt.Errorf("malformed upload_id")
	}
	sep := strings.LastIndexByte(string(raw), '.')
	if sep >= 0 {
		if parsed, perr := parseNewUploadID(secret, string(raw[:sep]), string(raw[sep+1:]), now); perr == nil {
			return parsed, nil
		}
		// Fall through to legacy: filenames may contain "." so the last-dot
		// split can misfire on old pipe-format tickets.
	}
	if legacy, lerr := parseLegacyUploadID(secret, string(raw), now); lerr == nil {
		return legacy, nil
	}
	return nil, fmt.Errorf("malformed upload_id")
}

func parseNewUploadID(secret []byte, msg, sig string, now time.Time) (*ParsedUpload, error) {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(msg))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return nil, fmt.Errorf("invalid upload signature")
	}
	parts, err := decodeTicketFields(msg)
	if err != nil || len(parts) != 6 {
		return nil, fmt.Errorf("malformed upload_id")
	}
	batchID, err := uuid.Parse(parts[0])
	if err != nil {
		return nil, fmt.Errorf("malformed upload batch")
	}
	var exp int64
	if _, err := fmt.Sscanf(parts[5], "%d", &exp); err != nil {
		return nil, fmt.Errorf("malformed upload expiry")
	}
	if now.UTC().Unix() > exp {
		return nil, errUploadExpired
	}
	return &ParsedUpload{
		BatchID: batchID, ClientRef: parts[1], SHA256: parts[2], Filename: parts[3],
		ContentType: parts[4], ExpiresAt: time.Unix(exp, 0).UTC(),
	}, nil
}

// parseLegacyUploadID accepts pre-clientRef tickets minted before this change.
func parseLegacyUploadID(secret []byte, raw string, now time.Time) (*ParsedUpload, error) {
	parts := strings.Split(raw, "|")
	if len(parts) != 6 {
		return nil, fmt.Errorf("malformed upload_id")
	}
	msg := strings.Join(parts[:5], "|")
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(msg))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[5]), []byte(want)) {
		return nil, fmt.Errorf("invalid upload signature")
	}
	batchID, err := uuid.Parse(parts[0])
	if err != nil {
		return nil, fmt.Errorf("malformed upload batch")
	}
	var exp int64
	if _, err := fmt.Sscanf(parts[4], "%d", &exp); err != nil {
		return nil, fmt.Errorf("malformed upload expiry")
	}
	if now.UTC().Unix() > exp {
		return nil, errUploadExpired
	}
	return &ParsedUpload{
		BatchID: batchID, SHA256: parts[1], Filename: parts[2],
		ContentType: parts[3], ExpiresAt: time.Unix(exp, 0).UTC(),
	}, nil
}

var errUploadExpired = fmt.Errorf("upload ticket expired")
