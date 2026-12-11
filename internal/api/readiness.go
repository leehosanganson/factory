package restapi

import (
	"context"
	"sync"
	"time"
)

// readinessProbeTimeout bounds one shared probe. Callers wait at most this
// long, plus their own cancellation.
const readinessProbeTimeout = 2 * time.Second

// readinessGate runs at most one readiness probe at a time. Requests that
// arrive while a probe runs wait for it instead of being rejected, so a burst
// of parallel requests on a healthy server does not look like an outage.
//
// Every check runs a fresh probe. Results are not cached, so a store that goes
// unavailable is reported on the next request, not after a delay.
//
// A probe runs detached from the request that started it, so one client
// disconnecting does not fail the probe for everyone waiting on it. The probe
// is still bounded by readinessProbeTimeout.
type readinessGate struct {
	probe func(context.Context) error

	mu      sync.Mutex
	running *readinessRun
}

type readinessRun struct {
	done chan struct{}
	err  error
}

func newReadinessGate(probe func(context.Context) error) *readinessGate {
	return &readinessGate{probe: probe}
}

// Check returns nil when the server is ready. ctx only bounds how long this
// caller waits; it does not cancel a probe that other callers may share.
func (g *readinessGate) Check(ctx context.Context) error {
	g.mu.Lock()
	run := g.running
	if run == nil {
		run = &readinessRun{done: make(chan struct{})}
		g.running = run
		go g.run(context.WithoutCancel(ctx), run)
	}
	g.mu.Unlock()

	select {
	case <-run.done:
		return run.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *readinessGate) run(ctx context.Context, run *readinessRun) {
	probeCtx, cancel := context.WithTimeout(ctx, readinessProbeTimeout)
	err := g.probe(probeCtx)
	cancel()

	g.mu.Lock()
	run.err = err
	g.running = nil
	g.mu.Unlock()
	close(run.done)
}
