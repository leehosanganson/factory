package harness

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/leehosanganson/factory/internal/modelusage"
)

type Usage = modelusage.Report

// UsageLog follows one job through all its turns. A stopped turn can still be draining stdout.
type UsageLog struct {
	mu     sync.Mutex
	report *Usage
	// running counts tries that have not ended. What they use is not known yet.
	running int
}

func (l *UsageLog) Add(u Usage) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !u.Valid() {
		u = Usage{}
	}
	if l.report != nil {
		u = l.report.Plus(u)
	}
	l.report = &u
}

func (l *UsageLog) Report() *Usage {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running > 0 || !l.report.Valid() {
		return nil
	}
	return l.report.Clone()
}

// RunCounted is one try of an agent, and every try of a run goes through it: it adds what the try used to task.Usage. A
// try whose agent ran without a report makes the run's totals unknown, whatever the other tries report.
//
// A try used nothing only if it failed and its runner never called Started, which every adapter calls as soon as the
// agent process runs. A runner that cannot tell whether an agent ran adds an empty Usage, which counts as unknown.
func RunCounted(ctx context.Context, runner Runner, task Task) (Reply, error) {
	total := task.Usage
	if total == nil {
		return runner.Run(ctx, task)
	}
	var started atomic.Bool
	try, tell := &UsageLog{}, task.Started
	task.Usage = try
	task.Started = func() {
		started.Store(true)
		if tell != nil {
			tell()
		}
	}
	total.begin()
	reply, err := runner.Run(ctx, task)
	total.end(try, started.Load() || err == nil)
	return reply, err
}

func (l *UsageLog) begin() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running++
}

func (l *UsageLog) end(try *UsageLog, ran bool) {
	try.mu.Lock()
	report := try.report.Clone()
	try.mu.Unlock()
	if report == nil && ran {
		report = &Usage{}
	}
	if report != nil {
		l.Add(*report)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running--
}
