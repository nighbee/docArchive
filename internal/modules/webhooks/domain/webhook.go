// Package domain holds the webhook entities and HMAC helpers. It depends on
// stdlib + kernel only; delivery lives in the dispatcher (application).
package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/events/hub"
)

// Webhook is a subscriber endpoint: POST {id,type,created_at,data} JSON with
// an X-Signature HMAC header on every matching hub event.
type Webhook struct {
	ID                 uuid.UUID
	URL                string
	Events             []string
	CreatedBy          uuid.UUID
	CreatedAt          time.Time
	LastDeliveryStatus *int
}

// MinSecretLen is the spec floor for webhook secrets (16 chars).
const MinSecretLen = 16

// NewWebhookInput carries the openapi createWebhook body.
type NewWebhookInput struct {
	URL       string
	Events    []string
	Secret    string
	CreatedBy uuid.UUID
}

// NewWebhook validates the subscription. isProd gates http URLs: plain http
// is allowed only when Env != prod (local devmock receivers); prod requires
// https. Events must be a non-empty subset of the hub's known types.
func NewWebhook(in NewWebhookInput, isProd bool) (*Webhook, []string, error) {
	var errs []kernel.FieldError

	trimmed := strings.TrimSpace(in.URL)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, kernel.FieldError{Field: "url", Code: "format", Message: "url must be an absolute URI"})
	} else {
		switch strings.ToLower(u.Scheme) {
		case "https":
		case "http":
			if isProd {
				errs = append(errs, kernel.FieldError{Field: "url", Code: "scheme", Message: "http is allowed only outside prod"})
			}
		default:
			errs = append(errs, kernel.FieldError{Field: "url", Code: "scheme", Message: "url must be https (http only outside prod)"})
		}
	}

	if len(in.Events) == 0 {
		errs = append(errs, kernel.FieldError{Field: "events", Code: "required", Message: "at least one event type is required"})
	} else {
		for _, t := range in.Events {
			if !hub.ValidWebhookType(t) {
				errs = append(errs, kernel.FieldError{Field: "events", Code: "enum", Message: "unknown event type: " + t})
				break
			}
		}
	}

	if len(in.Secret) < MinSecretLen {
		errs = append(errs, kernel.FieldError{Field: "secret", Code: "length", Message: "secret must be at least 16 characters"})
	}

	if len(errs) > 0 {
		return nil, nil, &kernel.ValidationError{Detail: "invalid webhook", Fields: errs}
	}

	dedup := map[string]bool{}
	evts := make([]string, 0, len(in.Events))
	for _, t := range in.Events {
		if !dedup[t] {
			dedup[t] = true
			evts = append(evts, t)
		}
	}

	secret := in.Secret
	return &Webhook{
		ID: uuid.New(), URL: trimmed, Events: evts,
		CreatedBy: in.CreatedBy, CreatedAt: time.Now().UTC(),
	}, []string{secret}, nil
}

// Wants reports whether the webhook subscribes to typ.
func (w *Webhook) Wants(typ string) bool {
	for _, t := range w.Events {
		if t == typ {
			return true
		}
	}
	return false
}

// Sign computes X-Signature: lowercase hex HMAC-SHA256(secret, body).
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature checks the receiver-side HMAC (constant-time compare).
func VerifySignature(secret string, body []byte, got string) bool {
	want := Sign(secret, body)
	return hmac.Equal([]byte(strings.ToLower(strings.TrimSpace(got))), []byte(want))
}
