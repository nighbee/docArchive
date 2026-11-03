// Command webhook-receiver is a minimal stub for webhook integration tests
// and customer onboarding.
//
// It verifies the X-Signature header (sha256=HMAC(secret, body), secret
// from WEBHOOK_SECRET), appends every delivery to deliveries.jsonl, and
// serves counts per event type on GET /stats.
//
// Usage:
//
//	WEBHOOK_SECRET=topsecret go run ./cmd/webhook-receiver
//	curl -X POST localhost:8931/hook -H 'Content-Type: application/json' \
//	  -H "X-Signature: sha256=<hmac>" -d '{"id":"e1","type":"case.indexed"}'
//	curl localhost:8931/stats
//
// One-pager: run receiver, register http://localhost:8931/hook as a webhook
// URL (admin), trigger an event, confirm the delivery appears in
// deliveries.jsonl and the /stats counter increments; rotate the secret by
// restarting with a new WEBHOOK_SECRET value.
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
)

func main() {
	secret := os.Getenv("WEBHOOK_SECRET")
	if secret == "" {
		log.Fatal("WEBHOOK_SECRET is required")
	}
	r := &receiver{secret: secret, path: env("DELIVERIES_PATH", "deliveries.jsonl")}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook", r.hook)
	mux.HandleFunc("GET /stats", r.stats)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	addr := env("ADDR", ":8931")
	log.Printf("webhook-receiver listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}

type receiver struct {
	secret string
	path   string
	mu     sync.Mutex
	counts map[string]int
}

func (r *receiver) hook(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(io.LimitReader(req.Body, 1<<20))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	got := strings.TrimSpace(strings.TrimPrefix(req.Header.Get("X-Signature"), "sha256="))
	if !verifyHMAC(r.secret, body, got) {
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	typ, _ := payload["type"].(string)
	if typ == "" {
		typ = "unknown"
	}
	r.mu.Lock()
	if r.counts == nil {
		r.counts = map[string]int{}
	}
	r.counts[typ]++
	f, err := os.OpenFile(r.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.Write(append(body, '\n'))
		_ = f.Close()
	}
	r.mu.Unlock()
	if err != nil {
		http.Error(w, "store delivery", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (r *receiver) stats(w http.ResponseWriter, _ *http.Request) {
	r.mu.Lock()
	out := map[string]int{}
	for k, v := range r.counts {
		out[k] = v
	}
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func verifyHMAC(secret string, body []byte, got string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(got)), []byte(want))
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
