package infrastructure

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/identity/domain"
)

// --- TDD: JWT lifecycle edges (TC-SEC-04: expired/forged/alg:none) ---

func testUser() *domain.User {
	return &domain.User{ID: uuid.New(), Login: "op", Role: domain.RoleOperator}
}

func TestIssueVerifyRoundTrip(t *testing.T) {
	iss, err := NewEd25519Issuer("", "test-kid")
	if err != nil {
		t.Fatal(err)
	}
	tok, secs, err := iss.IssueAccess(testUser(), []string{"documents:read"}, 15*time.Minute)
	if err != nil || secs != 900 {
		t.Fatalf("issue: %v %d", err, secs)
	}
	if got := strings.Count(tok, "."); got != 2 {
		t.Fatalf("JWT must have 3 segments, got %d dots", got)
	}
	id, role, scopes, err := iss.VerifyAccess(tok)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if role != domain.RoleOperator || len(scopes) != 1 || scopes[0] != "documents:read" {
		t.Fatalf("claims lost: %v %v", role, scopes)
	}
	_ = id
}

func TestExpiredTokenRejected(t *testing.T) {
	iss, _ := NewEd25519Issuer("", "k")
	user := testUser()
	tok, _, err := iss.IssueAccess(user, nil, -time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := iss.VerifyAccess(tok); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired token must fail with expired, got %v", err)
	}
}

func TestTamperedTokenRejected(t *testing.T) {
	iss, _ := NewEd25519Issuer("", "k")
	tok, _, _ := iss.IssueAccess(testUser(), nil, time.Minute)
	parts := strings.Split(tok, ".")
	// Flip a bit in the claims segment: signature must fail.
	claims := parts[1]
	flipped := claims[:len(claims)-1] + "A"
	bad := parts[0] + "." + flipped + "." + parts[2]
	if _, _, _, err := iss.VerifyAccess(bad); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("tampered claims must fail signature, got %v", err)
	}
	// Role escalation attempt: different issuer key must fail.
	other, _ := NewEd25519Issuer("", "k")
	if _, _, _, err := other.VerifyAccess(tok); err == nil {
		t.Fatal("cross-key verify must fail")
	}
}

func TestMalformedTokensRejected(t *testing.T) {
	iss, _ := NewEd25519Issuer("", "k")
	for name, tok := range map[string]string{
		"empty":        "",
		"one segment":  "abc",
		"two segments": "a.b",
		"four parts":   "a.b.c.d",
		"bad b64 sig":  "a.b.!!!",
		"bad b64 body": "a.!!!.c29tZXNpZw",
		"none alg":     "eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIn0.",
	} {
		if _, _, _, err := iss.VerifyAccess(tok); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestKeyFileLoading(t *testing.T) {
	// Missing file errors, ephemeral key works.
	if _, err := NewEd25519Issuer("/nonexistent/key", "k"); err == nil {
		t.Fatal("missing key file must error")
	}
	iss, err := NewEd25519Issuer("", "")
	if err != nil || iss.Public() == nil {
		t.Fatalf("ephemeral issuer broken: %v", err)
	}
}
