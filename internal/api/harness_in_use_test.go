package restapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// modelTrial is an agent that works with the model "scripted" on worker-a while an admin tries others. The models "good"
// and "scripted" pass their check there, and "bad" fails for good.
type modelTrial struct {
	*harnessFixture
	w   *testWorker
	now *time.Time
}

func newModelTrial(t *testing.T) *modelTrial {
	f, w, now := twoWorkers(t, map[string]string{"claude": "passed"})
	w.models = map[string]string{"bad": "model_unavailable"}
	f.h.config.RemoteWorkerAPI.Store = &oneJobStore{}
	return &modelTrial{f, w, now}
}

// restarted is the same settings file in a new Controller, with the Worker process going on.
func (m *modelTrial) restarted() *modelTrial {
	next := m.restart(m.w)
	next.h.now, next.h.config.RemoteWorkerAPI.Store = m.h.now, &oneJobStore{}
	return &modelTrial{next, m.w, m.now}
}

func (m *modelTrial) view() map[string]any {
	m.t.Helper()
	return harnessSnapshot(m.t, m.h)["agents"].([]any)[0].(map[string]any)
}

func (m *modelTrial) settings() map[string]any { return m.view()["settings"].(map[string]any) }

func (m *modelTrial) save(model string) map[string]any {
	m.t.Helper()
	return m.admin(200, "save", map[string]any{"agent": "claude", "revision": m.settings()["revision"], "provider": "fake", "model": model})
}

func (m *modelTrial) test(use bool) map[string]any {
	m.t.Helper()
	return m.admin(200, "validate", map[string]any{"agent": "claude", "revision": m.settings()["revision"], "use": use})
}

// claimed is the harness part of the answer when the Worker asks for a job, or nil when it gets none.
func (m *modelTrial) claimed(boot string) map[string]any {
	m.t.Helper()
	got := remoteRequest(m.h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":"claim-1","worker_id":%q,"boot_id":%q,"repositories":["widget"],"ready_agents":["claude"]}`, m.w.id, boot), remoteTestSecret)
	if got.Code == http.StatusNoContent {
		return nil
	}
	var body struct{ Harness map[string]any }
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &body) != nil {
		m.t.Fatalf("claim: %d %s", got.Code, got.Body)
	}
	return body.Harness
}

// wantWork checks the model of the next job, and that everything else says the same. An empty model is no job.
func (m *modelTrial) wantWork(when, model string) {
	m.t.Helper()
	got, _ := m.claimed(m.w.boot)["model"].(string)
	choice := m.h.AgentChoices()[0]
	if got != model || m.view()["ready"] != (model != "") || choice.Ready != (model != "") || m.h.CanExecute() != (model != "") || model != "" && choice.Model != model {
		m.t.Fatalf("%s: a job runs with %q, want %q; the agent is shown as %+v, ready %v", when, got, model, choice, m.view()["ready"])
	}
}

// wantSettings checks the newest choice, and the one in use when that is another.
func (m *modelTrial) wantSettings(when, model, status string, confirmed bool, inUse string) {
	m.t.Helper()
	s := m.settings()
	var want any
	if inUse != "" {
		want = map[string]any{"provider": "fake", "model": inUse}
	}
	if s["model"] != model || s["status"] != status || s["confirmed"] != confirmed || fmt.Sprint(s["in_use"]) != fmt.Sprint(want) {
		m.t.Fatalf("%s: settings %v, want %s %s confirmed %v, in use %q", when, s, model, status, confirmed, inUse)
	}
}

func TestAnAgentKeepsItsModelUntilANewOnePasses(t *testing.T) {
	m := newModelTrial(t)
	if saved := m.save("bad"); fmt.Sprint(saved["in_use"]) != "map[model:scripted provider:fake]" {
		t.Fatalf("answer to save = %v", saved)
	}
	m.wantSettings("saved", "bad", "unvalidated", false, "scripted")
	m.wantWork("saved", "scripted")
	rounds(2, m.w)
	m.wantWork("saved, and the Worker heard", "scripted")
	m.test(true)
	m.wantSettings("testing", "bad", "pending", false, "scripted")
	m.wantWork("testing", "scripted")
	rounds(3, m.w)
	m.wantSettings("failed", "bad", "failed", false, "scripted")
	m.wantWork("failed", "scripted")
	m.save("good")
	m.wantWork("the next one saved", "scripted")
	m.test(true)
	started := m.claimed(m.w.boot)
	rounds(3, m.w)
	m.wantSettings("passed", "good", "passed", true, "")
	m.wantWork("passed", "good")
	if started["model"] != "scripted" {
		t.Fatalf("the job that started before runs with %v", started)
	}
	if m.w.checks != 2 {
		t.Fatalf("%d checks, want one for each new model", m.w.checks)
	}
}

func TestATestedModelIsUsedOnlyOnceAnAdminConfirmsIt(t *testing.T) {
	m := newModelTrial(t)
	m.save("good")
	m.test(false)
	rounds(3, m.w)
	m.wantSettings("passed", "good", "passed", false, "scripted")
	m.wantWork("passed", "scripted")
	s := m.settings()
	m.admin(200, "confirm", map[string]any{"agent": "claude", "revision": s["revision"], "validation": s["validation"]})
	m.wantSettings("confirmed", "good", "passed", true, "")
	m.wantWork("confirmed", "good")
}

// A Worker reports no agent while it checks one, but it still asks for work.
func TestAnAgentWorksThroughALongCheckOfItsNewModel(t *testing.T) {
	m := newModelTrial(t)
	m.save("good")
	m.test(true)
	*m.now = m.now.Add(5 * time.Minute)
	if got := m.claimed("another-process"); got != nil {
		t.Fatalf("a process that passed no check got a job: %v", got)
	}
	m.wantWork("after five minutes of checking", "scripted")
	rounds(2, m.w)
	m.wantWork("the check is done", "good")
	*m.now = m.now.Add(time.Minute)
	if got := m.claimed(m.w.boot); got != nil {
		t.Fatalf("a Worker that went silent without a check to do got a job: %v", got)
	}
}

func TestChoosingTheModelInUseAgainDropsTheNewOne(t *testing.T) {
	m := newModelTrial(t)
	before := m.claimed(m.w.boot)
	m.save("bad")
	m.test(true)
	rounds(3, m.w)
	failed := m.settings()
	back := m.save("scripted")
	if back["revision"].(float64) <= failed["revision"].(float64) {
		t.Fatalf("revision %v after %v: an old page could still change it", back["revision"], failed["revision"])
	}
	m.wantSettings("back", "scripted", "passed", true, "")
	m.wantWork("back", "scripted")
	rounds(3, m.w)
	m.wantWork("back, and the Worker heard", "scripted")
	if m.w.checks != 1 {
		t.Fatalf("%d checks, want only that of the new model", m.w.checks)
	}
	m.admin(409, "validate", map[string]any{"agent": "claude", "revision": failed["revision"]})
	// Late word about the dropped model changes nothing. The failure of a job that began before all this does.
	m.w.tell(failed["revision"], failed["validation"], "failed")
	m.wantWork("a late failure of the dropped model", "scripted")
	m.w.tell(before["revision"], before["validation"], "execution_failed")
	m.wantSettings("the job failed", "scripted", "pending", false, "")
	m.wantWork("the job failed", "")
	rounds(3, m.w)
	m.wantWork("checked again", "scripted")
}

// tell sends one report about the agent claude that is not the Worker's present state.
func (w *testWorker) tell(revision, validation any, result string) {
	w.f.t.Helper()
	number := func(v any) uint64 { n, _ := v.(float64); return uint64(n) }
	data, _ := json.Marshal(harnessReport{WorkerID: w.id, BootID: w.boot, Agents: []harnessAgentReport{{Name: "claude", Adapter: "claude", Revision: number(revision), Validation: number(validation), Result: result}}})
	if response := remoteRequest(w.f.h, "/v1/worker/harness", string(data), remoteTestSecret); response.Code != 200 {
		w.f.t.Fatalf("report: %d %s", response.Code, response.Body)
	}
}

func TestAModelInUseThatIsNoLongerGoodIsNotUsed(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(m *modelTrial)
		stops  bool // it is not in use any more, also when the Worker is well again
	}{
		"a run and then the check failed": {func(m *modelTrial) {
			job := m.claimed(m.w.boot)
			m.w.models["scripted"] = "authentication_rejected"
			m.w.tell(job["revision"], job["validation"], "execution_failed")
		}, true},
		"it failed after the Worker restarted": {func(m *modelTrial) {
			m.w.models["scripted"], m.w.boot = "authentication_rejected", "boot-a2"
		}, true},
		"its check timed out": {func(m *modelTrial) {
			job := m.claimed(m.w.boot)
			m.w.models["scripted"] = "timeout"
			m.w.tell(job["revision"], job["validation"], "execution_failed")
		}, false},
		"the Worker is gone": {func(m *modelTrial) { *m.now = m.now.Add(time.Minute); m.w.agents = nil }, false},
		"the Worker no longer offers the harness": {func(m *modelTrial) {
			m.w.agents, m.w.reports = map[string]string{"pi": "passed"}, map[string]*harnessAgentReport{}
			m.w.report()
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := newModelTrial(t)
			m.save("bad")
			m.test(true)
			rounds(3, m.w)
			m.wantWork("before", "scripted")
			tc.change(m)
			if m.w.agents != nil {
				rounds(4, m.w)
			}
			if got := m.claimed(m.w.boot); got != nil {
				t.Fatalf("a job still runs with it: %v", got)
			}
			for _, agent := range m.h.AgentChoices() {
				if agent.Name == "claude" && agent.Ready {
					t.Fatalf("shown as ready: %+v", agent)
				}
			}
			m.w.agents, m.w.models = map[string]string{"claude": "passed"}, map[string]string{"bad": "model_unavailable"}
			delete(m.w.reports, "pi")
			*m.now = m.now.Add(time.Minute)
			rounds(5, m.w)
			if tc.stops {
				m.wantSettings("well again", "bad", m.settings()["status"].(string), false, "")
				m.wantWork("well again", "")
				if data, _ := os.ReadFile(m.file); strings.Contains(string(data), "scripted") {
					t.Fatalf("the file still has it: %s", data)
				}
				return
			}
			m.wantSettings("well again", "bad", m.settings()["status"].(string), false, "scripted")
			m.wantWork("well again", "scripted")
		})
	}
}

func TestARestartedWorkerChecksTheModelInUseFirst(t *testing.T) {
	m := newModelTrial(t)
	m.save("bad")
	m.w.boot, m.w.reports = "boot-a2", map[string]*harnessAgentReport{}
	// The first report of a new process is about nothing; the second one is about the choice it was told.
	rounds(2, m.w)
	if m.wantWork("the new process checked nothing", ""); m.settings()["in_use"] != nil {
		t.Fatalf("in use before its check: %v", m.settings())
	}
	rounds(3, m.w)
	m.wantWork("it passed", "scripted")
	m.wantSettings("it passed", "bad", "unvalidated", false, "scripted")
}

func TestAPausedComputerOrRemovedAgentGetsNoWorkWithTheOldModel(t *testing.T) {
	m := newModelTrial(t)
	m.save("bad")
	m.h.harness.compute[m.w.id] = computeRecord{paused: true}
	if got := m.claimed(m.w.boot); got != nil {
		t.Fatalf("a paused computer got %v", got)
	}
	m.h.harness.compute[m.w.id] = computeRecord{}
	m.wantWork("not paused", "scripted")
	m.admin(200, "remove", map[string]any{"agent": "claude"})
	rounds(2, m.w)
	if got := m.claimed(m.w.boot); got != nil {
		t.Fatalf("a removed agent got %v", got)
	}
}

func TestMembersSeeNoFailedModelWhenNothingIsInUse(t *testing.T) {
	m := newModelTrial(t)
	m.save("bad")
	m.test(true)
	rounds(3, m.w)
	m.wantWork("failed trial", "scripted")
	m.w.models["scripted"] = "model_unavailable"
	m.w.boot = "new-process"
	rounds(5, m.w)
	m.wantWork("the working model failed on restart", "")
	m.test(true)
	rounds(3, m.w)
	m.wantSettings("failed trial without a fallback", "bad", "failed", false, "")
	m.wantWork("both failed", "")
	if m.h.AgentChoices()[0].Model != "" || m.settings()["model"] != "bad" {
		t.Fatal("only the admin should see the failed model")
	}
}

func TestSharedKeyRequiresFreshChecks(t *testing.T) {
	for _, action := range []string{"replace", "remove", "replace during trial"} {
		t.Run(action, func(t *testing.T) {
			f, w, _ := twoWorkers(t, map[string]string{"claude": "passed", "codex": "passed", "pi": "passed"})
			store, err := newModelKeyStore(filepath.Join(t.TempDir(), "keys.json"), [32]byte{1})
			if err != nil {
				t.Fatal(err)
			}
			f.h.harness.keyStore, f.h.harness.keys = store, map[string]modelKey{"fake": {value: testModelKey}}
			for _, name := range []string{"claude", "codex"} {
				w.reports[name].APIKeyProviders = []string{"fake"}
			}
			w.report()
			provider := "other"
			if action == "replace during trial" {
				provider = "fake"
			}
			f.admin(200, "save", map[string]any{"agent": "codex", "revision": 1, "provider": provider, "model": "trial"})
			if provider == "fake" {
				f.admin(200, "validate", map[string]any{"agent": "codex", "revision": 2, "use": true})
			}
			change := map[string]any{"agent": "claude", "revision": 1, "provider": "fake", "model": "scripted"}
			if action != "remove" {
				change["api_key"] = "another-made-up-key"
			} else {
				change["remove_key"] = true
			}
			f.admin(200, "save", change)
			w.wantOffered("pi")
			w.report() // Late success for the previous key.
			w.wantOffered("pi")
			rounds(3, w)
			w.wantOffered("codex", "pi")
			if provider == "fake" {
				s := f.h.harness.agents["codex"].settings
				if s.Status != "passed" || s.Confirmed {
					t.Fatalf("replacement check: status %s, confirmed %t", s.Status, s.Confirmed)
				}
			} else if w.checks != 1 {
				t.Fatalf("got %d checks, want only the shared choice", w.checks)
			}
		})
	}
}

func TestAChangedKeyOfTheModelInUseEndsItsUse(t *testing.T) {
	for name, tc := range map[string]struct {
		change map[string]any
		want   string
	}{
		"replaced with a new model":      {map[string]any{"provider": "fake", "model": "good", "api_key": "another-made-up-key"}, ""},
		"replaced with the same model":   {map[string]any{"provider": "fake", "model": "scripted", "api_key": "another-made-up-key"}, ""},
		"removed":                        {map[string]any{"provider": "fake", "model": "good", "remove_key": true}, ""},
		"a key for the other AI service": {map[string]any{"provider": "other", "model": "good", "api_key": "another-made-up-key"}, "scripted"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newModelTrial(t)
			store, err := newModelKeyStore(filepath.Join(t.TempDir(), "keys.json"), [32]byte{1})
			if err != nil {
				t.Fatal(err)
			}
			m.h.harness.keyStore, m.h.harness.keys = store, map[string]modelKey{"fake": {value: testModelKey}}
			m.w.keys, m.w.reports = []string{"fake", "other"}, map[string]*harnessAgentReport{}
			rounds(2, m.w)
			m.save("bad")
			change := maps.Clone(tc.change)
			change["agent"], change["revision"] = "claude", m.settings()["revision"]
			m.admin(200, "save", change)
			rounds(3, m.w)
			m.wantWork("the key changed", tc.want)
			if job := m.claimed(m.w.boot); tc.want != "" && job["api_key"] != testModelKey {
				t.Fatalf("the job has the wrong key for its model: %v", job)
			}
			if tc.want == "" {
				if got := (&modelTrial{m.restart(), m.w, m.now}).settings(); got["status"] != "unvalidated" || got["in_use"] != nil {
					t.Fatal("a restart brought it back")
				}
			}
			m.test(true)
			rounds(3, m.w)
			m.wantWork("the test passed", change["model"].(string))
		})
	}
}

func TestTheModelInUseSurvivesARestart(t *testing.T) {
	m := newModelTrial(t)
	m.save("bad")
	m.test(true)
	rounds(3, m.w)
	data, _ := os.ReadFile(m.file)
	// What a Controller from before in_use reads: the newest choice, not confirmed.
	var older struct {
		Agents map[string]struct {
			Model     string
			Confirmed bool
		}
	}
	if json.Unmarshal(data, &older) != nil || older.Agents["claude"].Model != "bad" || older.Agents["claude"].Confirmed {
		t.Fatalf("settings file = %s", data)
	}
	m = m.restarted()
	m.wantWork("before the first check", "")
	rounds(3, m.w)
	m.wantWork("checked again", "scripted")
	m.wantSettings("checked again", "bad", "unvalidated", false, "scripted")
	m.save("good")
	m.test(true)
	rounds(3, m.w)
	m.wantWork("the new one passed", "good")
	if data, _ := os.ReadFile(m.file); strings.Contains(string(data), "in_use") {
		t.Fatalf("settings file = %s", data)
	}
}

// An agent can leave its program's own model for a chosen one, and the other way round.
func TestAProgramsOwnModelStaysInUseToo(t *testing.T) {
	m := newModelTrial(t)
	m.w.makes = true
	rounds(2, m.w)
	m.admin(200, "save", map[string]any{"agent": "claude", "revision": 1})
	m = m.restarted()
	rounds(3, m.w)
	m.wantWork("the own model is not tested", "scripted")
	m.test(true)
	rounds(3, m.w)
	if job := m.claimed(m.w.boot); job == nil || job["model"] != "" {
		t.Fatalf("a job runs with %v, want the program's own model", job)
	}
	m.save("bad")
	m = m.restarted()
	rounds(3, m.w)
	if got, _ := m.settings()["in_use"].(map[string]any); got == nil || got["provider"] != "" || got["model"] != "" {
		t.Fatalf("settings %v, want the program's own model in use", m.settings())
	}
	if job := m.claimed(m.w.boot); job == nil || job["model"] != "" {
		t.Fatalf("a job runs with %v, want the program's own model", job)
	}
}

func TestASettingsFileWithABadModelInUseIsRefused(t *testing.T) {
	for _, entry := range []string{
		`{"revision":2,"provider":"fake","model":"good","in_use":{"revision":2,"provider":"fake","model":"scripted"}}`,
		`{"revision":2,"provider":"fake","model":"good","in_use":{"revision":1,"provider":"fake"}}`,
		`{"revision":2,"provider":"fake","model":"good","confirmed":true,"in_use":{"revision":1,"provider":"fake","model":"scripted"}}`,
	} {
		h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
		h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "harness.json")
		if err := os.WriteFile(h.config.HarnessSettingsFile, []byte(`{"agents":{"claude":`+entry+`}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if h.loadHarnessSettings() == nil {
			t.Errorf("loaded %s", entry)
		}
	}
}

func TestOldResultsAndOldPagesDoNotChangeTheNewestChoice(t *testing.T) {
	m := newModelTrial(t)
	m.save("bad")
	first := m.test(true)
	stale := map[string]any{"agent": "claude", "revision": first["revision"], "provider": "fake", "model": "bad"}
	m.save("good")
	second := m.test(true)
	// Somebody who still sees the first choice cannot save over the second.
	m.admin(409, "save", stale)
	m.w.tell(first["revision"], first["validation"], "passed")
	m.w.tell(second["revision"], first["validation"], "failed")
	m.wantSettings("late results", "good", "pending", false, "scripted")
	m.wantWork("late results", "scripted")
	rounds(3, m.w)
	m.w.tell(first["revision"], first["validation"], "failed")
	m.wantSettings("the second passed", "good", "passed", true, "")
	m.wantWork("the second passed", "good")
}

func TestEachWorkerKeepsTheOldModelByItsOwnCheck(t *testing.T) {
	m := newModelTrial(t)
	b := m.join("worker-b", "boot-b", map[string]string{"claude": "passed"})
	m.save("good")
	m.test(false)
	rounds(1, b)
	b.wantOffered()
	rounds(3, b)
	b.wantOffered("claude")
	m.wantWork("worker-b joined and tested both", "scripted")
	if b.checks != 2 {
		t.Fatalf("worker-b checked %d times, want each model once", b.checks)
	}
}

func TestAWorkerIsNotToldAboutTheModelInUse(t *testing.T) {
	m := newModelTrial(t)
	m.save("bad")
	data, _ := json.Marshal(harnessReport{WorkerID: m.w.id, BootID: m.w.boot, Agents: []harnessAgentReport{*m.w.reports["claude"]}})
	response := remoteRequest(m.h, "/v1/worker/harness", string(data), remoteTestSecret)
	if job, _ := json.Marshal(m.claimed(m.w.boot)); response.Code != 200 || strings.Contains(response.Body.String()+string(job), "in_use") {
		t.Fatalf("an older Worker refuses in_use: %s %s", response.Body, job)
	}
}
