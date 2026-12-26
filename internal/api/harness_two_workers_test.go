package restapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// testWorker reports as a real Worker does: it checks an agent once per number it is asked for, and repeats the result.
type testWorker struct {
	f        *harnessFixture
	id, boot string
	agents   map[string]string // agent name to the result of its next check
	reports  map[string]*harnessAgentReport
	checks   int
}

func (f *harnessFixture) join(id, boot string, agents map[string]string) *testWorker {
	return &testWorker{f: f, id: id, boot: boot, agents: agents, reports: map[string]*harnessAgentReport{}}
}

func (w *testWorker) report() {
	w.f.t.Helper()
	body := harnessReport{WorkerID: w.id, BootID: w.boot}
	for name := range w.agents {
		if w.reports[name] == nil {
			w.reports[name] = &harnessAgentReport{Name: name, Adapter: name, Result: "idle"}
		}
		body.Agents = append(body.Agents, *w.reports[name])
	}
	data, _ := json.Marshal(body)
	response := remoteRequest(w.f.h, "/v1/worker/harness", string(data), remoteTestSecret)
	var reply WorkerHarnessReply
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &reply) != nil {
		w.f.t.Fatalf("report: %d %s", response.Code, response.Body)
	}
	for name, asked := range reply.Agents {
		r := w.reports[name]
		if r.Revision == asked.Revision && r.Validation == asked.Validation && (r.Result != "idle" || asked.Status != "pending") {
			continue
		}
		r.Revision, r.Validation, r.Result, r.Reason = asked.Revision, asked.Validation, "idle", ""
		if asked.Status == "pending" {
			w.checks++
			if r.Result = w.agents[name]; r.Result != "passed" {
				r.Result, r.Reason = "failed", w.agents[name]
			}
		}
	}
}

// offered lists the agents whose jobs a claim of this Worker could get, although it names every agent ready.
func (w *testWorker) offered() []string {
	w.f.h.harness.mu.Lock()
	defer w.f.h.harness.mu.Unlock()
	names := []string{}
	for _, s := range w.f.h.claimableHarnessSelectionsLocked(w.id, func(string) bool { return true }) {
		names = append(names, s.Agent)
	}
	return names
}

func (w *testWorker) wantOffered(want ...string) {
	w.f.t.Helper()
	if got := w.offered(); !slices.Equal(got, want) {
		w.f.t.Fatalf("%s may take jobs for %q, want %q", w.id, got, want)
	}
}

func rounds(n int, workers ...*testWorker) {
	for range n {
		for _, w := range workers {
			w.report()
		}
	}
}

// twoWorkers has the agents confirmed on worker-a alone, and a clock that the test moves.
func twoWorkers(t *testing.T, agents map[string]string) (*harnessFixture, *testWorker, *time.Time) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness-settings.json"))
	now := time.Now()
	f.h.now = func() time.Time { return now }
	a := f.join("worker-a", "boot-a", agents)
	a.report()
	for _, name := range slices.Sorted(maps.Keys(agents)) {
		f.operator(fmt.Sprintf(`{"action":"save","agent":%q,"revision":0,"provider":"fake","model":"scripted"}`, name))
		f.operator(fmt.Sprintf(`{"action":"validate","agent":%q,"revision":1,"use":true}`, name))
	}
	rounds(3, a)
	a.wantOffered(slices.Sorted(maps.Keys(agents))...)
	a.checks = 0
	return f, a, &now
}

func TestTwoWorkersDoNotRestartEachOthersChecks(t *testing.T) {
	f, a, _ := twoWorkers(t, map[string]string{"claude": "passed"})
	b := f.join("worker-b", "boot-b", map[string]string{"claude": "passed"})
	b.report()
	b.wantOffered()
	rounds(10, a, b)
	if a.checks != 0 || b.checks != 1 || !f.h.CanExecute() {
		t.Fatalf("checks = %d and %d, want 0 and 1; ready %v", a.checks, b.checks, f.h.CanExecute())
	}
	// Only the Worker that restarts is checked again.
	b = f.join("worker-b", "boot-b2", b.agents)
	rounds(2, b)
	b.wantOffered()
	a.wantOffered("claude")
	rounds(3, a, b)
	if a.checks != 0 || b.checks != 1 {
		t.Fatalf("checks after a restart = %d and %d, want 0 and 1", a.checks, b.checks)
	}
	b.wantOffered("claude")
}

func TestAFailureOnOneWorkerStaysThere(t *testing.T) {
	f, a, now := twoWorkers(t, map[string]string{"claude": "passed", "codex": "passed"})
	b := f.join("worker-b", "boot-b", map[string]string{"claude": "timeout", "pi": "passed"})
	rounds(3, a, b)
	a.wantOffered("claude", "codex")
	b.wantOffered()
	if s := f.h.harness.agents["claude"].settings; s.Status != "passed" || !s.Confirmed || !f.h.harness.agents["codex"].present || a.checks != 0 {
		t.Fatalf("worker-b changed the agents of worker-a: %+v, %d checks", s, a.checks)
	}
	// Its own check starts again after the pause, and only there.
	b.agents["claude"], *now = "passed", now.Add(31*time.Second)
	rounds(3, a, b)
	b.wantOffered("claude")
	if a.checks != 0 || b.checks != 2 {
		t.Fatalf("checks = %d and %d, want 0 and 2", a.checks, b.checks)
	}
	// A failed run on one Worker takes only that Worker out until its check passes.
	b.reports["claude"].Result = "execution_failed"
	rounds(1, b)
	b.wantOffered()
	a.wantOffered("claude", "codex")
	rounds(2, b)
	b.wantOffered("claude")
	// With worker-a gone, its agent goes too, and worker-b still works.
	*now = now.Add(workerIsolationLifetime)
	rounds(2, b)
	b.wantOffered("claude")
	if f.h.harness.agents["codex"].present || len(f.h.harness.isolation) != 1 || len(f.h.harness.agents["claude"].checks) != 1 {
		t.Fatal("a silent Worker still counts")
	}
}

func TestACheckFailsOnlyWhenNoWorkerCanStillPass(t *testing.T) {
	for _, onA := range []string{"passed", "credentials_unavailable"} {
		f, a, _ := twoWorkers(t, map[string]string{"claude": "passed"})
		b := f.join("worker-b", "boot-b", map[string]string{"claude": "credentials_unavailable"})
		rounds(2, b)
		a.agents["claude"] = onA
		f.operator(`{"action":"validate","agent":"claude","revision":1,"use":true}`)
		rounds(2, b)
		if s := f.h.harness.agents["claude"].settings; s.Status != "pending" {
			t.Fatalf("worker-b ended the check of worker-a: %+v", s)
		}
		rounds(2, a, b)
		want := map[string]string{"passed": "passed", "credentials_unavailable": "failed"}[onA]
		if s := f.h.harness.agents["claude"].settings; s.Status != want || f.h.CanExecute() != (want == "passed") {
			t.Fatalf("both answered, a with %s: %+v", onA, s)
		}
		b.wantOffered()
	}
}

func TestManyWorkerIDsAreForgotten(t *testing.T) {
	f, a, now := twoWorkers(t, map[string]string{"claude": "passed"})
	for i := range 2 * maxKeptWorkers {
		*now = now.Add(time.Millisecond)
		rounds(1, a, f.join(fmt.Sprintf("worker-%d", i), "boot", map[string]string{"claude": "passed"}))
	}
	if kept, checks := len(f.h.harness.isolation), len(f.h.harness.agents["claude"].checks); kept > maxKeptWorkers || checks > maxKeptWorkers {
		t.Fatalf("kept %d Workers and %d checks", kept, checks)
	}
	a.wantOffered("claude")
}

func TestAWorkerThatCannotRunDoesNotHideOneThatCan(t *testing.T) {
	f, _, _ := twoWorkers(t, map[string]string{"claude": "passed"})
	f.h.config.RequireWorkerReadiness = true
	f.h.recordWorkerReadiness("worker-a", true)
	f.h.recordWorkerReadiness("worker-b", false)
	if !f.h.CanExecute() {
		t.Fatal("worker-b stopped worker-a")
	}
	f.h.recordWorkerReadiness("worker-a", false)
	if f.h.CanExecute() {
		t.Fatal("ready without a ready Worker")
	}
}
