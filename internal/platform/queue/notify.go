package queue

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultListenFallback is the slow poll interval while LISTEN is healthy.
// Retries (Fail backoff >= 60s) and ReclaimStuck rows do not NOTIFY, so this
// bounds how late they are noticed.
const DefaultListenFallback = 30 * time.Second

// probeTimeout is how long the LISTEN connection waits for its own probe
// notification before declaring LISTEN unusable (e.g. PgBouncer transaction mode).
const probeTimeout = 3 * time.Second

// wakeHub fans a per-kind notification out to every idle dispatcher of that
// kind. channel() returns a channel that is closed by the next wake.
type wakeHub struct {
	mu    sync.Mutex
	chans map[Kind]chan struct{}
}

func (h *wakeHub) channel(kind Kind) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.chans == nil {
		h.chans = map[Kind]chan struct{}{}
	}
	ch, ok := h.chans[kind]
	if !ok {
		ch = make(chan struct{})
		h.chans[kind] = ch
	}
	return ch
}

func (h *wakeHub) wake(kind Kind) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ch, ok := h.chans[kind]; ok {
		close(ch)
		delete(h.chans, kind)
	}
}

func (h *wakeHub) wakeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, ch := range h.chans {
		close(ch)
		delete(h.chans, k)
	}
}

// listenSink receives events from one LISTEN session.
type listenSink struct {
	notify func(kind Kind)    // a job of kind was enqueued
	state  func(healthy bool) // LISTEN verified working / not working
}

// listenLoop keeps one dedicated LISTEN connection alive, reconnecting with
// exponential backoff. While it is down (or unverified) the dispatchers poll at
// pollInterval, so correctness never depends on it. It warns once per outage.
func (r *Runner) listenLoop(ctx context.Context) {
	backoff := r.backoffMin
	warned := false // only touched from this goroutine's sink callbacks (single session at a time)
	var mu sync.Mutex
	setHealthy := func(ok bool) {
		mu.Lock()
		defer mu.Unlock()
		if r.healthy.Swap(ok) == ok {
			return
		}
		if ok && warned {
			warned = false
			r.log.Info("job LISTEN healthy again")
		}
		r.hub.wakeAll()
	}
	sink := listenSink{
		notify: func(kind Kind) { setHealthy(true); r.hub.wake(kind) },
		state:  setHealthy,
	}
	for ctx.Err() == nil {
		started := time.Now()
		err := r.listenFn(ctx, sink)
		if ctx.Err() != nil {
			return
		}
		setHealthy(false)
		mu.Lock()
		first := !warned
		warned = true
		mu.Unlock()
		if first {
			r.log.Warn("job LISTEN unavailable; falling back to polling", "poll", r.pollInterval, "err", err)
		} else {
			r.log.Debug("job LISTEN reconnect failed", "err", err)
		}
		if time.Since(started) > r.backoffMax {
			backoff = r.backoffMin // the session was stable for a while
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, r.backoffMax)
	}
}

// listenOnce runs a single LISTEN session until it fails or ctx is cancelled.
func (r *Runner) listenOnce(ctx context.Context, s listenSink) error {
	var cfg *pgx.ConnConfig
	if r.listenDSN != "" {
		c, err := pgx.ParseConfig(r.listenDSN)
		if err != nil {
			return err
		}
		cfg = c
	} else {
		cfg = r.pool.Config().ConnConfig.Copy()
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN "+NotifyChannel); err != nil {
		return err
	}

	// Verify delivery end to end: an empty-payload probe sent through the
	// regular pool must come back. A pooler in transaction mode accepts LISTEN
	// but never delivers, which would otherwise look healthy.
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	verified := make(chan struct{})
	var once sync.Once
	markVerified := func() { once.Do(func() { close(verified) }) }
	if r.pool == nil {
		s.state(true) // nothing to probe through; trust LISTEN
		markVerified()
	} else {
		go func() { _, _ = r.pool.Exec(sctx, "SELECT pg_notify($1, '')", NotifyChannel) }()
	}
	go func() {
		select {
		case <-verified:
		case <-sctx.Done():
		case <-time.After(probeTimeout):
			s.state(false)
		}
	}()

	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		markVerified()
		if n.Payload == "" {
			s.state(true)
			continue
		}
		s.notify(Kind(n.Payload))
	}
}
