package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type researchClaimStore struct {
	followupClaimStore
	notebooks []string
}

func (s *researchClaimStore) ClaimRemoteAttemptWithFolders(_ context.Context, _, _, _ string, _ []string, folders restjobs.FolderEligibility, _ bool, _ []string, _ []restjobs.HarnessSelection) (restjobs.AttemptClaim, error) {
	s.notebooks = folders.ResearchNotebooks
	return s.claim, nil
}

func TestNotebookWebResearchAvailability(t *testing.T) {
	handler, clock := sourcesTestHandlerAt(t, true)
	check := func(want bool) {
		t.Helper()
		response, _ := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/sources", "", notebookResultDTO{OK: true, Data: json.RawMessage(`{"sources":[],"web_research":true}`)})
		var listing struct {
			WebResearch bool `json:"web_research"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &listing) != nil || listing.WebResearch != want {
			t.Fatalf("want web_research=%t, got %d %s", want, response.Code, response.Body.String())
		}
	}
	check(false)
	report := folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", WebResearch: true, Projects: []FolderProject{{Name: "other", State: "ready", Kind: "notebook"}}}
	handler.folders.sync(report)
	check(false)
	report.Projects[0] = FolderProject{Name: "plan", State: "needs_setup", Kind: "notebook"}
	handler.folders.sync(report)
	check(false)
	report.Projects[0].State = "ready"
	handler.folders.sync(report)
	check(true)
	*clock = clock.Add(folderReportTTL + time.Second)
	if handler.folders.offersWebResearch("plan") {
		t.Fatal("a Worker that is gone still offers web research")
	}
}

func TestNotebookWebResearchConflictingRepository(t *testing.T) {
	handler, _ := sourcesTestHandlerAt(t, true)
	handler.config.RepositoryAliases["plan"] = struct{}{}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", WebResearch: true, Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
	}})
	listing, _ := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/sources", "", notebookResultDTO{OK: true, Data: json.RawMessage(`{"sources":[]}`)})
	var fields map[string]json.RawMessage
	if listing.Code != http.StatusOK || json.Unmarshal(listing.Body.Bytes(), &fields) != nil || string(fields["web_research"]) != "false" {
		t.Fatalf("want web_research=false, got %d %s", listing.Code, listing.Body.String())
	}
	response := postHandOff(handler, `{"repository":"plan","task":"Find examples","web_research":true}`, "conflict")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Request is invalid.") {
		t.Fatalf("conflicting repository: %d %s", response.Code, response.Body.String())
	}
}

func TestNotebookWebResearchAdmissionAndClaim(t *testing.T) {
	handler, clock := sourcesTestHandlerAt(t, true)
	const body = `{"repository":"plan","task":"Find examples","web_research":true}`
	refused := func() {
		t.Helper()
		response := postHandOff(handler, body, "unavailable")
		if response.Code != 400 || !strings.Contains(response.Body.String(), "Web research is not turned on. Ask an admin.") {
			t.Fatalf("unavailable: %d %s", response.Code, response.Body.String())
		}
	}
	refused()
	report := folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", WebResearch: true, Projects: []FolderProject{{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"}, {Name: "site", State: "ready", Versioned: true}}}
	handler.folders.sync(report)
	other := report
	other.WorkerID = "worker-two"
	other.WebResearch = false
	handler.folders.sync(other)
	for _, invalid := range []string{strings.Replace(body, "plan", "site", 1), strings.Replace(body, "true", "null", 1), strings.Replace(body, "true", `"yes"`, 1)} {
		if got := postHandOff(handler, invalid, "bad"); got.Code != 400 {
			t.Fatalf("%s: %d", invalid, got.Code)
		}
	}
	response := postHandOff(handler, body, "research")
	if response.Code != http.StatusAccepted {
		t.Fatalf("submit: %d %s", response.Code, response.Body.String())
	}
	manager := handler.manager.(*restjobs.LocalManager)
	claim, err := manager.ClaimNextAttempt()
	if err != nil || !claim.Job.Request.WebResearch {
		t.Fatalf("stored research: %v, %v", claim.Job.Request.WebResearch, err)
	}
	claim.Attempt.WorkerID, claim.Attempt.BootID = "worker-one", "boot-one"
	claim.Attempt.Generation, claim.Attempt.OwnerToken = 1, strings.Repeat("a", 64)
	other.Projects = []FolderProject{{Name: "other", State: "ready", Versioned: true, Kind: "notebook"}}
	handler.folders.sync(other)
	store := &researchClaimStore{followupClaimStore: followupClaimStore{claim: claim}}
	handler.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}
	handler.config.RepositoryAliases = map[string]struct{}{"widget": {}}
	handler.config.MaxTaskBytes = 4096
	const claimBody = `{"claim_id":"claim-research","worker_id":"worker-one","boot_id":"boot-one","repositories":["widget"],"thread_sessions":true,"execution_ready":true,"folder_projects":true,"web_research":true}`
	getClaim := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(claimBody))
		req.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		handler.remoteClaim(result, req, store)
		return result
	}
	result := getClaim()
	if !slices.Equal(store.notebooks, []string{"plan"}) {
		t.Fatalf("claim research notebooks = %v", store.notebooks)
	}
	var got struct {
		Job remoteJobDTO `json:"job"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &got); err != nil || !got.Job.Request.WebResearch {
		t.Fatalf("claim: %d %s", result.Code, result.Body.String())
	}
	if names := handler.folders.workerFolders(report.WorkerID, "another-boot").ResearchNotebooks; len(names) != 0 {
		t.Fatalf("new boot inherited notebooks: %v", names)
	}
	report.WebResearch = false
	handler.folders.sync(report)
	refused()
	if retry := getClaim(); retry.Code != http.StatusOK || retry.Body.String() != result.Body.String() {
		t.Fatalf("replayed claim changed after readiness loss: %d", retry.Code)
	}
	report.WebResearch = true
	handler.folders.sync(report)
	*clock = clock.Add(folderReportTTL + time.Second)
	other.Projects = report.Projects
	handler.folders.sync(other)
	refused()
}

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
