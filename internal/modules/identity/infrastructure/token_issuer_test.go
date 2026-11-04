package infrastructure

import (
	"encoding/base64"
	"encoding/json"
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

// --- Extensions: kid rotation, empty scopes, TTL accuracy ---

func TestKidRotationBothVerifyOwn(t *testing.T) {
	oldIss, err := NewEd25519Issuer("", "kid-old")
	if err != nil {
		t.Fatal(err)
	}
	newIss, err := NewEd25519Issuer("", "kid-new")
	if err != nil {
		t.Fatal(err)
	}
	oldTok, _, err := oldIss.IssueAccess(testUser(), []string{"documents:read"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	newTok, _, err := newIss.IssueAccess(testUser(), []string{"documents:read"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	// Each issuer verifies its own tokens (rotation: both kids accepted).
	if _, _, _, err := oldIss.VerifyAccess(oldTok); err != nil {
		t.Fatalf("old kid must verify own token: %v", err)
	}
	if _, _, _, err := newIss.VerifyAccess(newTok); err != nil {
		t.Fatalf("new kid must verify own token: %v", err)
	}
	// Cross-issuer verification still fails (different keys).
	if _, _, _, err := oldIss.VerifyAccess(newTok); err == nil {
		t.Fatal("cross-key verify must fail after rotation")
	}
	if _, _, _, err := newIss.VerifyAccess(oldTok); err == nil {
		t.Fatal("cross-key verify must fail after rotation")
	}
	// The kid travels in the header so the verifier can pick the key.
	for name, tok := range map[string]string{"old": oldTok, "new": newTok} {
		parts := strings.Split(tok, ".")
		if len(parts) != 3 {
			t.Fatalf("%s token must have 3 segments", name)
		}
		raw, err := base64.RawURLEncoding.DecodeString(parts[0])
		if err != nil {
			t.Fatal(err)
		}
		var hdr struct {
			Alg string `json:"alg"`
			Kid string `json:"kid"`
		}
		if err := json.Unmarshal(raw, &hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Kid == "" {
			t.Fatalf("%s header must carry kid", name)
		}
	}
}

func TestEmptyScopesRoundTrip(t *testing.T) {
	iss, err := NewEd25519Issuer("", "k")
	if err != nil {
		t.Fatal(err)
	}
	for _, scopes := range [][]string{nil, {}} {
		tok, _, err := iss.IssueAccess(testUser(), scopes, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		_, _, got, err := iss.VerifyAccess(tok)
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("empty scopes must round-trip empty, got %v", got)
		}
	}
}

func TestTTLSSecondsAccuracy(t *testing.T) {
	iss, err := NewEd25519Issuer("", "k")
	if err != nil {
		t.Fatal(err)
	}
	for _, ttl := range []time.Duration{time.Second, 90 * time.Second, 15 * time.Minute, 24 * time.Hour} {
		_, secs, err := iss.IssueAccess(testUser(), nil, ttl)
		if err != nil {
			t.Fatal(err)
		}
		if secs != int64(ttl.Seconds()) {
			t.Fatalf("ttl %v: expires_in = %d, want %d", ttl, secs, int64(ttl.Seconds()))
		}
	}
}
