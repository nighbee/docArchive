// Package contracts is the interface registry: the versioned table of
// every external integration boundary, its owning module, fixture
// directory and SLO. It carries no code — only documentation plus the
// interface IDs as constants so plans, tests and runbooks reference one
// spelling.
//
// Owner module implements the adapter; fixtures live under
// testdata/fixtures/<name>; SLOs are enforced by contract tests or the
// staging sign-off drill (docs/integrations/staging-signoff.md).
//
//	ID     Interface               Owner module   Version          Fixture dir            SLO
//	OCR-1  ocr.Recognizer          ocr            v1               testdata/fixtures/ocr  p95<2s/page
//	LLM-1  llm.ChatCompleter       extraction     v1 (OpenAI chat) testdata/fixtures/llm  p95<30s, JSON-valid>=99%
//	S3-1   storage.BlobStore       platform       S3 SigV4         (minio testcontainer) presign<50ms
//	PG-1   SQL via pgx             platform       postgres:16      migrations/           list p95<100ms
//	LDAP-1 identity.Directory      identity       LDAPv3           (openldap container)  bind p95<500ms
//	WH-1   webhook dispatch+hmac   webhooks       payload v1       (receiver stub)       delivery>=99%
//	XLSX-1 excelize in/out         registry       —               test/testdata/xlsx/    3k rows<=2min
package contracts

// Interface IDs from the integration plan §15. Keep stable: plans, tests
// and runbooks reference these strings.
const (
	// OCR1 is ocr.Recognizer (adapters: paddle, tesseract, mock), v1.
	OCR1 = "OCR-1"
	// LLM1 is llm.ChatCompleter (adapters: vllm, ollama, mock), v1 OpenAI chat.
	LLM1 = "LLM-1"
	// S31 is storage.BlobStore (adapter: minio), S3 SigV4.
	S31 = "S3-1"
	// PG1 is SQL via pgx (postgres:16).
	PG1 = "PG-1"
	// LDAP1 is identity.Directory (adapters: ad/ldap, stub), LDAPv3.
	LDAP1 = "LDAP-1"
	// WH1 is webhook dispatch over HTTP+HMAC, payload v1.
	WH1 = "WH-1"
	// XLSX1 is excelize in/out (registry import/export).
	XLSX1 = "XLSX-1"
)
