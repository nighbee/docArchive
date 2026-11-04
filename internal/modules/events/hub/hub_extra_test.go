// Package hub extra tests: batch.progress throttling, ring cap trimming,
// TTL eviction, ForRole admin stripping and replay with roles — all
// in-memory (no network, no subscribers beyond channels). Event typing and
// tickets live in hub_test.go.
package hub

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func progressData(batchID string) map[string]any {
	return map[string]any{"batch_id": batchID, "pct": 50}
}

// --- batch.progress throttle (max 1/s per batch) ---

func TestBatchProgressThrottle(t *testing.T) {
	h := NewHub()
	cur := time.Now()
	h.now = func() time.Time { return cur }
	ctx := context.Background()

	h.Emit(ctx, TypeBatchProgress, progressData("b1"))
	h.Emit(ctx, TypeBatchProgress, progressData("b1")) // same instant → dropped
	if n := len(h.ring); n != 1 {
		t.Fatalf("second fast emit must drop, ring = %d", n)
	}

	cur = cur.Add(500 * time.Millisecond)
	h.Emit(ctx, TypeBatchProgress, progressData("b1")) // still within 1s → dropped
	if n := len(h.ring); n != 1 {
		t.Fatalf("sub-second emit must drop, ring = %d", n)
	}

	cur = cur.Add(600 * time.Millisecond) // >1s since first
	h.Emit(ctx, TypeBatchProgress, progressData("b1"))
	if n := len(h.ring); n != 2 {
		t.Fatalf("emit after 1s must pass, ring = %d", n)
	}
}

func TestBatchProgressIndependentBatches(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	h.Emit(ctx, TypeBatchProgress, progressData("a"))
	h.Emit(ctx, TypeBatchProgress, progressData("b")) // other batch → passes
	if n := len(h.ring); n != 2 {
		t.Fatalf("different batches must not throttle each other, ring = %d", n)
	}
}

func TestBatchProgressMissingBatchIDPasses(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	tests := []struct {
		name string
		data map[string]any
	}{
		{name: "no key", data: map[string]any{"pct": 1}},
		{name: "non-string", data: map[string]any{"batch_id": 7}},
		{name: "empty", data: map[string]any{"batch_id": ""}},
		{name: "nil data", data: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := len(h.ring)
			h.Emit(ctx, TypeBatchProgress, tt.data)
			h.Emit(ctx, TypeBatchProgress, tt.data)
			if got := len(h.ring) - before; got != 2 {
				t.Fatalf("unkeyed progress must never throttle, added %d", got)
			}
		})
	}
}

func TestNonProgressTypesNeverThrottled(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	data := progressData("same")
	for i := 0; i < 3; i++ {
		h.Emit(ctx, TypeExportReady, data)
	}
	if n := len(h.ring); n != 3 {
		t.Fatalf("non-progress events must never throttle, ring = %d", n)
	}
}

// --- ring cap + TTL ---

func TestRingCapTrimsOldest(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	const total = 1005
	ids := make([]string, 0, total)
	for i := 0; i < total; i++ {
		e := NewEvent(TypeExportReady, map[string]any{"i": i})
		ids = append(ids, e.ID)
		h.EmitEvent(e)
	}
	_ = ctx
	if n := len(h.ring); n != 1000 {
		t.Fatalf("ring = %d, want cap 1000", n)
	}
	if h.ring[0].ID != ids[5] {
		t.Fatal("oldest 5 events must be trimmed")
	}
	// Index rebuilt: first retained ID replays the tail, dropped ID replays nil.
	if got := h.replayAfter(ids[4], ""); got != nil {
		t.Fatalf("trimmed ID must replay nil, got %d", len(got))
	}
	tail := h.replayAfter(h.ring[0].ID, "")
	if len(tail) != 999 {
		t.Fatalf("replay after first retained = %d, want 999", len(tail))
	}
}

func TestRingTTLEvicts(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "old1"})
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "old2"})
	// Jump past the 15-minute TTL: next append must evict both.
	h.now = func() time.Time { return time.Now().Add(time.Hour) }
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "fresh"})
	if n := len(h.ring); n != 1 {
		t.Fatalf("TTL must evict stale events, ring = %d", n)
	}
	if h.ring[0].Data["id"] != "fresh" {
		t.Fatalf("only fresh event must remain: %+v", h.ring[0].Data)
	}
}

// --- ForRole ---

func TestForRoleAdminStripsRestricted(t *testing.T) {
	e := NewEvent(TypeDocumentStatusChanged, map[string]any{
		"ocr_text":     "secret text",
		"ocr_lines":    []string{"a"},
		"image_url":    "https://x/1.png",
		"download_url": "https://x/dl",
		"file_bytes":   "zz",
		"content":      "zz",
		"pages":        3,
		"applicant":    "ТОО Ромашка",
		"case_number":  "CN-1",
	})
	orig := map[string]any{}
	for k, v := range e.Data {
		orig[k] = v
	}
	got := e.ForRole("admin")
	for _, k := range restrictedKeys {
		if _, ok := got.Data[k]; ok {
			t.Fatalf("admin view must strip %q", k)
		}
	}
	if got.Data["applicant"] != "ТОО Ромашка" || got.Data["case_number"] != "CN-1" {
		t.Fatalf("registry data must survive: %+v", got.Data)
	}
	// Original must be untouched (copy, not mutate).
	if len(e.Data) != len(orig) {
		t.Fatal("ForRole must not mutate the original event")
	}
	for k, v := range orig {
		if !reflect.DeepEqual(e.Data[k], v) {
			t.Fatalf("original mutated at %q", k)
		}
	}
}

func TestForRoleTable(t *testing.T) {
	tests := []struct {
		name string
		role string
		data map[string]any
		want map[string]any // exact expected keys
	}{
		{name: "operator passthrough", role: "operator", data: map[string]any{"ocr_text": "t", "a": 1}, want: map[string]any{"ocr_text": "t", "a": 1}},
		{name: "empty role passthrough", role: "", data: map[string]any{"ocr_text": "t"}, want: map[string]any{"ocr_text": "t"}},
		{name: "service passthrough", role: "service", data: map[string]any{"pages": 2}, want: map[string]any{"pages": 2}},
		{name: "admin no restricted passthrough", role: "admin", data: map[string]any{"a": 1}, want: map[string]any{"a": 1}},
		{name: "admin empty data", role: "admin", data: map[string]any{}, want: map[string]any{}},
		{name: "admin nil data", role: "admin", data: nil, want: nil},
		{name: "admin strips content", role: "admin", data: map[string]any{"content": "x", "keep": true}, want: map[string]any{"keep": true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NewEvent(TypeExportReady, tt.data).ForRole(tt.role)
			if len(got.Data) != len(tt.want) {
				t.Fatalf("data = %+v, want %+v", got.Data, tt.want)
			}
			for k, v := range tt.want {
				if got.Data[k] != v {
					t.Fatalf("data[%q] = %v, want %v", k, got.Data[k], v)
				}
			}
		})
	}
}

// --- fan-out + replay with roles ---

func TestFanoutAppliesRole(t *testing.T) {
	h := NewHub()
	adminCh, unsubAdmin, _ := h.Subscribe("admin", "")
	defer unsubAdmin()
	opCh, unsubOp, _ := h.Subscribe("operator", "")
	defer unsubOp()

	h.EmitEvent(NewEvent(TypeDocumentStatusChanged, map[string]any{"ocr_text": "t", "a": 1}))

	select {
	case e := <-adminCh:
		if _, ok := e.Data["ocr_text"]; ok {
			t.Fatal("admin subscriber must not receive ocr_text")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("admin must receive the event")
	}
	select {
	case e := <-opCh:
		if e.Data["ocr_text"] != "t" {
			t.Fatal("operator must receive the full event")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("operator must receive the event")
	}
}

func TestReplayAfterAppliesRole(t *testing.T) {
	h := NewHub()
	ctx := context.Background()
	h.Emit(ctx, TypeDocumentStatusChanged, map[string]any{"ocr_text": "t", "a": 1})
	h.Emit(ctx, TypeExportReady, map[string]any{"id": "2"})
	first := h.ring[0].ID

	_, _, adminReplay := h.Subscribe("admin", first)
	if len(adminReplay) != 1 {
		t.Fatalf("admin replay = %d, want 1", len(adminReplay))
	}
	if _, ok := adminReplay[0].Data["ocr_text"]; ok {
		t.Fatal("admin replay must strip restricted keys")
	}
	_, _, opReplay := h.Subscribe("operator", first)
	if len(opReplay) != 1 || opReplay[0].Data["id"] != "2" {
		t.Fatalf("operator replay wrong: %+v", opReplay)
	}
	_ = ctx
}

func TestReplayAfterUnknownIDNil(t *testing.T) {
	h := NewHub()
	h.Emit(context.Background(), TypeExportReady, map[string]any{"id": "1"})
	if got := h.replayAfter("missing", ""); got != nil {
		t.Fatalf("unknown ID must replay nil, got %d", len(got))
	}
}

// --- singleton + event construction ---

func TestPackageEmitUsesDefaultHub(t *testing.T) {
	h := NewHub()
	restore := SetDefaultHub(h)
	defer restore()
	Emit(context.Background(), TypeExportReady, map[string]any{"id": "via-singleton"})
	if n := len(h.ring); n != 1 {
		t.Fatalf("package Emit must publish on the default hub, ring = %d", n)
	}
}

func TestSetDefaultHubRestores(t *testing.T) {
	before := DefaultHub
	restore := SetDefaultHub(NewHub())
	if DefaultHub == before {
		t.Fatal("SetDefaultHub must swap the singleton")
	}
	restore()
	if DefaultHub != before {
		t.Fatal("restore must put the previous hub back")
	}
}

func TestNewEventShape(t *testing.T) {
	a := NewEvent(TypeExportReady, nil)
	b := NewEvent(TypeExportReady, nil)
	if a.ID == b.ID {
		t.Fatal("event IDs must be unique")
	}
	if a.CreatedAt.IsZero() {
		t.Fatal("CreatedAt must be set")
	}
	if a.Data == nil {
		t.Fatal("nil data must become an empty map")
	}
	if a.Type != TypeExportReady {
		t.Fatalf("type = %q", a.Type)
	}
}
