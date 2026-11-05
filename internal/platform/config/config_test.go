// Package config env-loading tests. No Docker/DB.
package config

import (
	"testing"
	"time"
)

// allKeys lists every env var Load reads so default tests are hermetic even
// when the developer shell exports overrides.
var allKeys = []string{
	"APP_ENV", "LOG_LEVEL", "LOG_JSON",
	"HTTP_ADDR", "HTTP_BODY_LIMIT_BYTES", "HTTP_READ_TIMEOUT", "HTTP_WRITE_TIMEOUT",
	"DATABASE_URL", "DATABASE_MAX_CONNS", "DATABASE_MIGRATE_ON_START",
	"S3_ENDPOINT", "S3_ACCESS_KEY", "S3_SECRET_KEY", "S3_BUCKET", "S3_USE_SSL",
	"S3_PRESIGN_UPLOAD_TTL", "S3_PRESIGN_DOWNLOAD_TTL",
	"OCR_BASE_URL", "OCR_TIMEOUT", "OCR_BACKEND",
	"LLM_BASE_URL", "LLM_MODEL", "LLM_API_KEY", "LLM_TIMEOUT",
	"WORKER_CONCURRENCY", "OCR_CONCURRENCY", "LLM_CONCURRENCY",
	"WORKER_POLL_INTERVAL", "WORKER_MAX_ATTEMPTS", "QUEUE_LISTEN", "QUEUE_LISTEN_FALLBACK", "QUEUE_LISTEN_DSN",
	"REVIEW_CONFIDENCE_THRESHOLD",
	"JWT_PRIVATE_KEY_PATH", "JWT_KID", "AUTH_ACCESS_TTL", "AUTH_REFRESH_TTL",
	"LDAP_ENABLED", "LDAP_ADDR", "LDAP_BASE_DN", "LDAP_BIND_DN",
	"LDAP_BIND_PASSWORD", "LDAP_USER_FILTER", "LDAP_GROUP_ROLE_MAP_JSON",
	"MAX_FILE_BYTES", "MAX_FILES_PER_REQUEST", "ALLOWED_CONTENT_TYPES", "MAX_BODY_BYTES",
	"REDIS_URL", "CORS_ALLOWED_ORIGINS",
}

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range allKeys {
		t.Setenv(k, "")
	}
}

func TestLoad_DefaultsAndMissingDatabaseURL(t *testing.T) {
	clearEnv(t)
	// DATABASE_URL empty -> error, but defaults must still be populated.
	cfg, err := Load()
	if err == nil {
		t.Fatal("Load without DATABASE_URL must return an error")
	}
	tests := []struct {
		name string
		got  any
		want any
	}{
		{"Env", cfg.Env, "dev"},
		{"LogLevel", cfg.LogLevel, "info"},
		{"LogJSON", cfg.LogJSON, false},
		{"HTTP.Addr", cfg.HTTP.Addr, ":8080"},
		{"HTTP.BodyLimit", cfg.HTTP.BodyLimit, 1 << 20},
		{"HTTP.ReadTimeout", cfg.HTTP.ReadTimeout, 15 * time.Second},
		{"HTTP.WriteTimeout", cfg.HTTP.WriteTimeout, 30 * time.Second},
		{"Postgres.MaxConns", cfg.Postgres.MaxConns, int32(10)},
		{"Postgres.MigrateOnStart", cfg.Postgres.MigrateOnStart, true},
		{"S3.Endpoint", cfg.S3.Endpoint, "localhost:9000"},
		{"S3.Bucket", cfg.S3.Bucket, "docarchive"},
		{"S3.UseSSL", cfg.S3.UseSSL, false},
		{"S3.PresignPutTTL", cfg.S3.PresignPutTTL, 30 * time.Minute},
		{"S3.PresignGetTTL", cfg.S3.PresignGetTTL, 15 * time.Minute},
		{"OCR.BaseURL", cfg.OCR.BaseURL, "http://localhost:8090"},
		{"OCR.Timeout", cfg.OCR.Timeout, 5 * time.Minute},
		{"OCR.Backend", cfg.OCR.Backend, "paddle"},
		{"LLM.BaseURL", cfg.LLM.BaseURL, "http://localhost:8090/v1"},
		{"LLM.Model", cfg.LLM.Model, "mock"},
		{"LLM.Timeout", cfg.LLM.Timeout, 3 * time.Minute},
		{"Worker.Concurrency", cfg.Worker.Concurrency, 4},
		{"Worker.OCRConcurrency", cfg.Worker.OCRConcurrency, 0},
		{"Worker.LLMConcurrency", cfg.Worker.LLMConcurrency, 0},
		{"Worker.PollInterval", cfg.Worker.PollInterval, time.Second},
		{"Worker.ListenEnabled", cfg.Worker.ListenEnabled, true},
		{"Worker.ListenFallback", cfg.Worker.ListenFallback, time.Duration(0)},
		{"Worker.ListenDSN", cfg.Worker.ListenDSN, ""},
		{"Worker.MaxAttempts", cfg.Worker.MaxAttempts, 5},
		{"Review.Threshold", cfg.Review.ConfidenceThreshold, 0.85},
		{"Auth.KID", cfg.Auth.KID, "2026-11"},
		{"Auth.AccessTTL", cfg.Auth.AccessTTL, 15 * time.Minute},
		{"Auth.RefreshTTL", cfg.Auth.RefreshTTL, 168 * time.Hour},
		{"LDAP.Enabled", cfg.LDAP.Enabled, false},
		{"LDAP.UserFilter", cfg.LDAP.UserFilter, "(uid=%s)"},
		{"Upload.MaxFileBytes", cfg.Upload.MaxFileBytes, int64(209715200)},
		{"Upload.MaxFilesPerReq", cfg.Upload.MaxFilesPerReq, 500},
		{"Upload.MaxBodyBytes", cfg.Upload.MaxBodyBytes, 1 << 20},
		{"Redis.URL", cfg.Redis.URL, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("got %v want %v", tt.got, tt.want)
			}
		})
	}
	if len(cfg.Upload.AllowedTypes) != 4 || cfg.Upload.AllowedTypes[0] != "application/pdf" {
		t.Fatalf("AllowedTypes default = %v", cfg.Upload.AllowedTypes)
	}
	if len(cfg.CORS.AllowedOrigins) != 2 || cfg.CORS.AllowedOrigins[0] != "http://localhost:3000" {
		t.Fatalf("CORS defaults = %v", cfg.CORS.AllowedOrigins)
	}
	if len(cfg.LDAP.GroupRoleMap) != 0 {
		t.Fatalf("empty group map must stay empty, got %v", cfg.LDAP.GroupRoleMap)
	}
}

func TestLoad_CustomValuesParsed(t *testing.T) {
	clearEnv(t)
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db?sslmode=disable")
	t.Setenv("APP_ENV", "prod")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("LOG_JSON", "true")
	t.Setenv("HTTP_ADDR", ":9090")
	t.Setenv("HTTP_BODY_LIMIT_BYTES", "2048")
	t.Setenv("HTTP_READ_TIMEOUT", "5s")
	t.Setenv("HTTP_WRITE_TIMEOUT", "10s")
	t.Setenv("DATABASE_MAX_CONNS", "25")
	t.Setenv("DATABASE_MIGRATE_ON_START", "false")
	t.Setenv("S3_USE_SSL", "true")
	t.Setenv("S3_PRESIGN_UPLOAD_TTL", "1h")
	t.Setenv("WORKER_CONCURRENCY", "8")
	t.Setenv("OCR_CONCURRENCY", "2")
	t.Setenv("OCR_BACKEND", "devmock")
	t.Setenv("LLM_CONCURRENCY", "3")
	t.Setenv("WORKER_POLL_INTERVAL", "250ms")
	t.Setenv("WORKER_MAX_ATTEMPTS", "7")
	t.Setenv("REVIEW_CONFIDENCE_THRESHOLD", "0.5")
	t.Setenv("AUTH_ACCESS_TTL", "30m")
	t.Setenv("AUTH_REFRESH_TTL", "24h")
	t.Setenv("LDAP_ENABLED", "true")
	t.Setenv("MAX_FILE_BYTES", "12345")
	t.Setenv("MAX_FILES_PER_REQUEST", "10")
	t.Setenv("ALLOWED_CONTENT_TYPES", "application/pdf,image/png")
	t.Setenv("MAX_BODY_BYTES", "4096")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://a.example, https://b.example ,,")
	t.Setenv("REDIS_URL", "redis://localhost:6379")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if cfg.Env != "prod" || cfg.LogLevel != "debug" || !cfg.LogJSON {
		t.Fatalf("top-level = %+v", cfg)
	}
	if cfg.HTTP.Addr != ":9090" || cfg.HTTP.BodyLimit != 2048 {
		t.Fatalf("HTTP = %+v", cfg.HTTP)
	}
	if cfg.HTTP.ReadTimeout != 5*time.Second || cfg.HTTP.WriteTimeout != 10*time.Second {
		t.Fatalf("HTTP timeouts = %+v", cfg.HTTP)
	}
	if cfg.Postgres.MaxConns != 25 || cfg.Postgres.MigrateOnStart {
		t.Fatalf("Postgres = %+v", cfg.Postgres)
	}
	if !cfg.S3.UseSSL || cfg.S3.PresignPutTTL != time.Hour {
		t.Fatalf("S3 = %+v", cfg.S3)
	}
	if cfg.Worker.Concurrency != 8 || cfg.Worker.OCRConcurrency != 2 || cfg.Worker.LLMConcurrency != 3 {
		t.Fatalf("Worker = %+v", cfg.Worker)
	}
	if cfg.Worker.PollInterval != 250*time.Millisecond || cfg.Worker.MaxAttempts != 7 {
		t.Fatalf("Worker timing = %+v", cfg.Worker)
	}
	if cfg.OCR.Backend != "devmock" {
		t.Fatalf("OCR backend = %q, want devmock", cfg.OCR.Backend)
	}
	if cfg.Review.ConfidenceThreshold != 0.5 {
		t.Fatalf("Review = %+v", cfg.Review)
	}
	if cfg.Auth.AccessTTL != 30*time.Minute || cfg.Auth.RefreshTTL != 24*time.Hour {
		t.Fatalf("Auth = %+v", cfg.Auth)
	}
	if !cfg.LDAP.Enabled {
		t.Fatalf("LDAP = %+v", cfg.LDAP)
	}
	if cfg.Upload.MaxFileBytes != 12345 || cfg.Upload.MaxFilesPerReq != 10 || cfg.Upload.MaxBodyBytes != 4096 {
		t.Fatalf("Upload = %+v", cfg.Upload)
	}
	if len(cfg.Upload.AllowedTypes) != 2 || cfg.Upload.AllowedTypes[1] != "image/png" {
		t.Fatalf("AllowedTypes = %v", cfg.Upload.AllowedTypes)
	}
	if len(cfg.CORS.AllowedOrigins) != 2 || cfg.CORS.AllowedOrigins[0] != "https://a.example" {
		t.Fatalf("CORS = %v", cfg.CORS.AllowedOrigins)
	}
	if cfg.Redis.URL != "redis://localhost:6379" {
		t.Fatalf("Redis = %+v", cfg.Redis)
	}
}

func TestLoad_InvalidValuesFallBackToDefaults(t *testing.T) {
	clearEnv(t)
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("HTTP_BODY_LIMIT_BYTES", "not-an-int")
	t.Setenv("LOG_JSON", "not-a-bool")
	t.Setenv("HTTP_READ_TIMEOUT", "not-a-duration")
	t.Setenv("REVIEW_CONFIDENCE_THRESHOLD", "nan-value")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if cfg.HTTP.BodyLimit != 1<<20 {
		t.Fatalf("bad int must fall back, got %d", cfg.HTTP.BodyLimit)
	}
	if cfg.LogJSON {
		t.Fatal("bad bool must fall back to false")
	}
	if cfg.HTTP.ReadTimeout != 15*time.Second {
		t.Fatalf("bad duration must fall back, got %v", cfg.HTTP.ReadTimeout)
	}
	if cfg.Review.ConfidenceThreshold != 0.85 {
		t.Fatalf("bad float must fall back, got %v", cfg.Review.ConfidenceThreshold)
	}
}

func TestLoad_LDAPGroupMapParsing(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want map[string]string
	}{
		{name: "empty stays nil", raw: "", want: nil},
		{name: "braced json-ish", raw: `{"cn=admins":"admin","cn=ops":"operator"}`, want: map[string]string{"cn=admins": "admin", "cn=ops": "operator"}},
		{name: "bare pairs with spaces", raw: ` cn=admins : admin , cn=ops:operator `, want: map[string]string{"cn=admins": "admin", "cn=ops": "operator"}},
		{name: "malformed pair skipped", raw: `good:yes,brokenpair`, want: map[string]string{"good": "yes"}},
		{name: "empty key skipped", raw: `:admin,ok:yes`, want: map[string]string{"ok": "yes"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("DATABASE_URL", "postgres://x")
			t.Setenv("LDAP_GROUP_ROLE_MAP_JSON", tt.raw)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load = %v", err)
			}
			if tt.want == nil {
				if len(cfg.LDAP.GroupRoleMap) != 0 {
					t.Fatalf("want empty map, got %v", cfg.LDAP.GroupRoleMap)
				}
				return
			}
			if len(cfg.LDAP.GroupRoleMap) != len(tt.want) {
				t.Fatalf("got %v want %v", cfg.LDAP.GroupRoleMap, tt.want)
			}
			for k, v := range tt.want {
				if cfg.LDAP.GroupRoleMap[k] != v {
					t.Fatalf("got %v want %v", cfg.LDAP.GroupRoleMap, tt.want)
				}
			}
		})
	}
}

func TestWorkerConcurrencyFor(t *testing.T) {
	tests := []struct {
		name string
		w    Worker
		kind string
		want int
	}{
		{name: "ocr uses OCRConcurrency", w: Worker{Concurrency: 4, OCRConcurrency: 2, LLMConcurrency: 3}, kind: "ocr", want: 2},
		{name: "ocr falls back to default", w: Worker{Concurrency: 4}, kind: "ocr", want: 4},
		{name: "ocr zero default falls to 4", w: Worker{}, kind: "ocr", want: 4},
		{name: "llm uses LLMConcurrency", w: Worker{Concurrency: 4, LLMConcurrency: 3}, kind: "llm", want: 3},
		{name: "llm falls back", w: Worker{Concurrency: 7}, kind: "llm", want: 7},
		{name: "other kind uses default", w: Worker{Concurrency: 6, OCRConcurrency: 2}, kind: "preprocess", want: 6},
		{name: "empty kind uses default", w: Worker{Concurrency: 6}, kind: "", want: 6},
		{name: "negative per-kind falls back", w: Worker{Concurrency: 5, OCRConcurrency: -1}, kind: "ocr", want: 5},
		{name: "all zero falls to 4", w: Worker{}, kind: "classify", want: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.w.ConcurrencyFor(tt.kind); got != tt.want {
				t.Fatalf("ConcurrencyFor(%q) = %d want %d", tt.kind, got, tt.want)
			}
		})
	}
}

func TestLoad_ExtractWPXSettings(t *testing.T) {
	clearEnv(t)
	for _, k := range []string{"EXTRACT_CALIBRATION_FILE", "EXTRACT_REGISTRY_CROSSCHECK", "EXTRACT_REGISTRY_BONUS"} {
		t.Setenv(k, "")
	}
	t.Setenv("DATABASE_URL", "postgres://x")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Extract.CalibrationFile != "" || !cfg.Extract.RegistryCrossCheck || cfg.Extract.RegistryBonus != 0.05 {
		t.Fatalf("defaults wrong: %+v", cfg.Extract)
	}
	t.Setenv("EXTRACT_CALIBRATION_FILE", "configs/thresholds.yaml")
	t.Setenv("EXTRACT_REGISTRY_CROSSCHECK", "false")
	t.Setenv("EXTRACT_REGISTRY_BONUS", "0.1")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Extract.CalibrationFile != "configs/thresholds.yaml" || cfg.Extract.RegistryCrossCheck || cfg.Extract.RegistryBonus != 0.1 {
		t.Fatalf("overrides not applied: %+v", cfg.Extract)
	}
}
