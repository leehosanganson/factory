package restapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCapabilitiesFollowSetup(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed", "pi": "passed"})
	w.moves = true
	first := f.create("First", w.id, "claude")
	second := f.create("Second", w.id, "claude")
	if f.profile(first).Capabilities != nil {
		t.Fatal("older Worker has no report")
	}
	now := time.Now().UTC()
	f.h.now = func() time.Time { return now }
	w.reports["claude"].Capabilities = []Capability{{ID: "gh", Kind: "tool", Label: "GitHub CLI", State: "missing"}}
	rounds(2, w)
	for _, id := range []string{first, second} {
		r := f.profile(id).Capabilities
		if r == nil || r.Stale || !r.ReportedAt.Equal(now) || r.Items[0].State != "missing" || !slices.Contains(w.offered(), id) {
			t.Fatalf("missing tool affected readiness or report: %+v", r)
		}
	}
	response := httptest.NewRecorder()
	f.h.ServeHTTP(response, httptest.NewRequest("GET", "/v1/agents/"+first, nil))
	if response.Code != 401 || strings.Contains(response.Body.String(), "GitHub CLI") {
		t.Fatal("signed-out access to a report")
	}
	f.move(200, first, w.id, "pi", 1)
	w.report() // Includes a late row from the previous setup.
	if f.profile(first).Capabilities != nil {
		t.Fatal("old setup survived move")
	}
	now = now.Add(workerFreshness - time.Second)
	if r := f.profile(second).Capabilities; r.Stale || r.RemainingMS != 1000 {
		t.Fatalf("expected one second left: %+v", r)
	}
	now = now.Add(time.Second)
	if r := f.profile(second).Capabilities; !r.Stale || r.RemainingMS != 0 || r.Items[0].State != "unknown" {
		t.Fatalf("old report: %+v", r)
	}
	w.boot = "next"
	w.reports["claude"].Capabilities = nil
	w.report()
	if f.profile(second).Capabilities != nil {
		t.Fatal("old boot survived")
	}
}

func TestCapabilitiesBoundToWorker(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	id := f.create("Writer", w.id, "claude")
	w.reports["claude"].Capabilities = []Capability{{ID: "git", Label: "Git", Kind: "tool", State: "available"}}
	w.report()
	other := f.join("worker-b", "boot-b", map[string]string{"claude": "passed"})
	other.report()
	other.reports["claude"].Capabilities = []Capability{{ID: "git", Label: "Git", Kind: "tool", State: "missing"}}
	other.report()
	if r := f.profile(id).Capabilities; r == nil || r.Stale || len(r.Items) != 1 || r.Items[0].State != "available" {
		t.Fatalf("wrong Worker: %+v", r)
	}
	if r := f.profile("claude").Capabilities; r == nil || !r.Stale || len(r.Items) != 0 {
		t.Fatalf("ambiguous setup: %+v", r)
	}
}

func TestCapabilitiesRejectManagedRow(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	id := f.create("Writer", w.id, "claude")
	w.reports["claude"].Capabilities = []Capability{{ID: "git", Label: "Git", Kind: "tool", State: "available"}}
	w.report()
	row := *w.reports[id]
	row.Capabilities = []Capability{{ID: "git", Label: "Git", Kind: "tool", State: "missing"}}
	body, _ := json.Marshal(harnessReport{WorkerID: w.id, BootID: w.boot, CreatedAgents: true, Agents: []harnessAgentReport{*w.reports["claude"], row}})
	if got := remoteRequest(f.h, "/v1/worker/harness", string(body), remoteTestSecret).Code; got != 400 {
		t.Fatalf("managed row: %d", got)
	}
	if r := f.profile(id).Capabilities; r == nil || len(r.Items) != 1 || r.Items[0].State != "available" {
		t.Fatalf("managed row replaced setup: %+v", r)
	}
}

func TestCapabilityValidation(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	check := func(want int, items ...Capability) {
		t.Helper()
		row := harnessAgentReport{Name: "pi", Adapter: "pi", Result: "idle", Capabilities: items}
		body, err := json.Marshal(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{row}})
		if err != nil {
			t.Fatal(err)
		}
		if got := remoteRequest(h, "/v1/worker/harness", string(body), remoteTestSecret).Code; got != want {
			t.Errorf("got %d, want %d for %d items starting with %+v", got, want, len(items), items[0])
		}
	}
	item := Capability{ID: "git", Kind: "tool", Label: "Git", State: "available"}
	check(200, item)
	check(400, item, item)
	var many []Capability
	for i := range 33 {
		next := item
		next.ID = fmt.Sprintf("git%d", i)
		many = append(many, next)
	}
	check(200, many[:32]...)
	check(400, many...)
	for _, bad := range []string{"<tag>", "/path", strings.Repeat("a", 65), "bad\nname", " Git", "Git "} {
		invalid := item
		invalid.Label = bad
		check(400, invalid)
	}
	item.State = "invalid"
	check(400, item)
}
