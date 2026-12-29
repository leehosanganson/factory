package restapi

import (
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
	if f.profile(first).Capabilities != nil {
		t.Fatal("old setup survived move")
	}
	now = now.Add(workerFreshness)
	if r := f.profile(second).Capabilities; !r.Stale || r.Items[0].State != "unknown" {
		t.Fatalf("old report: %+v", r)
	}
	w.boot = "next"
	w.reports["claude"].Capabilities = nil
	w.report()
	if f.profile(second).Capabilities != nil {
		t.Fatal("old boot survived")
	}
}

func TestCapabilityValidation(t *testing.T) {
	body := `{"worker_id":"worker","boot_id":"boot","agents":[{"name":"pi","adapter":"pi","result":"idle","capabilities":[{"id":"git","kind":"tool","label":"Git","state":"available"}]}]}`
	for _, bad := range []string{"<tag>", "/path", strings.Repeat("a", 65), "bad\nname"} {
		h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
		if got := remoteRequest(h, "/v1/worker/harness", strings.Replace(body, "Git", bad, 1), remoteTestSecret).Code; got != 400 {
			t.Errorf("invalid label: %d", got)
		}
	}
}
