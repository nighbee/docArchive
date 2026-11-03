package queue

import "time"

// Metrics hooks: the queue package must stay free of HTTP/platform imports
// (depguard), so metrics are reported through settable hooks. The default is
// a no-op; internal/app wires them to httpserver.Observe* at startup.
//
// Hook contract: called synchronously after the DB write succeeds; hooks must
// be cheap and never block (Prometheus client ops qualify).
var hooks = Hooks{}

// Hooks carries the queue metric reporters.
type Hooks struct {
	Enqueued  func(kind string)
	Claimed   func(kind string)
	JobDone   func(kind string, d time.Duration)
	JobDead   func(kind string)
	Reclaimed func(kind string, n int)
}

// SetHooks installs the process-wide reporters (internal/app only; tests may
// swap and restore via the returned function).
func SetHooks(h Hooks) (restore func()) {
	prev := hooks
	hooks = h
	return func() { hooks = prev }
}

func observeEnqueue(kind string) {
	if hooks.Enqueued != nil {
		hooks.Enqueued(kind)
	}
}

func observeClaim(kind string) {
	if hooks.Claimed != nil {
		hooks.Claimed(kind)
	}
}

func observeJobDone(kind string, d time.Duration) {
	if hooks.JobDone != nil {
		hooks.JobDone(kind, d)
	}
}

func observeJobDead(kind string) {
	if hooks.JobDead != nil {
		hooks.JobDead(kind)
	}
}

func observeReclaimed(kind string, n int) {
	if hooks.Reclaimed != nil {
		hooks.Reclaimed(kind, n)
	}
}
