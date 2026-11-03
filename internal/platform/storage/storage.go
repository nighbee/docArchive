// Package storage is the S3-compatible object store client (MinIO on-prem).
package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"docarchive/internal/platform/config"
)

type Client struct {
	mc      *minio.Client
	bucket  string
	putTTL  time.Duration
	getTTL  time.Duration
}

func New(cfg config.S3) (*Client, error) {
	mc, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	putTTL := cfg.PresignPutTTL
	if putTTL <= 0 {
		putTTL = 30 * time.Minute
	}
	getTTL := cfg.PresignGetTTL
	if getTTL <= 0 {
		getTTL = 15 * time.Minute
	}
	return &Client{mc: mc, bucket: cfg.Bucket, putTTL: putTTL, getTTL: getTTL}, nil
}

// Bucket returns the configured bucket name.
func (c *Client) Bucket() string { return c.bucket }

// Ping reports whether the bucket is reachable; used by /readyz.
func (c *Client) Ping(ctx context.Context) error {
	ok, err := c.mc.BucketExists(ctx, c.bucket)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("storage: bucket %q does not exist", c.bucket)
	}
	return nil
}

// PresignPut returns a URL the client uploads a file to directly.
func (c *Client) PresignPut(ctx context.Context, key string, ttl time.Duration) (*url.URL, error) {
	return c.mc.PresignedPutObject(ctx, c.bucket, key, ttl)
}

// PresignPutWithTTL mints a PUT URL with the configured upload TTL
// (S3_PRESIGN_UPLOAD_TTL, default 30m) and returns the URL + TTL.
func (c *Client) PresignPutWithTTL(ctx context.Context, key, contentType string) (string, time.Duration, error) {
	u, err := c.mc.PresignedPutObject(ctx, c.bucket, key, c.putTTL)
	if err != nil {
		return "", 0, err
	}
	_ = contentType
	return u.String(), c.putTTL, nil
}

// PresignGet returns a short-lived download URL.
func (c *Client) PresignGet(ctx context.Context, key string, ttl time.Duration) (*url.URL, error) {
	return c.mc.PresignedGetObject(ctx, c.bucket, key, ttl, nil)
}

// PresignGetString is the string form of PresignGet for export download links.
func (c *Client) PresignGetString(ctx context.Context, key string, ttl time.Duration) (string, error) {
	u, err := c.PresignGet(ctx, key, ttl)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// PutBytes stores an in-memory artifact (exports) under key.
func (c *Client) PutBytes(ctx context.Context, key string, body []byte, contentType string) error {
	return c.Put(ctx, key, contentType, body)
}

// ObjectStat describes a stored object (HEAD).
type ObjectStat struct {
	Size        int64
	ContentType string
	ETag        string
}

// ErrObjectNotFound is returned by Stat/Get for a missing key.
var ErrObjectNotFound = errors.New("storage: object not found")

// Stat returns HEAD metadata for key. A missing key yields ErrObjectNotFound.
func (c *Client) Stat(ctx context.Context, key string) (*ObjectStat, error) {
	info, err := c.mc.StatObject(ctx, c.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, ErrObjectNotFound
		}
		if minio.ToErrorResponse(err).StatusCode == 404 {
			return nil, ErrObjectNotFound
		}
		return nil, err
	}
	return &ObjectStat{Size: info.Size, ContentType: info.ContentType, ETag: info.ETag}, nil
}

// Put stores bytes under key with content type (multipart path, tests).
func (c *Client) Put(ctx context.Context, key, contentType string, body []byte) error {
	_, err := c.mc.PutObject(ctx, c.bucket, key, bytes.NewReader(body), int64(len(body)),
		minio.PutObjectOptions{ContentType: contentType})
	return err
}

// Get fetches the full object bytes (complete-path sha verification).
func (c *Client) Get(ctx context.Context, key string) ([]byte, error) {
	obj, err := c.mc.GetObject(ctx, c.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer obj.Close()
	return io.ReadAll(obj)
}

// ObjectRef is a listed object with last-modified for lifecycle sweeps.
type ObjectRef struct {
	Key      string
	Modified time.Time
}

// ListPrefix lists up to limit keys under prefix (scheduler tmp purge).
func (c *Client) ListPrefix(ctx context.Context, prefix string, limit int) ([]ObjectRef, error) {
	ch := c.mc.ListObjects(ctx, c.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true})
	var out []ObjectRef
	for obj := range ch {
		if obj.Err != nil {
			return nil, obj.Err
		}
		if len(prefix) > 0 && len(obj.Key) >= len(prefix) && obj.Key[:len(prefix)] != prefix {
			continue
		}
		out = append(out, ObjectRef{Key: obj.Key, Modified: obj.LastModified})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Delete removes one object (lifecycle sweeps).
func (c *Client) Delete(ctx context.Context, key string) error {
	return c.mc.RemoveObject(ctx, c.bucket, key, minio.RemoveObjectOptions{})
}
