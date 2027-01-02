package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// testWorker reports as a real Worker does: it checks an agent once per number it is asked for, and repeats the result.
type testWorker struct {
	f        *harnessFixture
	id, boot string
	agents   map[string]string // agent name to the result of its next check
	adapter  string            // what every agent runs; empty is the program with the agent's own name
	models   map[string]string // model to the result of its check, when that is not the agent's
	reports  map[string]*harnessAgentReport
	keys     []string // the providers whose saved key its agents can use
	checks   int
	// makes is a Worker that takes the agents an admin made of its setups; needsModel is one whose programs need a model.
	makes, needsModel, moves bool
}

func (f *harnessFixture) join(id, boot string, agents map[string]string) *testWorker {
	return &testWorker{f: f, id: id, boot: boot, agents: agents, reports: map[string]*harnessAgentReport{}}
}

func (w *testWorker) report() {
	w.f.t.Helper()
	body := harnessReport{WorkerID: w.id, BootID: w.boot, CreatedAgents: w.makes}
	for name := range w.agents {
		if w.reports[name] == nil {
			w.reports[name] = &harnessAgentReport{Name: name, Adapter: cmp.Or(w.adapter, name), Result: "idle", APIKeyProviders: w.keys, NeedsModel: w.needsModel}
		}
		body.Agents = append(body.Agents, *w.reports[name])
	}
	for _, r := range w.reports {
		if r.Harness != "" {
			body.Agents = append(body.Agents, *r)
		}
	}
	data, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/v1/worker/harness", strings.NewReader(string(data)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	if w.moves {
		req.Header.Set("Factory-Agent-Sessions", "1")
	}
	response := httptest.NewRecorder()
	w.f.h.ServeHTTP(response, req)
	var reply WorkerHarnessReply
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &reply) != nil {
		w.f.t.Fatalf("report: %d %s", response.Code, response.Body)
	}
	for name, r := range w.reports {
		if r.Harness != "" && reply.Agents[name].Harness != r.Harness {
			delete(w.reports, name)
		}
	}
	for name, asked := range reply.Agents {
		r, setup := w.reports[name], cmp.Or(asked.Harness, name)
		if r == nil {
			r = &harnessAgentReport{Name: name, Harness: setup, Adapter: cmp.Or(w.adapter, setup), Result: "idle", APIKeyProviders: w.keys}
			w.reports[name] = r
		}
		if r.Revision == asked.Revision && r.Validation == asked.Validation && (r.Result != "idle" || asked.Status != "pending") {
			continue
		}
		r.Revision, r.Validation, r.Result, r.Reason = asked.Revision, asked.Validation, "idle", ""
		if asked.Status == "pending" {
			w.checks++
			if r.Result = cmp.Or(w.models[asked.Model], w.agents[setup]); r.Result != "passed" {
				r.Result, r.Reason = "failed", r.Result
			}
		}
	}
}

// reportMissing says that the program of Claude Code is gone, and does no check.
func (w *testWorker) reportMissing() {
	w.f.t.Helper()
	r := w.reports["claude"]
	body := fmt.Sprintf(`{"worker_id":%q,"boot_id":%q,"agents":[{"name":"claude","adapter":"claude","revision":%d,"validation":%d,"result":"idle","reason":"program_missing"}]}`, w.id, w.boot, r.Revision, r.Validation)
	if got := remoteRequest(w.f.h, "/v1/worker/harness", body, remoteTestSecret); got.Code != 200 {
		w.f.t.Fatalf("report: %d %s", got.Code, got.Body)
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

func TestRestartIgnoresLateResultFromPreviousBoot(t *testing.T) {
	f, old, _ := twoWorkers(t, map[string]string{"claude": "passed"})
	fresh := f.join(old.id, "new-boot", old.agents)
	fresh.report()
	fresh.wantOffered()
	old.report()
	fresh.wantOffered()
	fresh.report()
	fresh.wantOffered("claude")
	if fresh.checks != 1 {
		t.Fatalf("fresh checks = %d", fresh.checks)
	}
}

func TestRestartWithAnUnconfiguredAgentChecksEverySavedAgent(t *testing.T) {
	f, a, _ := twoWorkers(t, map[string]string{"claude": "passed", "codex": "passed"})
	a.agents["pi"] = "passed"
	a = f.join(a.id, "new-boot", a.agents)
	a.report()
	if slices.Contains(a.offered(), "claude") || slices.Contains(a.offered(), "codex") {
		t.Fatal("a match on the unconfigured agent kept the previous boot's checks")
	}
	rounds(4, a)
	if a.checks != 2 || !slices.Contains(a.offered(), "claude") || !slices.Contains(a.offered(), "codex") {
		t.Fatalf("checks = %d, offered = %v", a.checks, a.offered())
	}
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
	b.report()
	b.wantOffered()
	a.wantOffered("claude")
	rounds(3, a, b)
	if a.checks != 0 || b.checks != 1 {
		t.Fatalf("checks after a restart = %d and %d, want 0 and 1", a.checks, b.checks)
	}
	b.wantOffered("claude")
}

func TestAgentProgramMissingStopsMentionUntilRestored(t *testing.T) {
	f, a, _ := twoWorkers(t, map[string]string{"pi": "passed", "codex": "passed"})
	for _, missing := range []bool{true, false} {
		r := a.reports["pi"]
		if missing {
			r.Result, r.Reason = "idle", "program_missing"
		} else {
			r.Result, r.Reason = "passed", ""
		}
		a.report()
		policy := &restjobs.ReplyPolicy{}
		f.h.mentionDirectory(httptest.NewRequest("GET", "/", nil), restjobs.ThreadSnapshot{}, policy)
		if slices.Contains(policy.ReadyAgents, "pi") == missing {
			t.Errorf("missing %t, reply agents %v", missing, policy.ReadyAgents)
		}
		if missing {
			a.wantOffered("codex")
		} else {
			a.wantOffered("codex", "pi")
		}
	}
}

// A computer without the program cannot answer, so the failure of the only other one is the agent's. Its own check
// follows when the program is there again.
func TestAgentProgramMissingDoesNotHideAFailureElsewhere(t *testing.T) {
	type round struct{ aPassed, confirmed bool }
	for name, tc := range map[string]round{"confirmed, never checked": {false, true}, "confirmed, passed before": {true, true}, "new choice": {false, false}} {
		t.Run(name, func(t *testing.T) {
			f, a, _ := twoWorkers(t, map[string]string{"claude": "passed"})
			b := f.join("worker-b", "boot-b", map[string]string{"claude": "credentials_unavailable"})
			settings := func() HarnessSettings { return f.h.harness.agents["claude"].settings }
			missing := a.reportMissing
			missing()
			switch {
			case !tc.confirmed:
				b.report()
				f.operator(`{"action":"save","agent":"claude","revision":1,"provider":"fake","model":"new"}`)
				f.operator(`{"action":"validate","agent":"claude","revision":2}`)
			case !tc.aPassed:
				// A changed key asks every Worker again and keeps the confirmation.
				f.h.startRevalidationLocked(f.h.harness.agents["claude"])
			}
			rounds(2, b)
			if s := settings(); s.Status != "failed" || s.FailureReason != "credentials_unavailable" {
				t.Fatalf("worker-b failed and worker-a cannot answer: %+v", s)
			}
			missing()
			rounds(1, b)
			if s := settings(); s.Status != "failed" || a.checks != 0 {
				t.Fatalf("still missing: %+v", s)
			}
			if problem := f.h.harnessProblemLocked("worker-a", "claude", harnessSetup{}); problem == "checking" {
				t.Error("the computer without the program says that it checks")
			}
			rounds(3, a, b)
			if s := settings(); s.Status != "passed" || s.Confirmed != tc.confirmed || a.checks == 0 {
				t.Fatalf("the program is back: %+v, %d checks", s, a.checks)
			}
			b.wantOffered()
			if tc.confirmed {
				a.wantOffered("claude")
			}
		})
	}
}

// worker-b is shown the choice in use again after the new one failed there, so it says no more about the new one.
func TestAgentProgramGoneSettlesANewChoice(t *testing.T) {
	for _, before := range []string{"pending", "passed"} {
		t.Run(before, func(t *testing.T) {
			f, a, _ := twoWorkers(t, map[string]string{"claude": "passed"})
			b := f.join("worker-b", "boot-b", map[string]string{"claude": "passed"})
			b.models = map[string]string{"new": "model_unavailable"}
			rounds(3, b)
			f.operator(`{"action":"save","agent":"claude","revision":1,"provider":"fake","model":"new"}`)
			f.operator(`{"action":"validate","agent":"claude","revision":2}`)
			rounds(3, b)
			if before == "passed" {
				rounds(3, a)
			}
			agent := f.h.harness.agents["claude"]
			if s := agent.settings; s.Model != "new" || s.Status != before || b.reports["claude"].Revision != 1 {
				t.Fatalf("before: %+v, worker-b at %d", s, b.reports["claude"].Revision)
			}
			a.reportMissing()
			if s := agent.settings; s.Status != "failed" || s.FailureReason != "model_unavailable" {
				t.Fatalf("no Worker can pass the new choice: %+v", s)
			}
			a.wantOffered()
			b.wantOffered("claude")
			checks := a.checks
			rounds(4, a, b)
			if s := agent.settings; s.Status != "passed" || s.Confirmed || a.checks == checks {
				t.Fatalf("the program is back: %+v, %d checks", s, a.checks-checks)
			}
			a.wantOffered("claude")
		})
	}
}

// Both programs went away before worker-a could say anything, and only the one that failed the new choice came back.
func TestAgentProgramBackWithItsFailureSettlesANewChoice(t *testing.T) {
	f, a, _ := twoWorkers(t, map[string]string{"claude": "passed"})
	b := f.join("worker-b", "boot-b", map[string]string{"claude": "passed"})
	b.models = map[string]string{"new": "model_unavailable"}
	rounds(3, b)
	f.operator(`{"action":"save","agent":"claude","revision":1,"provider":"fake","model":"new"}`)
	f.operator(`{"action":"validate","agent":"claude","revision":2}`)
	rounds(3, b)
	b.reportMissing()
	a.reportMissing()
	agent := f.h.harness.agents["claude"]
	if s := agent.settings; s.Model != "new" || s.Status != "pending" {
		t.Fatalf("before: %+v", s)
	}
	b.report()
	if s := agent.settings; s.Status != "failed" || s.FailureReason != "model_unavailable" {
		t.Fatalf("only worker-b is left, and it failed: %+v", s)
	}
	b.models = nil
	rounds(4, a, b)
	if s := agent.settings; s.Status != "passed" {
		t.Fatalf("both programs are back: %+v", s)
	}
}

func TestMentionNeedsOneReadyReplyWorker(t *testing.T) {
	for _, tc := range []struct {
		name, passed, failed string
		failedLast, want     bool
	}{
		{"Pi fails first", "codex", "pi", false, false},
		{"Pi fails last", "codex", "pi", true, false},
		{"Pi passes", "pi", "codex", true, true},
		{"older Pi alone", "pi", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, a, now := twoWorkers(t, map[string]string{tc.passed: "passed"})
			if tc.failed != "" {
				b := f.join("worker-b", "boot-b", map[string]string{tc.passed: "timeout"})
				b.adapter = tc.failed
				rounds(3, a, b)
				if !tc.failedLast {
					a.report()
				}
				b.wantOffered()
			}
			a.wantOffered(tc.passed)
			check := func(want bool) {
				t.Helper()
				policy := &restjobs.ReplyPolicy{}
				f.h.mentionDirectory(httptest.NewRequest("GET", "/", nil), restjobs.ThreadSnapshot{}, policy)
				if slices.Contains(policy.ReadyAgents, tc.passed) != want {
					t.Errorf("reply agents %v, want %s eligible: %v", policy.ReadyAgents, tc.passed, want)
				}
			}
			check(tc.want)
			// Saving an untested replacement must not switch the check away from the model in use.
			f.operator(fmt.Sprintf(`{"action":"save","agent":%q,"revision":1,"provider":"fake","model":"replacement"}`, tc.passed))
			check(tc.want)
			if tc.failed != "" {
				f.h.keepWorkerLocked("worker-b", func(worker *workerIsolation) {
					worker.ready, worker.projectReplies = []string{tc.passed}, true
				})
				check(tc.want)
			}
			*now = now.Add(workerIsolationLifetime)
			check(false)
		})
	}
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

// What a Worker says while another one stands becomes the agent's state when that other one is gone for good.
func TestTheLastWorkersFailureIsTheAgents(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		usedUp       bool // its own later checks all failed while worker-a stood
		early        bool // it failed before worker-a passed
		more         int  // checks that follow on their own once worker-a is gone
	}{
		{name: "lasting", reason: "credentials_unavailable"},
		{name: "lasting and early", reason: "credentials_unavailable", early: true},
		{name: "used up", reason: "timeout", usedUp: true},
		{name: "passing", reason: "timeout", more: len(agentRecheckDelays) - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, a, now := twoWorkers(t, map[string]string{"claude": "passed"})
			b := f.join("worker-b", "boot-b", map[string]string{"claude": tc.reason})
			rounds(2, b)
			if tc.early {
				f.operator(`{"action":"validate","agent":"claude","revision":1,"use":true}`)
				rounds(2, b)
			}
			rounds(2, a, b)
			for range 1000 {
				if !tc.usedUp {
					break
				}
				*now = now.Add(5 * time.Minute)
				rounds(1, a, b)
			}
			status := func() HarnessSettings { return f.h.harness.agents["claude"].settings }
			if s := status(); s.Status != "passed" || !s.Confirmed || tc.usedUp && b.checks != 1+len(agentRecheckDelays) {
				t.Fatalf("while worker-a stands: %+v, %d checks", s, b.checks)
			}
			b.checks, *now = 0, now.Add(workerIsolationLifetime)
			rounds(1, b)
			if s := status(); s.Status != "failed" || s.Confirmed || s.FailureReason != tc.reason || f.h.CanExecute() || !f.h.AcceptsWork() {
				t.Fatalf("worker-a is gone: %+v, accepts work %v", s, f.h.AcceptsWork())
			}
			for range 1000 {
				*now = now.Add(5 * time.Minute)
				rounds(1, b)
			}
			if s := status(); s.Status != "failed" || b.checks != tc.more {
				t.Fatalf("%d more checks, want %d: %+v", b.checks, tc.more, s)
			}
			// worker-a comes back, as a laptop does, and can run the agent without a person.
			a.checks, b.checks = 0, 0
			rounds(3, a, b)
			a.wantOffered("claude")
			b.wantOffered()
			if s := status(); s.Status != "passed" || !s.Confirmed || a.checks != 1 || b.checks != 1 {
				t.Fatalf("worker-a is back: %+v, %d and %d checks", s, a.checks, b.checks)
			}
			// It leaves again and comes back broken. Only a failure that can pass is then worth waiting for.
			*now = now.Add(workerIsolationLifetime)
			rounds(1, b)
			a.agents["claude"] = "credentials_unavailable"
			rounds(3, a, b)
			if s := status(); s.Status != "failed" || f.h.AcceptsWork() != (tc.reason == "timeout") {
				t.Fatalf("no Worker can run it: %+v, accepts work %v", s, f.h.AcceptsWork())
			}
		})
	}
}

func TestARestartEndsTheWaitForAWorkerThatWentAway(t *testing.T) {
	for _, firstBack := range []string{"worker-a", "worker-b"} {
		f, a, now := twoWorkers(t, map[string]string{"claude": "passed"})
		b := f.join("worker-b", "boot-b", map[string]string{"claude": "credentials_unavailable"})
		rounds(2, b)
		*now = now.Add(workerIsolationLifetime)
		rounds(1, b)
		restarted := newHarnessFixture(t, f.file)
		restarted.h.now = f.h.now
		a.f, b.f = restarted, restarted
		if firstBack == "worker-b" {
			rounds(3, b)
		}
		rounds(3, a, b)
		if got := restarted.h.CanExecute(); got != (firstBack == "worker-a") {
			t.Fatalf("%s reported first after the restart: can execute %v", firstBack, got)
		}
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

func TestManyWorkerIDsDoNotPushOutALiveWorker(t *testing.T) {
	f, a, now := twoWorkers(t, map[string]string{"claude": "passed"})
	// worker-a now says nothing for a while, as during a long check.
	*now = now.Add(time.Minute)
	made := func(i int) *testWorker {
		return f.join(fmt.Sprintf("worker-%d", i), "boot", map[string]string{"claude": "passed"})
	}
	for i := range maxKeptWorkers - 1 {
		rounds(3, made(i))
	}
	before := f.h.harness.agents["claude"].settings
	body := `{"worker_id":"late","boot_id":"boot","agents":[{"name":"%s","adapter":"pi","revision":1,"validation":%d,"result":"failed"}]}`
	for _, name := range []string{"claude", "new"} {
		if code := remoteRequest(f.h, "/v1/worker/harness", fmt.Sprintf(body, name, before.Validation), remoteTestSecret).Code; code != 503 {
			t.Fatalf("report of one Worker too many: %d", code)
		}
	}
	f.h.config.RequireWorkerReadiness = true
	if code := f.claim("late", "claude").Code; code != 204 {
		t.Fatalf("claim of one Worker too many: %d", code)
	}
	f.h.recordBusy("late")
	agent := f.h.harness.agents["claude"]
	if _, kept := f.h.harness.isolation["late"]; kept || len(f.h.harness.isolation) != maxKeptWorkers || len(agent.checks) != maxKeptWorkers || len(f.h.harness.agents) != 1 || agent.adapter != "claude" || agent.settings != before || f.h.ExecutionReady() {
		t.Fatalf("one Worker too many left a trace: %d Workers, %d checks, %+v", len(f.h.harness.isolation), len(agent.checks), agent.settings)
	}
	rounds(1, a)
	a.wantOffered("claude")
	if a.checks != 0 {
		t.Fatal("worker-a had to check again")
	}
	// The next Worker is taken in as soon as the silent ones are forgotten.
	*now = now.Add(workerIsolationLifetime - time.Second)
	rounds(1, a)
	*now = now.Add(time.Second)
	late := made(-1)
	rounds(3, late, a)
	late.wantOffered("claude")
	if len(f.h.harness.isolation) != 2 || len(agent.checks) != 2 {
		t.Fatalf("silent Workers still count: %d", len(f.h.harness.isolation))
	}
}

// oneJobStore has a job for every claim, on the first agent the Controller lets that Worker run.
type oneJobStore struct{ remoteWorkerStoreFake }

func (*oneJobStore) ClaimRemoteAttemptWithHarness(_ context.Context, _, workerID, bootID string, _ []string, _ bool, _ []string, selections []restjobs.HarnessSelection) (restjobs.AttemptClaim, error) {
	if len(selections) == 0 {
		return restjobs.AttemptClaim{}, restjobs.ErrNoQueuedJobs
	}
	return restjobs.AttemptClaim{
		Job:     restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "work"}},
		Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: workerID, BootID: bootID},
		Harness: selections[0],
	}, nil
}

// claim asks for a job as a Worker does that says it can run the agent.
func (f *harnessFixture) claim(workerID, agent string) *httptest.ResponseRecorder {
	return remoteRequest(f.h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":"claim-1","worker_id":%q,"boot_id":"boot","repositories":["widget"],"execution_ready":true,"ready_agents":[%q]}`, workerID, agent), remoteTestSecret)
}

func TestAClaimGetsOnlyAnAgentThatPassedOnThatWorker(t *testing.T) {
	f, a, now := twoWorkers(t, map[string]string{"claude": "passed"})
	f.h.config.RemoteWorkerAPI.Store = &oneJobStore{}
	f.h.harness.keys = map[string]modelKey{"fake": {value: testModelKey}}
	want := func(w *testWorker, code int, key bool) {
		t.Helper()
		got := f.claim(w.id, "claude")
		if got.Code != code || strings.Contains(got.Body.String(), testModelKey) != key {
			t.Fatalf("%s: status %d, want %d; key wanted %v: %s", w.id, got.Code, code, key, got.Body)
		}
	}
	b := f.join("worker-b", "boot-b", map[string]string{"claude": "timeout"})
	b.keys = []string{"fake"}
	rounds(1, b)
	want(b, 204, false) // not checked yet
	rounds(2, a, b)
	want(b, 204, false) // failed
	want(a, 200, false) // passed, and its agent cannot use the key
	b.agents["claude"], *now = "passed", now.Add(31*time.Second)
	rounds(3, a, b)
	want(b, 200, true)
	want(a, 200, false)
	want(f.join("worker-c", "", nil), 204, false) // never reported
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
