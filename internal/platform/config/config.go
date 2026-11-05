// Package config loads process configuration from environment variables.
// In development the variables come from .env (loaded by Taskfile).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env      string // dev | staging | prod
	LogLevel string // debug | info | warn | error
	LogJSON  bool

	HTTP     HTTP
	Postgres Postgres
	S3       S3
	OCR      OCR
	LLM      LLM
	Worker   Worker
	Review   Review
	Extract  Extract
	Auth     Auth
	LDAP     LDAP
	Upload   Upload
	Redis    Redis
	CORS     CORS
}

type HTTP struct {
	Addr         string
	BodyLimit    int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

type Postgres struct {
	URL            string
	MaxConns       int32
	MigrateOnStart bool
}

type S3 struct {
	Endpoint  string
	AccessKey string
	SecretKey string
	Bucket    string
	UseSSL    bool
	// Presigned URL TTLs.
	PresignPutTTL time.Duration
	PresignGetTTL time.Duration
}

type OCR struct {
	BaseURL string
	Timeout time.Duration
	// Backend selects the primary recognizer: "paddle" (default, real
	// service) or "devmock" (CI/dev fixture). The tesseract fallback is
	// always wired on the same baseURL's /predict-tesseract route.
	Backend string
}

type LLM struct {
	BaseURL string // any OpenAI-compatible server: vLLM, Ollama, dev mock
	Model   string
	APIKey  string
	Timeout time.Duration
}

type Worker struct {
	Concurrency    int
	OCRConcurrency int
	LLMConcurrency int
	PollInterval   time.Duration
	MaxAttempts    int
	// ListenEnabled turns on LISTEN/NOTIFY wake-ups; ListenFallback is the slow
	// poll interval while LISTEN is healthy (0 = queue default); ListenDSN is a
	// direct PostgreSQL URL for the LISTEN connection (needed behind PgBouncer
	// in transaction mode; empty = reuse DATABASE_URL).
	ListenEnabled  bool
	ListenFallback time.Duration
	ListenDSN      string
}

// ConcurrencyFor returns the per-kind worker concurrency: OCR_* for OCR
// modes, LLM_* for LLM modes, else the shared default. Zero/negative
// per-kind values fall back to Concurrency.
func (w Worker) ConcurrencyFor(kind string) int {
	switch kind {
	case "ocr":
		if w.OCRConcurrency > 0 {
			return w.OCRConcurrency
		}
	case "llm":
		if w.LLMConcurrency > 0 {
			return w.LLMConcurrency
		}
	}
	if w.Concurrency > 0 {
		return w.Concurrency
	}
	return 4
}

type Review struct {
	ConfidenceThreshold float64
}

// Extract tunes the LLM extraction stage (improvement plan B4, C2).
type Extract struct {
	// ChunkConcurrency bounds parallel chunk LLM calls per document.
	ChunkConcurrency int
	// MergeClassify enables one combined classify+extract LLM call for
	// documents that fit one chunk (off until the golden set confirms it).
	MergeClassify bool
	// GroundingMinRatio is the fuzzy quote-grounding similarity in (0, 1].
	GroundingMinRatio float64
	// CalibrationFile is a thresholds.yaml whose `calibration:` section
	// (cmd/calibrate) drives calibrated routing; empty disables it.
	CalibrationFile string
	// RegistryCrossCheck compares extracted values with the registry case
	// row (bonus on agreement, registry_mismatch reason on disagreement).
	RegistryCrossCheck bool
	// RegistryBonus is the confidence added to agreeing fields (0, 1].
	RegistryBonus float64
}

// Auth holds JWT + refresh session settings (B1 identity).
type Auth struct {
	PrivateKeyPath string
	KID            string
	AccessTTL      time.Duration
	RefreshTTL     time.Duration
}

// LDAP holds directory-auth settings; disabled unless Enabled.
type LDAP struct {
	Enabled       bool
	Addr          string
	BaseDN        string
	BindDN        string
	BindPassword  string
	UserFilter    string
	GroupRoleMap  map[string]string
	RawGroupRoles string
}

// Upload holds multipart/presigned upload caps.
type Upload struct {
	MaxFileBytes   int64
	MaxFilesPerReq int
	AllowedTypes   []string
	MaxBodyBytes   int
}

// Redis holds optional multi-replica fan-out state.
type Redis struct {
	URL string
}

// CORS holds browser cross-origin settings.
type CORS struct {
	AllowedOrigins []string
}

func Load() (Config, error) {
	c := Config{
		Env:      str("APP_ENV", "dev"),
		LogLevel: str("LOG_LEVEL", "info"),
		LogJSON:  boolean("LOG_JSON", false),
		HTTP: HTTP{
			Addr:         str("HTTP_ADDR", ":8080"),
			BodyLimit:    integer("HTTP_BODY_LIMIT_BYTES", 1<<20),
			ReadTimeout:  duration("HTTP_READ_TIMEOUT", 15*time.Second),
			WriteTimeout: duration("HTTP_WRITE_TIMEOUT", 30*time.Second),
		},
		Postgres: Postgres{
			URL:            str("DATABASE_URL", ""),
			MaxConns:       int32(integer("DATABASE_MAX_CONNS", 10)),
			MigrateOnStart: boolean("DATABASE_MIGRATE_ON_START", true),
		},
		S3: S3{
			Endpoint:      str("S3_ENDPOINT", "localhost:9000"),
			AccessKey:     str("S3_ACCESS_KEY", ""),
			SecretKey:     str("S3_SECRET_KEY", ""),
			Bucket:        str("S3_BUCKET", "docarchive"),
			UseSSL:        boolean("S3_USE_SSL", false),
			PresignPutTTL: duration("S3_PRESIGN_UPLOAD_TTL", 30*time.Minute),
			PresignGetTTL: duration("S3_PRESIGN_DOWNLOAD_TTL", 15*time.Minute),
		},
		OCR: OCR{
			BaseURL: str("OCR_BASE_URL", "http://localhost:8090"),
			Timeout: duration("OCR_TIMEOUT", 5*time.Minute),
			Backend: str("OCR_BACKEND", "paddle"),
		},
		LLM: LLM{
			BaseURL: str("LLM_BASE_URL", "http://localhost:8090/v1"),
			Model:   str("LLM_MODEL", "mock"),
			APIKey:  str("LLM_API_KEY", ""),
			Timeout: duration("LLM_TIMEOUT", 3*time.Minute),
		},
		Worker: Worker{
			Concurrency:    integer("WORKER_CONCURRENCY", 4),
			OCRConcurrency: integer("OCR_CONCURRENCY", 0),
			LLMConcurrency: integer("LLM_CONCURRENCY", 0),
			PollInterval:   duration("WORKER_POLL_INTERVAL", time.Second),
			MaxAttempts:    integer("WORKER_MAX_ATTEMPTS", 5),
			ListenEnabled:  boolean("QUEUE_LISTEN", true),
			ListenFallback: duration("QUEUE_LISTEN_FALLBACK", 0),
			ListenDSN:      str("QUEUE_LISTEN_DSN", ""),
		},
		Review: Review{
			ConfidenceThreshold: float("REVIEW_CONFIDENCE_THRESHOLD", 0.85),
		},
		Extract: Extract{
			ChunkConcurrency:   integer("EXTRACT_CHUNK_CONCURRENCY", 4),
			MergeClassify:      boolean("EXTRACT_MERGE_CLASSIFY", false),
			GroundingMinRatio:  float("EXTRACT_GROUNDING_MIN_RATIO", 0.9),
			CalibrationFile:    str("EXTRACT_CALIBRATION_FILE", ""),
			RegistryCrossCheck: boolean("EXTRACT_REGISTRY_CROSSCHECK", true),
			RegistryBonus:      float("EXTRACT_REGISTRY_BONUS", 0.05),
		},
		Auth: Auth{
			PrivateKeyPath: str("JWT_PRIVATE_KEY_PATH", ""),
			KID:            str("JWT_KID", "2026-11"),
			AccessTTL:      duration("AUTH_ACCESS_TTL", 15*time.Minute),
			RefreshTTL:     duration("AUTH_REFRESH_TTL", 168*time.Hour),
		},
		LDAP: LDAP{
			Enabled:       boolean("LDAP_ENABLED", false),
			Addr:          str("LDAP_ADDR", ""),
			BaseDN:        str("LDAP_BASE_DN", ""),
			BindDN:        str("LDAP_BIND_DN", ""),
			BindPassword:  str("LDAP_BIND_PASSWORD", ""),
			UserFilter:    str("LDAP_USER_FILTER", "(uid=%s)"),
			RawGroupRoles: str("LDAP_GROUP_ROLE_MAP_JSON", ""),
		},
		Upload: Upload{
			MaxFileBytes:   int64FromEnv("MAX_FILE_BYTES", 209715200),
			MaxFilesPerReq: integer("MAX_FILES_PER_REQUEST", 500),
			AllowedTypes:   csvList("ALLOWED_CONTENT_TYPES", "application/pdf,image/jpeg,image/png,image/tiff"),
			MaxBodyBytes:   integer("MAX_BODY_BYTES", 1<<20),
		},
		Redis: Redis{
			URL: str("REDIS_URL", ""),
		},
		CORS: CORS{
			AllowedOrigins: csvList("CORS_ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:5170"),
		},
	}
	if raw := str("LDAP_GROUP_ROLE_MAP_JSON", ""); raw != "" {
		c.LDAP.GroupRoleMap = parseGroupRoleMap(raw)
	}
	if c.Postgres.URL == "" {
		return c, fmt.Errorf("config: DATABASE_URL is required")
	}
	return c, nil
}

func str(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func integer(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func float(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil {
		return v
	}
	return def
}

func boolean(key string, def bool) bool {
	if v, err := strconv.ParseBool(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func duration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func int64FromEnv(key string, def int64) int64 {
	if v, err := strconv.ParseInt(os.Getenv(key), 10, 64); err == nil {
		return v
	}
	return def
}

func csvList(key, def string) []string {
	raw := str(key, def)
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func parseGroupRoleMap(raw string) map[string]string {
	out := map[string]string{}
	for _, pair := range splitGroupPairs(raw) {
		kv := strings.SplitN(pair, ":", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.Trim(strings.TrimSpace(kv[0]), `"'`)
		v := strings.Trim(strings.TrimSpace(kv[1]), `"'`)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// splitGroupPairs splits a flat "k:v,k:v" mapping without pulling in encoding/json.
func splitGroupPairs(raw string) []string {
	return strings.Split(strings.Trim(raw, "{} "), ",")
}
