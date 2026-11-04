package domain

import (
	"strings"
	"testing"
)

// --- TDD: webhook validation + HMAC edges (TC-SEC-12) ---

func TestNewWebhookValidation(t *testing.T) {
	good := NewWebhookInput{
		URL:    "https://sed.internal/hooks/docai",
		Events: []string{"case.indexed", "batch.completed"},
		Secret: "whsec_1234567890abcdef",
	}
	if _, _, err := NewWebhook(good, true); err != nil {
		t.Fatalf("valid webhook rejected: %v", err)
	}
	tests := []struct {
		name   string
		mut    func(*NewWebhookInput)
		isProd bool
	}{
		{"empty url", func(i *NewWebhookInput) { i.URL = "" }, true},
		{"relative url", func(i *NewWebhookInput) { i.URL = "/hooks"; }, true},
		{"ftp scheme", func(i *NewWebhookInput) { i.URL = "ftp://x/y" }, true},
		{"http in prod rejected", func(i *NewWebhookInput) { i.URL = "http://10.0.0.5/hook" }, true},
		{"no events", func(i *NewWebhookInput) { i.Events = nil }, true},
		{"unknown event", func(i *NewWebhookInput) { i.Events = []string{"nope"} }, true},
		{"short secret", func(i *NewWebhookInput) { i.Secret = "short" }, true},
		{"empty secret", func(i *NewWebhookInput) { i.Secret = "" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := good
			tt.mut(&in)
			if _, _, err := NewWebhook(in, tt.isProd); err == nil {
				t.Fatal("want validation error")
			}
		})
	}
	// Dev allows plain http loopback (devmock receiver).
	dev := good
	dev.URL = "http://localhost:8931/hook"
	if _, _, err := NewWebhook(dev, false); err != nil {
		t.Fatalf("dev http must be allowed: %v", err)
	}
}

func TestWebhookEventDedup(t *testing.T) {
	in := NewWebhookInput{
		URL: "https://x/hooks", Secret: strings.Repeat("s", 16),
		Events: []string{"case.indexed", "case.indexed", "export.ready"},
	}
	w, _, err := NewWebhook(in, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Events) != 2 {
		t.Fatalf("events must dedup: %v", w.Events)
	}
	if !w.Wants("case.indexed") || w.Wants("batch.completed") {
		t.Fatalf("Wants broken: %v", w.Events)
	}
}

func TestHMACSignVerify(t *testing.T) {
	secret := "whsec_1234567890abcdef"
	body := []byte(`{"id":"evt_1","type":"case.indexed"}`)
	sig := Sign(secret, body)
	if !VerifySignature(secret, body, sig) {
		t.Fatal("self-verify must pass")
	}
	if !VerifySignature(secret, body, strings.ToUpper(sig)) {
		t.Fatal("uppercase hex must verify (case-insensitive)")
	}
	if !VerifySignature(secret, body, "  "+sig+"  ") {
		t.Fatal("padded signature must verify (trimmed)")
	}
	if VerifySignature(secret, body, sig+"00") {
		t.Fatal("wrong signature must fail")
	}
	tampered := []byte(`{"id":"evt_1","type":"case.indexed","extra":1}`)
	if VerifySignature(secret, tampered, sig) {
		t.Fatal("tampered body must fail (TC-SEC-12)")
	}
	if VerifySignature("other-secret-12345678", body, sig) {
		t.Fatal("wrong secret must fail")
	}
}
