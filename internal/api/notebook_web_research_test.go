package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestDatabaseNotebookWebResearchNeedsAWorkerThatSearches(t *testing.T) {
	handler := noteSourcesHandler(t)
	const body = `{"repository":"plan","task":"Find examples","web_research":true}`
	offered := func(want bool) {
		t.Helper()
		response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/sources", "")
		var listing struct {
			WebResearch bool `json:"web_research"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &listing) != nil || listing.WebResearch != want {
			t.Fatalf("want web_research=%t, got %d %s", want, response.Code, response.Body.String())
		}
	}
	offered(false)
	if response := postHandOff(handler, body, "unavailable"); response.Code != 400 || !strings.Contains(response.Body.String(), webResearchOff) {
		t.Fatalf("unavailable: %d %s", response.Code, response.Body.String())
	}
	handler.harness.mu.Lock()
	handler.harness.isolation = map[string]workerIsolation{"web": {seen: handler.now(), noteResearch: true}}
	handler.harness.mu.Unlock()
	offered(true)
	for _, invalid := range []string{strings.Replace(body, "plan", "site", 1), strings.Replace(body, "true", "null", 1), strings.Replace(body, "true", `"yes"`, 1)} {
		if got := postHandOff(handler, invalid, "bad"); got.Code != 400 {
			t.Fatalf("%s: %d %s", invalid, got.Code, got.Body.String())
		}
	}
	if response := postHandOff(handler, body, "research"); response.Code != http.StatusAccepted {
		t.Fatalf("submit: %d %s", response.Code, response.Body.String())
	}
	claim, err := handler.manager.(*restjobs.LocalManager).ClaimNextAttempt()
	if err != nil || !claim.Job.Request.WebResearch || claim.Job.Request.Repository != "plan" {
		t.Fatalf("stored research: %+v, %v", claim.Job.Request, err)
	}
}
