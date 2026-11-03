// Package hub is the in-process SSE hub: typed domain events, a 15-minute
// replay ring, single-use stream tickets, and per-subscriber fan-out.
//
// Layer: domain + application combined (no infrastructure imports). It lives
// in a subpackage so the HTTP transport (transport/http) can import it
// without a parent-package cycle. Multi-replica fan-out via Redis pub/sub is
// a documented future step: when REDIS_URL is set the API logs once and
// keeps the in-memory hub (see TicketStore).
package hub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// Event types emitted across the pipeline. They match api/openapi.yaml
// EventType plus batch.progress (throttled, SSE-only: the openapi EventType
// enum predates it; webhooks accept the same superset so progress can be
// subscribed, while contract validation still passes for the spec five).
const (
	TypeDocumentStatusChanged = "document.status_changed"
	TypeReviewTaskCreated     = "review_task.created"
	TypeCaseIndexed           = "case.indexed"
	TypeBatchProgress         = "batch.progress"
	TypeBatchCompleted        = "batch.completed"
	TypeExportReady           = "export.ready"
)

// KnownTypes lists every type Emit accepts (webhook subscription allowlist
// is narrower — see WebhookTypes).
var KnownTypes = []string{
	TypeDocumentStatusChanged,
	TypeReviewTaskCreated,
	TypeCaseIndexed,
	TypeBatchProgress,
	TypeBatchCompleted,
	TypeExportReady,
}

// WebhookTypes is the openapi EventType enum: the only types a webhook may
// subscribe to. batch.progress is SSE-only (throttled progress ticks are not
// part of the webhook contract), so deliveries always validate against the
// spec enum.
var WebhookTypes = []string{
	TypeDocumentStatusChanged,
	TypeReviewTaskCreated,
	TypeCaseIndexed,
	TypeBatchCompleted,
	TypeExportReady,
}

// ValidType reports whether t is a known event type.
func ValidType(t string) bool {
	for _, k := range KnownTypes {
		if k == t {
			return true
		}
	}
	return false
}

// ValidWebhookType reports whether t may be subscribed by a webhook.
func ValidWebhookType(t string) bool {
	for _, k := range WebhookTypes {
		if k == t {
			return true
		}
	}
	return false
}

// Event is one broadcast message. Data must never contain file bytes or OCR
// text (admin subscribers receive the same payloads, stripped of restricted
// keys by ForRole — see below). IDs are monotonic for Last-Event-ID resume.
type Event struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	CreatedAt time.Time      `json:"created_at"`
	Data      map[string]any `json:"data"`
}

var globalSeq int64

// NewEvent builds an event with a unique monotonic ID.
func NewEvent(typ string, data map[string]any) Event {
	seq := atomic.AddInt64(&globalSeq, 1)
	if data == nil {
		data = map[string]any{}
	}
	return Event{
		ID:        fmt.Sprintf("%d-%d", time.Now().UnixNano(), seq),
		Type:      typ,
		CreatedAt: time.Now().UTC(),
		Data:      data,
	}
}

// restrictedKeys are stripped for admin subscribers. Admins (no
// documents:read scope) must never see document content: file bytes, OCR
// text, or presigned image/download URLs. Registry field values stay — they
// are registry data, not file content (spec §13.1 rationale; B4 enforces the
// same rule at the service layer for direct reads).
var restrictedKeys = []string{
	"ocr_text", "ocr_lines", "image_url", "download_url",
	"file_bytes", "content", "pages",
}

// ForRole returns the event view for a subscriber role. Admins get a copy
// with restricted keys removed; every other role gets the event unchanged.
func (e Event) ForRole(role string) Event {
	if role != "admin" {
		return e
	}
	if len(e.Data) == 0 {
		return e
	}
	needsStrip := false
	for _, k := range restrictedKeys {
		if _, ok := e.Data[k]; ok {
			needsStrip = true
			break
		}
	}
	if !needsStrip {
		return e
	}
	data := make(map[string]any, len(e.Data))
	for k, v := range e.Data {
		data[k] = v
	}
	for _, k := range restrictedKeys {
		delete(data, k)
	}
	e.Data = data
	return e
}

// subscription is one SSE stream reader.
type subscription struct {
	ch   chan Event
	role string
}

// Hub is the in-process pub/sub + replay ring.
//
//   - Publish is non-blocking: slow subscribers drop (buffered channel;
//     SSE loop drains continuously, so drops only happen on dead peers).
//   - Ring keeps the last 1000 events (or 15 minutes, whichever is smaller)
//     for Last-Event-ID resume.
//   - batch.progress is throttled hub-side: at most one emission per batch
//     per second; intermediate updates are coalesced (latest wins is
//     approximated by dropping — the next tick re-emits fresh progress).
type Hub struct {
	mu sync.RWMutex

	subs map[*subscription]struct{}

	ring     []Event
	ringCap  int
	ringTTL  time.Duration
	ringMu   sync.Mutex
	byID     map[string]int // event ID -> ring index (best effort)

	batchMu   sync.Mutex
	batchLast map[string]time.Time

	// now is overridden in tests.
	now func() time.Time
}

// NewHub builds an empty hub. ringCap 1000 and ringTTL 15min match the spec.
func NewHub() *Hub {
	return &Hub{
		subs:      map[*subscription]struct{}{},
		ringCap:   1000,
		ringTTL:   15 * time.Minute,
		byID:      map[string]int{},
		batchLast: map[string]time.Time{},
		now:       time.Now,
	}
}

// DefaultHub is the process singleton wired in internal/app. Tests replace
// it via SetDefaultHub and restore afterwards.
var (
	defaultMu  sync.RWMutex
	DefaultHub = NewHub()
)

// SetDefaultHub swaps the process singleton (tests only) and returns a
// restore function.
func SetDefaultHub(h *Hub) (restore func()) {
	defaultMu.Lock()
	prev := DefaultHub
	DefaultHub = h
	defaultMu.Unlock()
	return func() {
		defaultMu.Lock()
		DefaultHub = prev
		defaultMu.Unlock()
	}
}

// Emit publishes a typed event to all subscribers and the replay ring.
// Unknown types are dropped (defensive: callers must use the constants).
// batch.progress faster than 1/s per batch is coalesced (dropped here; the
// next progress tick re-emits).
func (h *Hub) Emit(ctx context.Context, typ string, data map[string]any) {
	if !ValidType(typ) {
		return
	}
	if typ == TypeBatchProgress {
		batchID, _ := data["batch_id"].(string)
		if batchID != "" {
			h.batchMu.Lock()
			last, ok := h.batchLast[batchID]
			now := h.now()
			if ok && now.Sub(last) < time.Second {
				h.batchMu.Unlock()
				return
			}
			h.batchLast[batchID] = now
			h.batchMu.Unlock()
		}
	}
	h.EmitEvent(NewEvent(typ, data))
	_ = ctx
}

// EmitEvent publishes a prebuilt event (tests, replay seeding).
func (h *Hub) EmitEvent(e Event) {
	h.appendRing(e)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for sub := range h.subs {
		ev := e.ForRole(sub.role)
		select {
		case sub.ch <- ev:
		default:
			// Slow/dead subscriber: drop rather than block the pipeline.
		}
	}
}

// Subscribe registers a stream reader. resumeAfterID replays ring events
// after that ID (Last-Event-ID); unknown IDs replay nothing (fresh stream).
// The returned channel is closed on Unsubscribe. Buffer 64 absorbs bursts.
func (h *Hub) Subscribe(role, resumeAfterID string) (ch <-chan Event, unsubscribe func(), replay []Event) {
	sub := &subscription{ch: make(chan Event, 64), role: role}
	h.mu.Lock()
	h.subs[sub] = struct{}{}
	h.mu.Unlock()

	if resumeAfterID != "" {
		replay = h.replayAfter(resumeAfterID, role)
	}
	return sub.ch, func() {
		h.mu.Lock()
		delete(h.subs, sub)
		h.mu.Unlock()
	}, replay
}

// SubscriberCount reports live streams (metrics/tests).
func (h *Hub) SubscriberCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

func (h *Hub) appendRing(e Event) {
	h.ringMu.Lock()
	defer h.ringMu.Unlock()
	cutoff := h.now().Add(-h.ringTTL)
	kept := h.ring[:0]
	for _, old := range h.ring {
		if old.CreatedAt.After(cutoff) {
			kept = append(kept, old)
		}
	}
	h.ring = append(kept, e)
	if len(h.ring) > h.ringCap {
		h.ring = append([]Event(nil), h.ring[len(h.ring)-h.ringCap:]...)
	}
	// Rebuild the id index; the ring is small (<=1000).
	h.byID = map[string]int{}
	for i, ev := range h.ring {
		h.byID[ev.ID] = i
	}
}

func (h *Hub) replayAfter(id, role string) []Event {
	h.ringMu.Lock()
	defer h.ringMu.Unlock()
	idx, ok := h.byID[id]
	if !ok {
		return nil
	}
	out := make([]Event, 0, len(h.ring)-idx-1)
	for _, e := range h.ring[idx+1:] {
		out = append(out, e.ForRole(role))
	}
	return out
}

// Emit publishes on the process singleton (services call this; no Hub
// plumbing through every use case).
func Emit(ctx context.Context, typ string, data map[string]any) {
	defaultMu.RLock()
	h := DefaultHub
	defaultMu.RUnlock()
	h.Emit(ctx, typ, data)
}

// Ticket is a single-use SSE credential minted over an authenticated call so
// the JWT never appears in the event-stream URL (or proxy logs).
type Ticket struct {
	Token     string
	UserID    uuid.UUID
	Role      string
	ExpiresAt time.Time
}

// TicketStore mints and burns single-use tickets.
//
// Redis note: when REDIS_URL is set the API logs once at startup and keeps
// this in-memory store. Multi-replica fan-out (shared tickets + Redis
// pub/sub for the hub) is the documented next step when api.replicas > 1;
// single-node keeps zero external dependencies.
type TicketStore struct {
	mu      sync.Mutex
	tickets map[string]Ticket
	ttl     time.Duration
	now     func() time.Time
}

// NewTicketStore builds a store with 30s ticket TTL per spec.
func NewTicketStore() *TicketStore {
	return &TicketStore{tickets: map[string]Ticket{}, ttl: 30 * time.Second, now: time.Now}
}

// Mint creates a single-use 256-bit ticket for (user, role).
func (s *TicketStore) Mint(userID uuid.UUID, role string) Ticket {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		// rand.Read only fails on a broken runtime; fall back to UUID bytes.
		u := uuid.New()
		copy(entropy[:], u[:])
	}
	t := Ticket{
		Token:     base64.RawURLEncoding.EncodeToString(entropy[:]),
		UserID:    userID,
		Role:      role,
		ExpiresAt: s.now().Add(s.ttl),
	}
	s.mu.Lock()
	s.purgeLocked()
	s.tickets[t.Token] = t
	s.mu.Unlock()
	return t
}

// Consume burns a ticket: valid only once and only before expiry.
func (s *TicketStore) Consume(token string) (Ticket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	t, ok := s.tickets[token]
	if !ok {
		return Ticket{}, false
	}
	delete(s.tickets, token)
	if !s.now().Before(t.ExpiresAt) {
		return Ticket{}, false
	}
	return t, true
}

func (s *TicketStore) purgeLocked() {
	for k, t := range s.tickets {
		if !s.now().Before(t.ExpiresAt) {
			delete(s.tickets, k)
		}
	}
}
