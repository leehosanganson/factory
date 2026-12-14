package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// sourcesTestHandler is a notebook handler whose folder report holds the notebook plan and the plain project site.
func sourcesTestHandler(t *testing.T) *Handler {
	t.Helper()
	handler, _ := sourcesTestHandlerAt(t, true)
	return handler
}

// sourcesTestHandlerAt returns the handler and its clock, after a folder report from a Worker that
// takes sources or not.
func sourcesTestHandlerAt(t *testing.T, takesSources bool) (*Handler, *time.Time) {
	t.Helper()
	clock := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", NotebookSources: takesSources, Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
		{Name: "site", State: "ready", Versioned: true},
	}})
	return handler, &clock
}

func postHandOff(handler *Handler, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/threads", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(response, req)
	return response
}

func TestHandOffWithSourcesStoresThemOnTheJob(t *testing.T) {
	handler := sourcesTestHandler(t)
	response := postHandOff(handler, `{"repository":"plan","task":"Summarise","sources":["paper.pdf","Prices 2026.csv"]}`, "sources-ok")
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
	}
	var created struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	stored, err := handler.manager.Get(created.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored.Request.Sources, []string{"paper.pdf", "Prices 2026.csv"}) {
		t.Fatalf("stored sources = %v", stored.Request.Sources)
	}
	// The same key with other sources is a different request.
	if again := postHandOff(handler, `{"repository":"plan","task":"Summarise","sources":["paper.pdf"]}`, "sources-ok"); again.Code != http.StatusConflict {
		t.Fatalf("same key with other sources: status = %d body = %s, want 409", again.Code, again.Body.String())
	}
}

func TestHandOffRefusesBadSources(t *testing.T) {
	handler := sourcesTestHandler(t)
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = `"f` + strings.Repeat("x", i) + `.txt"`
	}
	cases := map[string]string{
		"traversal":    `{"repository":"plan","task":"x","sources":["../secret.pdf"]}`,
		"folder":       `{"repository":"plan","task":"x","sources":["a/b.pdf"]}`,
		"hidden":       `{"repository":"plan","task":"x","sources":[".env.txt"]}`,
		"type":         `{"repository":"plan","task":"x","sources":["run.sh"]}`,
		"duplicate":    `{"repository":"plan","task":"x","sources":["a.pdf","a.pdf"]}`,
		"too many":     `{"repository":"plan","task":"x","sources":[` + strings.Join(tooMany, ",") + `]}`,
		"not notebook": `{"repository":"site","task":"x","sources":["a.pdf"]}`,
		"not a list":   `{"repository":"plan","task":"x","sources":"a.pdf"}`,
	}
	for name, body := range cases {
		if response := postHandOff(handler, body, "bad-"+name); response.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d body = %s, want 400", name, response.Code, response.Body.String())
		}
	}
}

func TestFollowUpRefusesSources(t *testing.T) {
	handler := sourcesTestHandler(t)
	manager := handler.manager.(*restjobs.LocalManager)
	_, threadID := completeThreadJob(t, manager, "sources-first", "", "plan", nil)
	if response := postFollowup(handler, threadID, `{"repository":"plan","task":"more","sources":["a.pdf"]}`, "sources-more"); response.Code != http.StatusBadRequest {
		t.Fatalf("follow-up with sources: status = %d body = %s", response.Code, response.Body.String())
	}
}

func TestSourcesListQueuesItsCall(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	response, call := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/sources", "", notebookResultDTO{OK: true, Message: "Listed.", Data: json.RawMessage(`{"sources":[{"file":"paper.pdf","size":12}],"truncated":false,"skipped":[]}`)})
	if call.Kind != "list_sources" || call.Notebook != "plan" || response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"file":"paper.pdf"`) || !strings.Contains(response.Body.String(), `"folder":"projects/plan/sources"`) {
		t.Fatalf("call = %+v status = %d body = %s", call, response.Code, response.Body.String())
	}
	if refused := operatorRequest(handler, http.MethodPost, "/v1/folder/notebooks/plan/sources", "{}"); refused.Code != http.StatusNotFound {
		t.Fatalf("POST sources status = %d, want 404", refused.Code)
	}
}

func TestReviewNamesTheSourcesTheHandOffGave(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	job, _, err := handler.manager.AdmitAs("review-sources", "alice", restjobs.Request{Repository: "plan", Task: "Summarise", Sources: []string{"paper.pdf"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := handler.manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	response, _ := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+job.ID, "", notebookResultDTO{OK: true, Message: "Reviewed.", Data: json.RawMessage(`{"kept":false,"pages":[],"truncated":false}`)})
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"sources":["paper.pdf"]`) {
		t.Fatalf("review status = %d body = %s", response.Code, response.Body.String())
	}
}

// sourcesClaim admits a hand-off with sources and claims it as a folder Worker that sends the given notebook_sources flag.
func sourcesClaim(t *testing.T, notebookSources bool) (*httptest.ResponseRecorder, *followupClaimStore) {
	t.Helper()
	handler := sourcesTestHandler(t)
	manager := handler.manager.(*restjobs.LocalManager)
	if _, _, err := manager.AdmitThreadAs("claim-sources", "admin", restjobs.Request{Repository: "plan", Task: "Summarise", Sources: []string{"paper.pdf"}}); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	claim.Attempt.WorkerID, claim.Attempt.BootID = "worker-one", "boot-one"
	claim.Attempt.Generation, claim.Attempt.OwnerToken = 1, strings.Repeat("a", 64)
	store := &followupClaimStore{claim: claim}
	handler.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}
	handler.config.RepositoryAliases = map[string]struct{}{"widget": {}}
	handler.config.MaxTaskBytes = 4096
	flag := ""
	if notebookSources {
		flag = `,"notebook_sources":true`
	}
	body := `{"claim_id":"claim-sources","worker_id":"worker-one","boot_id":"boot-one","repositories":["widget"],"thread_sessions":true,"execution_ready":true,"folder_projects":true` + flag + `}`
	req := httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.remoteClaim(response, req, store)
	return response, store
}

// The claim JSON a Worker that takes sources reads carries the sources of a hand-off.
func TestSourcesAppearInTheClaimJSON(t *testing.T) {
	response, store := sourcesClaim(t, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"sources":["paper.pdf"]`) || store.finishCalls != 0 {
		t.Fatalf("claim status = %d body = %s finishes = %d", response.Code, response.Body.String(), store.finishCalls)
	}
}

// A Worker that does not say it takes sources never gets a hand-off with sources: the job fails at the claim.
func TestAClaimFromAWorkerWithoutSourcesFailsTheHandOff(t *testing.T) {
	response, store := sourcesClaim(t, false)
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Fatalf("claim status = %d body = %s, want 204 with no job", response.Code, response.Body.String())
	}
	if store.finishCalls != 1 || store.finishStatus != restjobs.StatusFailed || !validRemoteEvidence(store.finishEvidence) {
		t.Fatalf("finish calls = %d status = %s evidence = %+v, want one failed finish", store.finishCalls, store.finishStatus, store.finishEvidence)
	}
}

func TestHandOffWithSourcesNeedsAWorkerThatTakesThem(t *testing.T) {
	handler, _ := sourcesTestHandlerAt(t, false)
	response := postHandOff(handler, `{"repository":"plan","task":"x","sources":["a.pdf"]}`, "old-worker")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "The Worker for this notebook is too old to give the agent sources.") {
		t.Fatalf("old Worker: status = %d body = %s", response.Code, response.Body.String())
	}
	if plain := postHandOff(handler, `{"repository":"plan","task":"x"}`, "old-worker-plain"); plain.Code != http.StatusAccepted {
		t.Fatalf("a hand-off without sources on an old Worker: status = %d body = %s", plain.Code, plain.Body.String())
	}
}

func TestHandOffWithSourcesOnAStaleReportSaysTheNotebookIsUnreachable(t *testing.T) {
	handler, clock := sourcesTestHandlerAt(t, true)
	*clock = clock.Add(folderReportTTL + time.Second)
	// Admission refuses a repository the stale report no longer lists before it reads the sources, so this
	// is the report going stale between those two reads.
	message := handler.notebookSourcesError(restjobs.Request{Repository: "plan", Task: "x", Sources: []string{"a.pdf"}})
	if !strings.Contains(message, "can't be reached right now") {
		t.Fatalf("stale report message = %q", message)
	}
}
