//go:build integration

package support

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// TestMinio is a live MinIO client for integration tests.
// Provisioned in CI by a minio testcontainer; locally point
// TEST_MINIO_* at `task infra:up` minio.
type TestMinio struct {
	Client *minio.Client
	Bucket string
}

// NewMinio connects to TEST_MINIO_ENDPOINT and ensures a scratch bucket.
// Skips when TEST_MINIO_ENDPOINT is unset or minio is unreachable
// (testcontainers / Docker not provisioned).
func NewMinio(t *testing.T) *TestMinio {
	t.Helper()
	endpoint := os.Getenv("TEST_MINIO_ENDPOINT")
	if endpoint == "" {
		t.Skip("needs Docker: TEST_MINIO_ENDPOINT unset (minio testcontainer not provisioned)")
	}
	access := envOr("TEST_MINIO_ACCESS", "minioadmin")
	secret := envOr("TEST_MINIO_SECRET", "minioadmin")
	bucket := envOr("TEST_MINIO_BUCKET", "docarchive-test")
	useSSL := os.Getenv("TEST_MINIO_SSL") == "1"

	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(access, secret, ""),
		Secure: useSSL,
	})
	if err != nil {
		t.Skipf("needs Docker: minio client: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exists, err := client.BucketExists(ctx, bucket)
	if err != nil {
		t.Skipf("needs Docker: minio unreachable at %s: %v", endpoint, err)
	}
	if !exists {
		if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
			if exists, existsErr := client.BucketExists(ctx, bucket); existsErr != nil || !exists {
				t.Skipf("needs Docker: minio bucket %q: %v", bucket, err)
			}
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = ctx
	})
	return &TestMinio{Client: client, Bucket: bucket}
}

// HealthURL returns the S3 liveness URL for smoke checks.
func (m *TestMinio) HealthURL() string {
	return fmt.Sprintf("http://%s/minio/health/live", m.Client.EndpointURL().Host)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
