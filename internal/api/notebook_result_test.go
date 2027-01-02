package restapi

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// notebookWordingPattern matches the words no notebook message may show a person.
var notebookWordingPattern = regexp.MustCompile(`(?i)\b(chat(s|ted|ting)?|chatbot(s)?|assistant(s)?|repositor(y|ies)|repos?|branch(es|ed|ing)?|commit(s|ted|ting)?|merg(e|es|ed|ing)|conflict(s|ed|ing)?|revert(s|ed|ing)?|diffs?|git|version[ -]control|pull requests?|ask factory)\b`)

// finishedNotebookJob admits a job in a notebook, runs it to success, and returns its ID.
func finishedNotebookJob(t *testing.T, handler *Handler, key, notebook, task string) string {
	t.Helper()
	job, _, err := handler.manager.AdmitAs(key, "alice", restjobs.Request{Repository: notebook, Task: task})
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
	return job.ID
}

type notebookReviewManager struct {
	restjobs.Manager
	job restjobs.Snapshot
}

func (m notebookReviewManager) Get(id string) (restjobs.Snapshot, error) {
	if id == m.job.ID {
		return m.job, nil
	}
	return m.Manager.Get(id)
}

func TestNotebookReviewRunDetails(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	id := finishedNotebookJob(t, handler, "result-job", "plan", "Draft the plan")
	job, err := handler.manager.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	job.ClaimedAgent = "private-id"
	handler.harness.agents = map[string]*agentHarness{job.ClaimedAgent: {adapter: "claude"}}
	job.Verification = &restjobs.VerificationEvidence{
		Run:         &restjobs.RunSummary{Service: "anthropic", Isolation: restjobs.IsolationSandbox, RunFacts: restjobs.RunFacts{WorkerProfile: "Standard", Program: "Claude Code", ProgramVersion: "2.1.358"}},
		Limitations: []string{restjobs.LimitationNotebookChecksSkipped},
		Reply:       "private reply",
	}
	manager := handler.manager
	review := func() string {
		t.Helper()
		handler.manager = notebookReviewManager{manager, job}
		response, _ := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+id, "", notebookResultDTO{OK: true, Data: json.RawMessage(`{"pages":[],"agent":"private-id","run":{"service":"anthropic"}}`)})
		return strings.TrimSpace(response.Body.String())
	}
	if got := review(); got != `{"kept":false,"pages":[],"truncated":false,"agent":"Claude Code","run":{"service_label":"Anthropic","isolation":"sandbox","worker_profile":"Standard","program":"Claude Code","program_version":"2.1.358"},"checks_skipped":true}` {
		t.Fatalf("unexpected notebook review: %s", got)
	}
	// The operator did not start this job of alice. Another person who may open the notebook does not learn that it exists.
	handler.manager = manager
	got := teammateRequest(handler, "bob", http.MethodGet, "/v1/folder/notebooks/plan/results/"+id, "")
	if job.Submitter != "alice" || got.Code != http.StatusNotFound {
		t.Fatalf("bob reads the review of %s: %d %s", job.Submitter, got.Code, got.Body)
	}
	handler.manager = notebookReviewManager{manager, job}
	_, call := historyAnswer(t, handler, http.MethodPost, "/v1/folder/notebooks/plan/results/"+id+"/keep", "", notebookResultDTO{OK: true, Data: json.RawMessage(`{"done":true}`)})
	var args map[string]string
	if err := json.Unmarshal(call.Args, &args); err != nil {
		t.Fatal(err)
	}
	credits := projectsfolder.DecodeContributors(args["credits"])
	if len(credits) != 1 || credits[0].Agent != "private-id" || credits[0].Label != "Claude Code" || credits[0].Person != "admin" {
		t.Fatalf("keep: %+v", credits)
	}
	job.Verification.Run = nil
	job.ClaimedAgent = "unrecognized-id"
	if got := review(); got != `{"kept":false,"pages":[],"truncated":false,"checks_skipped":true}` {
		t.Fatalf("unexpected older review: %s", got)
	}
}

func TestNotebookResultRoutesQueueTheirCalls(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "result-job", "plan", "Draft the plan")
	base := "/v1/folder/notebooks/plan/results/" + jobID
	short := jobID[:8]

	response, call := historyAnswer(t, handler, http.MethodGet, base, "", notebookResultDTO{OK: true, Message: "Reviewed.", Data: json.RawMessage(`{"kept":false,"pages":[],"truncated":false}`)})
	if call.Kind != "review" || call.Notebook != "plan" || !strings.Contains(string(call.Args), `"short_id":"`+short+`"`) || response.Code != http.StatusOK {
		t.Fatalf("review call=%+v status=%d body=%s", call, response.Code, response.Body.String())
	}

	response, call = historyAnswer(t, handler, http.MethodPost, base+"/keep", "", notebookResultDTO{OK: true, Message: "Kept.", Data: json.RawMessage(`{"done":true}`)})
	if call.Kind != "keep" || !strings.Contains(string(call.Args), `"request":"Draft the plan"`) || !strings.Contains(string(call.Args), `"short_id":"`+short+`"`) || response.Code != http.StatusOK {
		t.Fatalf("keep call=%+v status=%d", call, response.Code)
	}

	response, call = historyAnswer(t, handler, http.MethodPost, base+"/discard", "", notebookResultDTO{OK: true, Message: "Discarded.", Data: json.RawMessage(`{"done":true}`)})
	if call.Kind != "discard" || response.Code != http.StatusOK {
		t.Fatalf("discard call=%+v status=%d", call, response.Code)
	}

	response, call = historyAnswer(t, handler, http.MethodPost, base+"/restore-before", "", notebookResultDTO{OK: true, Message: "Restored.", Data: json.RawMessage(`{"done":true}`)})
	if call.Kind != "restore_before" || response.Code != http.StatusOK {
		t.Fatalf("restore-before call=%+v status=%d", call, response.Code)
	}
}

func TestNotebookResultRefusalsCarryTheirDetails(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "refusal-job", "plan", "Draft the plan")
	base := "/v1/folder/notebooks/plan/results/" + jobID

	clash := `{"pages":["pages/welcome.md"],"base":"` + strings.Repeat("1", 40) + `","mine":"` + strings.Repeat("2", 40) + `","theirs":"` + strings.Repeat("3", 40) + `"}`
	response, _ := historyAnswer(t, handler, http.MethodPost, base+"/keep", "", notebookResultDTO{OK: false, Code: "changes_clash", Message: "Some pages changed both in this notebook and in Factory's result, so the changes clash. Nothing was kept.", Data: json.RawMessage(clash)})
	body := response.Body.String()
	if response.Code != http.StatusConflict || !strings.Contains(body, `"code":"notebook_changes_clash"`) || !strings.Contains(body, `"pages":["pages/welcome.md"]`) || !strings.Contains(body, `"theirs":"333`) || !strings.Contains(body, `"mine":"222`) || !strings.Contains(body, `"base":"111`) {
		t.Fatalf("clash status=%d body=%s", response.Code, body)
	}

	response, _ = historyAnswer(t, handler, http.MethodPost, base+"/restore-before", "", notebookResultDTO{OK: false, Code: "pages_changed", Message: "These pages changed after this result was kept, so nothing was restored. Open History on each page to choose a version.", Data: json.RawMessage(`{"pages":["pages/welcome.md"]}`)})
	body = response.Body.String()
	if response.Code != http.StatusConflict || !strings.Contains(body, `"code":"notebook_pages_changed"`) || !strings.Contains(body, `"pages":["pages/welcome.md"]`) || !strings.Contains(body, "Open History") {
		t.Fatalf("pages changed status=%d body=%s", response.Code, body)
	}

	response, _ = historyAnswer(t, handler, http.MethodPost, base+"/keep", "", notebookResultDTO{OK: false, Code: "result_kept", Message: "This result is already kept. Use Restore instead."})
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "This result is already kept. Use Restore instead.") {
		t.Fatalf("kept status=%d body=%s", response.Code, response.Body.String())
	}

	response, _ = historyAnswer(t, handler, http.MethodPost, base+"/keep", "", notebookResultDTO{OK: false, Code: "result_unsupported", Message: projectsfolder.ErrResultUnsupported.Error()})
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), `"code":"result_unsupported"`) {
		t.Fatalf("unsupported status=%d body=%s", response.Code, response.Body.String())
	}

	response, _ = historyAnswer(t, handler, http.MethodPost, base+"/discard", "", notebookResultDTO{OK: false, Code: "result_restored", Message: projectsfolder.ErrResultRestored.Error()})
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"result_restored"`) {
		t.Fatalf("restored status=%d body=%s", response.Code, response.Body.String())
	}

	response, _ = historyAnswer(t, handler, http.MethodPost, base+"/discard", "", notebookResultDTO{OK: false, Code: "not_found", Message: "This result is no longer saved. It may have been discarded."})
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing result status=%d", response.Code)
	}
}

func TestNotebookResultRefusesBeforeAnyCall(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	done := finishedNotebookJob(t, handler, "done-job", "plan", "Draft the plan")
	elsewhere := finishedNotebookJob(t, handler, "elsewhere-job", "other", "Other notebook")
	queued, _, err := handler.manager.AdmitAs("queued-job", "alice", restjobs.Request{Repository: "plan", Task: "Not run yet"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/v1/folder/notebooks/plan/results/ffffffff-0000-4000-8000-000000000009", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/results/not-a-job", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/results/" + elsewhere, http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/results/" + queued.ID, http.StatusNotFound},
		{http.MethodPost, "/v1/folder/notebooks/plan/results/" + done, http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/results/" + done + "/keep", http.StatusNotFound},
		{http.MethodPost, "/v1/folder/notebooks/plan/results/" + done + "/merge", http.StatusNotFound},
		{http.MethodPost, "/v1/folder/notebooks/plan/results/" + done + "/keep/extra", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/results/" + elsewhere + "/pictures/after/a.png", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/results/" + queued.ID + "/pictures/before/a.png", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/results/" + done + "/pictures/after/welcome.md", http.StatusNotFound},
	}
	for _, tc := range cases {
		response := operatorRequest(handler, tc.method, tc.path, "")
		if response.Code != tc.status {
			t.Fatalf("%s %s: status %d, want %d", tc.method, tc.path, response.Code, tc.status)
		}
	}
	if n := len(handler.notebooks.ops); n != 0 {
		t.Fatalf("refused routes queued %d calls", n)
	}
}

func TestNotebookResultMessagesUsePlainWords(t *testing.T) {
	for _, message := range []string{"This result is already kept. Use Restore instead.", "Some pages changed both in this notebook and in Factory's result, so the changes clash. Nothing was kept.", "These pages changed after this result was kept, so nothing was restored. Open History on each page to choose a version."} {
		if notebookWordingPattern.MatchString(message) {
			t.Fatalf("message %q uses a banned word", message)
		}
	}
}
