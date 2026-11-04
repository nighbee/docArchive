// Package ingest wires the ingest module: uploads, batches, file storage and
// assembling pages into documents. Other modules talk to it only through the
// application.Service it exposes, never through its domain or infrastructure.
package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"docarchive/internal/modules/ingest/application"
	"docarchive/internal/modules/ingest/infrastructure"
	ingesthttp "docarchive/internal/modules/ingest/transport/http"
	"docarchive/internal/platform/postgres"
	"docarchive/internal/platform/queue"
	"docarchive/internal/platform/storage"
)

type Module struct {
	Service *application.Service
	Uploads *application.UploadService
	http    *ingesthttp.Handler
}

func New(pool *pgxpool.Pool) *Module {
	svc := application.NewService(infrastructure.NewBatchRepository(pool))
	return &Module{Service: svc, http: ingesthttp.NewHandler(svc)}
}

// Deps wires uploads + documents alongside batches.
type Deps struct {
	Pool       *pgxpool.Pool
	Storage    *storage.Client
	HMACKey    []byte
	Extraction application.ExtractionReader // nil = extraction route stays 404
}

func NewFull(d Deps) *Module {
	batches := infrastructure.NewBatchRepository(d.Pool)
	docs := infrastructure.NewDocumentRepository(d.Pool)
	svc := application.NewServiceFull(batches, docs, postgres.BeginPool(d.Pool))
	uploads := application.NewUploadService(application.UploadDeps{
		Batches: batches,
		Docs:    docs,
		Pool:    d.Pool,
		Objects: storageAdapter{client: d.Storage},
		HMACKey: d.HMACKey,
		Enqueue: func(ctx context.Context, q postgres.Querier, kind queue.Kind, payload any, dedup string) error {
			return queue.Enqueue(ctx, q, kind, payload, dedup)
		},
	})
	return &Module{Service: svc, Uploads: uploads, http: ingesthttp.NewHandlerFull(svc, uploads, docs, d.Extraction)}
}

// storageAdapter adapts the S3 client to the uploads ObjectStore port.
type storageAdapter struct {
	client *storage.Client
}

// PresignPutURL mints a PUT URL with the S3 TTL from config.
func (s storageAdapter) PresignPutURL(ctx context.Context, key, contentType string) (string, time.Time, error) {
	u, ttl, err := s.client.PresignPutWithTTL(ctx, key, contentType)
	if err != nil {
		return "", time.Time{}, err
	}
	return u, time.Now().Add(ttl), nil
}

// Put stores multipart bytes under key.
func (s storageAdapter) Put(ctx context.Context, key, filename, contentType string, body []byte) error {
	_ = filename
	return s.client.Put(ctx, key, contentType, body)
}

// Head stats the object (size + content type).
func (s storageAdapter) Head(ctx context.Context, key string) (int64, string, error) {
	st, err := s.client.Stat(ctx, key)
	if err != nil {
		return 0, "", err
	}
	return st.Size, st.ContentType, nil
}

// Get fetches full object bytes (complete-path sha verification).
func (s storageAdapter) Get(ctx context.Context, key string) ([]byte, error) {
	return s.client.Get(ctx, key)
}

// ContentSHA256 streams the object and returns its lowercase hex sha256.
func (s storageAdapter) ContentSHA256(ctx context.Context, key string) (string, error) {
	raw, err := s.client.Get(ctx, key)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (m *Module) RegisterRoutes(r fiber.Router) { m.http.Register(r) }
