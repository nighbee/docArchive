package infrastructure

import (
	"strings"
	"testing"
)

func TestArgon2RoundTrip(t *testing.T) {
	h := Argon2Hasher{}
	hash, err := h.Hash("correct horse battery staple")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("PHC prefix missing: %q", hash)
	}
	if !h.Verify("correct horse battery staple", hash) {
		t.Fatal("correct password must verify")
	}
}

func TestArgon2WrongPassword(t *testing.T) {
	h := Argon2Hasher{}
	hash, err := h.Hash("secret-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"", "secret-2", "SECRET-1", "secret-1 "} {
		if h.Verify(wrong, hash) {
			t.Fatalf("wrong password %q must not verify", wrong)
		}
	}
}

func TestArgon2SaltsDiffer(t *testing.T) {
	h := Argon2Hasher{}
	a, err := h.Hash("same-password")
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.Hash("same-password")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("random salts must produce different hashes")
	}
	// Both still verify.
	if !h.Verify("same-password", a) || !h.Verify("same-password", b) {
		t.Fatal("both hashes must verify")
	}
}

func TestArgon2MalformedPHC(t *testing.T) {
	h := Argon2Hasher{}
	for name, bad := range map[string]string{
		"empty":          "",
		"not phc":        "plaintext",
		"wrong scheme":   "$bcrypt$v=19$m=1,t=1,p=1$c2FsdA$aGFzaA",
		"short segments": "$argon2id$v=19",
		"bad params":     "$argon2id$nope$c2FsdA$aGFzaA$extra",
		"bad salt b64":   "$argon2id$v=19$m=65536,t=3,p=2$!!!$aGFzaA",
		"bad hash b64":   "$argon2id$v=19$m=65536,t=3,p=2$c2FsdA$!!!",
		"truncated":      "$argon2id$v=19$m=65536,t=3,p=2$c2FsdA",
	} {
		if h.Verify("anything", bad) {
			t.Errorf("%s must not verify", name)
		}
	}
}
