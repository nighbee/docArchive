//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/platform/config"
	"docarchive/internal/platform/storage"
	"docarchive/test/integration/support"
)

// newStorageClient builds a storage.Client against the TestMinio fixture.
// support.NewMinio(t) already skips when TEST_MINIO_ENDPOINT is unset.
func newStorageClient(t *testing.T, tm *support.TestMinio) *storage.Client {
	t.Helper()
	endpoint := os.Getenv("TEST_MINIO_ENDPOINT")
	c, err := storage.New(config.S3{
		Endpoint:  endpoint,
		AccessKey: firstEnv("TEST_MINIO_ACCESS", "minioadmin"),
		SecretKey: firstEnv("TEST_MINIO_SECRET", "minioadmin"),
		Bucket:    tm.Bucket,
		UseSSL:    os.Getenv("TEST_MINIO_SSL") == "1",
	})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	return c
}

func firstEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func TestStorage_PutGetRoundTrip(t *testing.T) {
	tm := support.NewMinio(t)
	c := newStorageClient(t, tm)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	key := "integ/" + uuid.NewString() + ".bin"
	body := []byte("hello docarchive " + uuid.NewString())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = c.Delete(ctx, key)
	})

	if err := c.Put(ctx, key, "application/octet-stream", body); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := c.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("round-trip mismatch: %q vs %q", got, body)
	}
	st, err := c.Stat(ctx, key)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if st.Size != int64(len(body)) {
		t.Fatalf("stat size = %d, want %d", st.Size, len(body))
	}
}

func TestStorage_StatMissing(t *testing.T) {
	tm := support.NewMinio(t)
	c := newStorageClient(t, tm)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := c.Stat(ctx, "integ/missing-"+uuid.NewString())
	if !errors.Is(err, storage.ErrObjectNotFound) {
		t.Fatalf("Stat missing err = %v, want ErrObjectNotFound", err)
	}
}

func TestStorage_PresignURLs(t *testing.T) {
	tm := support.NewMinio(t)
	c := newStorageClient(t, tm)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	key := "integ/" + uuid.NewString() + ".pdf"
	putURL, err := c.PresignPut(ctx, key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignPut: %v", err)
	}
	if putURL == nil || putURL.String() == "" {
		t.Fatal("PresignPut URL empty")
	}
	getURL, err := c.PresignGet(ctx, key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	if getURL == nil || getURL.String() == "" {
		t.Fatal("PresignGet URL empty")
	}
	t.Logf("presigned put=%s get=%s", putURL.String(), getURL.String())
}

func TestStorage_ListPrefixDeleteLifecycle(t *testing.T) {
	tm := support.NewMinio(t)
	c := newStorageClient(t, tm)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	prefix := "integ-lifecycle-" + uuid.NewString() + "/"
	keys := []string{prefix + "a.bin", prefix + "b.bin"}
	for _, k := range keys {
		k := k
		if err := c.Put(ctx, k, "application/octet-stream", []byte("x")); err != nil {
			t.Fatalf("Put %s: %v", k, err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = c.Delete(ctx, k)
		})
	}

	refs, err := c.ListPrefix(ctx, prefix, 100)
	if err != nil {
		t.Fatalf("ListPrefix: %v", err)
	}
	seen := map[string]bool{}
	for _, r := range refs {
		seen[r.Key] = true
	}
	for _, k := range keys {
		if !seen[k] {
			t.Fatalf("ListPrefix missing %q: %+v", k, refs)
		}
	}

	// Delete one; it must disappear from the listing.
	if err := c.Delete(ctx, keys[0]); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	refs, err = c.ListPrefix(ctx, prefix, 100)
	if err != nil {
		t.Fatalf("ListPrefix after delete: %v", err)
	}
	for _, r := range refs {
		if r.Key == keys[0] {
			t.Fatalf("deleted key %q still listed", keys[0])
		}
	}
}
