package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestUsageOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	for _, project := range []string{"widget", limitedProject} {
		_, _, err := w.store.AdmitAs(w.key(), "alice", restjobs.Request{Repository: project, Task: "test", Agent: "codex"})
		w.check(err)
		var a restjobs.AttemptClaim
		if pg, ok := w.store.leakDatabase.(*restjobs.PostgresStore); ok {
			// PostgreSQL gives a run that names an agent only to a Worker with that agent.
			a, err = pg.ClaimRemoteAttemptWithHarness(t.Context(), "claim-"+project, "worker-one", "boot-one", []string{project}, false, []string{"codex"}, []restjobs.HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "test"}})
		} else {
			a, err = w.store.ClaimNextAttempt()
		}
		w.check(err)
		w.check(w.store.RecordVerificationEvidenceForAttempt(a.Attempt, restjobs.VerificationEvidence{Run: &restjobs.RunSummary{Isolation: "process", Usage: &restjobs.ModelUsage{Input: new(int64(7)), Cached: new(int64(0))}}}))
		w.check(w.store.FinishAttempt(a.Attempt, restjobs.StatusSucceeded))
	}
	w.limit("alice")
	now := time.Now().UTC()
	path := "/v1/usage?from=" + now.Add(-time.Hour).Format(time.RFC3339) + "&to=" + now.Add(time.Hour).Format(time.RFC3339)
	if got := w.ask(signedOut, "GET", path, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", got.Code)
	}
	// Read both views of the same runs at once. Do not share the test helper's key counter.
	results := map[string]chan []byte{}
	for _, id := range []string{"alice", "bob"} {
		ch := make(chan []byte, 1)
		results[id] = ch
		go func() { ch <- w.askWith(leakCaller{id, true}, "GET", path, "", "", 1).Body.Bytes() }()
	}
	for id, ch := range results {
		t.Run(id, func(t *testing.T) {
			body := <-ch
			var totals restjobs.UsageTotals
			if err := json.Unmarshal(body, &totals); err != nil {
				t.Fatal(err)
			}
			n := 1
			if id == "alice" {
				n = 2
			}
			a := totals.ByAgent["codex"]
			if len(totals.ByProject) != n || a.Runs != n || a.Input == nil || *a.Input != int64(n*7) || a.Output != nil || a.Cached == nil || *a.Cached != 0 || strings.Contains(string(body), leakMarker) != (n == 2) {
				t.Fatalf("totals %s", body)
			}
		})
	}
	caller := leakCaller{"bob", true}
	empty := w.ask(caller, "GET", "/v1/usage?from=2024-01-01T01:00:00.123%2B01:00&to=2025-01-01T00:00:00.123Z", "")
	var totals restjobs.UsageTotals
	if empty.Code != 200 || json.Unmarshal(empty.Body.Bytes(), &totals) != nil || totals.ByAgent == nil || totals.ByProject == nil || len(totals.ByAgent)+len(totals.ByProject) != 0 {
		t.Fatalf("empty range: %d %s", empty.Code, empty.Body)
	}
	for _, query := range []string{"", "?from=bad&to=bad", "?from=2024-01-01T00:00:00Z&from=2024-01-02T00:00:00Z&to=2024-01-03T00:00:00Z", "?from=2025-01-01T00:00:00Z&to=2024-01-01T00:00:00Z", "?from=2020-01-01T00:00:00Z&to=2024-01-01T00:00:00Z"} {
		if got := w.ask(caller, "GET", "/v1/usage"+query, ""); got.Code != http.StatusBadRequest {
			t.Errorf("range %s: %d", query, got.Code)
		}
	}
	w.store.fail.Store(true)
	if got := w.ask(caller, "GET", path, ""); got.Code < 500 || strings.Contains(got.Body.String(), "by_project") {
		t.Fatalf("failed access: %d %s", got.Code, got.Body)
	}
}

func TestUsageCoverage(t *testing.T) {
	w := newLeakWorld(t)
	for _, u := range []*restjobs.ModelUsage{nil, {Model: "only"}, {Output: new(int64(0))}} {
		agent := ""
		if u != nil {
			agent = "codex"
		}
		_, _, err := w.store.AdmitAs(w.key(), "alice", restjobs.Request{Repository: "widget", Task: "test", Agent: agent})
		w.check(err)
		a, err := w.store.ClaimNextAttempt()
		w.check(err)
		w.check(w.store.RecordVerificationEvidenceForAttempt(a.Attempt, restjobs.VerificationEvidence{Run: &restjobs.RunSummary{Isolation: "process", Usage: u}}))
		w.check(w.store.FinishAttempt(a.Attempt, restjobs.StatusSucceeded))
	}
	now := time.Now().UTC()
	path := "/v1/usage?from=" + now.Add(-time.Hour).Format(time.RFC3339) + "&to=" + now.Add(time.Hour).Format(time.RFC3339)
	for _, caller := range []leakCaller{{"admin", true}, {"bob", false}} {
		res := w.ask(caller, "GET", path, "")
		var totals restjobs.UsageTotals
		w.check(json.Unmarshal(res.Body.Bytes(), &totals))
		g := totals.ByProject["widget"]
		if res.Code != 200 || g.Runs != 3 || g.Reported != 1 || g.Output == nil || *g.Output != 0 || g.Input != nil || totals.ByAgent[""] != (restjobs.UsageTotal{Runs: 1}) || totals.ByAgent["codex"].Reported != 1 {
			t.Errorf("%v: %d %s", caller, res.Code, res.Body)
		}
	}
}

func TestRemoteFinishUsage(t *testing.T) {
	for _, mode := range []string{"", "unknown"} {
		store := &remoteWorkerStoreFake{}
		body := `{"generation":1,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","status":"succeeded","evidence":{"checks":[],"limitations":[],"isolation":"` + mode + `","usage":{"output":1}}}`
		res := remoteRequest(newRemoteWorkerHandler(t, store), "/v1/worker/attempts/"+remoteTestJobID+"/finish", body, remoteTestSecret)
		if res.Code != 400 || store.storedFinish {
			t.Errorf("accepted isolation %q: %d", mode, res.Code)
		}
	}
	for _, usage := range []string{`{"model":"pi-v1","input":1000000000,"cached":0}`, `{"output":-1}`, `{"input":1000000001}`, `{"model":"` + strings.Repeat("a", 129) + `"}`, `{"model":"bad name"}`, `{"output":1.5}`, `{}`} {
		store := &remoteWorkerStoreFake{}
		body := `{"generation":1,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","status":"succeeded","evidence":{"checks":[],"limitations":[],"isolation":"sandbox","usage":` + usage + `}}`
		res := remoteRequest(newRemoteWorkerHandler(t, store), "/v1/worker/attempts/"+remoteTestJobID+"/finish", body, remoteTestSecret)
		if strings.Contains(usage, "pi-v1") {
			run := projectRun(store.storedEvidence.Run)
			if res.Code != 200 || run == nil || run.Usage == nil || run.Usage.Model != "pi-v1" || run.Usage.Input == nil || *run.Usage.Input != 1000000000 || run.Usage.Output != nil {
				t.Fatalf("finish: %d %+v", res.Code, run)
			}
		} else if res.Code != 400 || store.storedFinish {
			t.Errorf("accepted %s: %d", usage, res.Code)
		}
	}
}
