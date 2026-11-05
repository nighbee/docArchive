package queue

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func newFakeRunner(conc int, poll time.Duration) *Runner {
	return NewRunner(nil, New(nil, 5), discardLogger(), conc, poll)
}

func eventually(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestWakeHub(t *testing.T) {
	var h wakeHub
	a, b := h.channel(KindOCR), h.channel(KindExtract)
	h.wake(KindOCR)
	select {
	case <-a:
	default:
		t.Fatal("wake must close the kind's channel")
	}
	select {
	case <-b:
		t.Fatal("other kinds must not be woken")
	default:
	}
	// A fresh channel is handed out after a wake (no sticky signal).
	select {
	case <-h.channel(KindOCR):
		t.Fatal("new channel must be open")
	default:
	}
	h.wakeAll()
	select {
	case <-b:
	default:
		t.Fatal("wakeAll must close every channel")
	}
}

func TestEnqueueNotifiesInSameStatement(t *testing.T) {
	q := &fakeQuerier{tag: pgconn.NewCommandTag("SELECT 1")}
	if err := Enqueue(context.Background(), q, KindOCR, map[string]string{}, "d"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(q.sql, "pg_notify('"+NotifyChannel+"'") || !strings.Contains(q.sql, "INSERT INTO jobs") {
		t.Fatalf("Enqueue must insert and pg_notify in one statement: %s", q.sql)
	}
}

func TestIdleWait(t *testing.T) {
	r := newFakeRunner(1, 100*time.Millisecond)
	r.SetListenFallback(10 * time.Second)
	if got := r.idleWait(); got != 100*time.Millisecond {
		t.Fatalf("LISTEN down: want poll interval, got %v", got)
	}
	r.healthy.Store(true)
	if got := r.idleWait(); got != 10*time.Second {
		t.Fatalf("LISTEN healthy: want fallback, got %v", got)
	}
	r.SetListenFallback(10 * time.Millisecond) // shorter than poll: never below poll
	if got := r.idleWait(); got != 100*time.Millisecond {
		t.Fatalf("fallback must not undercut poll interval, got %v", got)
	}
}

// queueFake is an in-memory claim source.
type queueFake struct {
	mu      sync.Mutex
	pending int
	nextID  int64
	sizes   []int
}

func (f *queueFake) add(n int) { f.mu.Lock(); f.pending += n; f.mu.Unlock() }
func (f *queueFake) claim(_ context.Context, kind Kind, _ string, n int) ([]Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sizes = append(f.sizes, n)
	var out []Job
	for len(out) < n && f.pending > 0 {
		f.pending--
		f.nextID++
		out = append(out, Job{ID: f.nextID, Kind: kind})
	}
	return out, nil
}
func (f *queueFake) claimSizes() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.sizes...)
}

func TestDispatchBatchSizeFollowsFreeSlots(t *testing.T) {
	r := newFakeRunner(4, time.Hour)
	r.SetListen(false)
	qf := &queueFake{pending: 10}
	r.claim = qf.claim
	release := make(chan struct{})
	var started, maxRunning, running atomic.Int32
	r.run = func(ctx context.Context, h Handler, job *Job) {
		started.Add(1)
		cur := running.Add(1)
		for {
			m := maxRunning.Load()
			if cur <= m || maxRunning.CompareAndSwap(m, cur) {
				break
			}
		}
		<-release
		running.Add(-1)
	}
	r.Handle(KindOCR, func(context.Context, Job) (Commit, error) { return nil, nil })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = r.Run(ctx); close(done) }()

	eventually(t, 2*time.Second, func() bool { return started.Load() == 4 }, "first batch of 4 must start")
	time.Sleep(30 * time.Millisecond)
	if sizes := qf.claimSizes(); len(sizes) != 1 || sizes[0] != 4 {
		t.Fatalf("first claim must ask for all 4 free slots once, got %v", sizes)
	}
	release <- struct{}{} // free exactly one slot
	eventually(t, 2*time.Second, func() bool { return started.Load() == 5 }, "freed slot must be refilled")
	if sizes := qf.claimSizes(); sizes[1] != 1 {
		t.Fatalf("second claim must be sized to the 1 free slot, got %v", sizes)
	}
	close(release)
	eventually(t, 2*time.Second, func() bool { return started.Load() == 10 }, "all jobs must run")
	if m := maxRunning.Load(); m > 4 {
		t.Fatalf("concurrency exceeded: %d", m)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run must return after cancel")
	}
}

func TestDispatchWakesOnNotifyWithoutPolling(t *testing.T) {
	r := newFakeRunner(2, time.Hour) // polling can never help within the test
	r.SetListen(false)
	qf := &queueFake{}
	r.claim = qf.claim
	var ran atomic.Int32
	r.run = func(context.Context, Handler, *Job) { ran.Add(1) }
	r.Handle(KindOCR, func(context.Context, Job) (Commit, error) { return nil, nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = r.Run(ctx) }()

	eventually(t, time.Second, func() bool { return len(qf.claimSizes()) >= 1 }, "initial claim")
	time.Sleep(20 * time.Millisecond) // dispatcher is now idle
	qf.add(1)
	start := time.Now()
	r.hub.wake(KindOCR)
	eventually(t, time.Second, func() bool { return ran.Load() == 1 }, "notify must wake the idle dispatcher")
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("wake-up took %v", d)
	}
}

func TestDispatchPollsWhenListenDown(t *testing.T) {
	r := newFakeRunner(1, 15*time.Millisecond)
	r.listenFn = func(context.Context, listenSink) error { return errors.New("pgbouncer says no") }
	r.backoffMin, r.backoffMax = time.Millisecond, 5*time.Millisecond
	r.listenDSN = "postgres://unused" // enables the loop although pool is nil
	qf := &queueFake{}
	r.claim = qf.claim
	var ran atomic.Int32
	r.run = func(context.Context, Handler, *Job) { ran.Add(1) }
	r.Handle(KindExtract, func(context.Context, Job) (Commit, error) { return nil, nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	time.Sleep(30 * time.Millisecond)
	qf.add(1)
	eventually(t, time.Second, func() bool { return ran.Load() == 1 }, "polling must still pick the job up")
	if r.healthy.Load() {
		t.Fatal("LISTEN must be reported unhealthy")
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func TestListenLoopReconnectsAndLogsOnce(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	r := newFakeRunner(1, time.Hour)
	r.log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	r.backoffMin, r.backoffMax = time.Millisecond, 4*time.Millisecond
	var attempts atomic.Int32
	r.listenFn = func(ctx context.Context, s listenSink) error {
		n := attempts.Add(1)
		if n < 4 {
			return errors.New("connection refused")
		}
		s.state(true)
		s.notify(KindOCR)
		<-ctx.Done()
		return ctx.Err()
	}
	wake := r.hub.channel(KindOCR)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.listenLoop(ctx); close(done) }()
	eventually(t, 2*time.Second, func() bool { return r.healthy.Load() }, "must become healthy after reconnects")
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("notification from the session must wake the kind")
	}
	cancel()
	<-done
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if c := strings.Count(out, "LISTEN unavailable"); c != 1 {
		t.Fatalf("outage must be warned exactly once, got %d:\n%s", c, out)
	}
	if !strings.Contains(out, "healthy again") {
		t.Fatalf("recovery must be logged:\n%s", out)
	}
}

func TestClaimBatchNonPositiveNoQuery(t *testing.T) {
	jobs, err := New(nil, 5).ClaimBatch(context.Background(), KindOCR, "w", 0)
	if err != nil || jobs != nil {
		t.Fatalf("n=0 must be a no-op, got %v %v", jobs, err)
	}
}
