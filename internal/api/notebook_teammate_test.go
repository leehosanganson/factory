package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func teammateRequest(h *Handler, id, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "hand-off")
	response := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(response, req, restserver.Principal{ID: id, Role: "submitter"})
	return response
}

func teammateNotebookCall(t *testing.T, h *Handler, method, path, body, kind, data string) string {
	t.Helper()
	notebookWorkerSync(h)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- teammateRequest(h, "alice", method, "/v1/folder/notebooks"+path, body)
	}()
	call := awaitNotebookCall(t, h)
	if call.Kind != kind {
		t.Fatalf("%s %s: got %s, want %s", method, path, call.Kind, kind)
	}
	notebookWorkerSync(h, notebookResultDTO{ID: call.ID, OK: true, Message: "Done.", Data: json.RawMessage(data)})
	response := <-answered
	if response.Code != http.StatusOK && response.Code != http.StatusCreated {
		t.Fatalf("%s %s: %d %s", method, path, response.Code, response.Body.String())
	}
	return response.Body.String()
}

func TestTeammateSharedNotebook(t *testing.T) {
	h := sourcesTestHandler(t)
	const root = "/v1/folder/notebooks"
	anonymous := httptest.NewRecorder()
	h.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, root, nil))
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("signed-out list = %d", anonymous.Code)
	}
	teammateNotebookCall(t, h, "POST", "", `{"title":"Garden"}`, "create", `{"name":"garden","title":"Garden"}`)
	list := teammateRequest(h, "alice", "GET", root, "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"garden"`) || !strings.Contains(list.Body.String(), `"plan"`) || strings.Contains(list.Body.String(), `"site"`) {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
	const page = "/plan/pages/a.md"
	teammateNotebookCall(t, h, "GET", "/plan/pages", "", "list_pages", `{"pages":[{"file":"a.md"}]}`)
	teammateNotebookCall(t, h, "GET", page, "", "read_page", `{"content":"First"}`)
	teammateNotebookCall(t, h, "PUT", page, `{"content":"Second","base_hash":"`+strings.Repeat("b", 64)+`"}`, "save_page", `{"page":{"file":"a.md"}}`)
	teammateNotebookCall(t, h, "POST", "/plan/sources", uploadBody("a.txt", 0, []byte("hi"), true), "add_source", `{"done":true}`)
	teammateNotebookCall(t, h, "GET", "/plan/download/plan.docx", "", "read_page", `{"page":{"file":"plan.md"},"content":"First"}`)
	const version = `{"who":"Factory","description":"Kept private task"}`
	listBody := teammateNotebookCall(t, h, "GET", page+"/history", "", "history", `{"versions":[`+version+`]}`)
	old := teammateNotebookCall(t, h, "GET", page+"/history/"+strings.Repeat("a", 40), "", "read_version", `{"version":`+version+`,"content":"First"}`)
	if strings.Contains(listBody+old, "private task") || !strings.Contains(listBody, "Factory") || !strings.Contains(old, "First") {
		t.Fatalf("history = %s, version = %s", listBody, old)
	}
}

func TestTeammateNotebookHandOffAndReview(t *testing.T) {
	h := sourcesTestHandler(t)
	manager := h.manager.(*restjobs.LocalManager)
	response := teammateRequest(h, "alice", "POST", "/v1/threads", `{"repository":"plan","task":"Alice's draft","criteria":["Add page"]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("hand-off = %d %s", response.Code, response.Body.String())
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil || claim.Job.Submitter != "alice" || !strings.Contains(response.Body.String(), claim.Job.ID) {
		t.Fatalf("claimed hand-off = %+v, %v", claim, err)
	}
	var created struct{ Thread struct{ ID string } }
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	lines, err := manager.ThreadCriteria(t.Context(), created.Thread.ID)
	if err != nil || len(lines) != 1 {
		t.Fatal(err, lines)
	}
	_, format := restjobs.CriteriaInstructions(claim.Attempt.CriteriaPrompt())
	i := strings.LastIndexByte(format.Prompt, '\n')
	if i < 0 {
		t.Fatal("missing criteria")
	}
	reply := lines[0].ID + ": done" + format.Prompt[i:]
	claim.Attempt.ReadCriteriaReport(&restjobs.VerificationEvidence{}, restjobs.ParseCriteria(reply, format, false, strings.TrimSpace))
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	lines, err = manager.ThreadCriteria(t.Context(), created.Thread.ID)
	if err != nil || !lines[0].Checked || lines[0].CheckedByKind != "agent" {
		t.Fatal(err, lines)
	}
	if _, _, err := manager.AdmitThreadAs("private", "admin", restjobs.Request{Repository: "plan", Task: "Private request"}); err != nil {
		t.Fatal(err)
	}
	working := teammateNotebookCall(t, h, "GET", "/working", "", "working", `{"short_ids":["`+claim.Job.ID[:8]+`"]}`)
	var view workingResponse
	if json.Unmarshal([]byte(working), &view) != nil || len(view.HandOffs) != 1 || !view.HandOffs[0].ChangesWaiting || view.HandOffs[0].Request != "Alice's draft" || view.Counts.Total != 1 || strings.Contains(working, "Private request") {
		t.Fatalf("working = %s", working)
	}
	result := "/plan/results/" + claim.Job.ID
	for _, action := range []string{"", "/keep", "/discard", "/restore-before", "/combine", "/choose"} {
		method := "POST"
		if action == "" {
			method = "GET"
		}
		if denied := teammateRequest(h, "bob", method, "/v1/folder/notebooks"+result+action, ""); denied.Code != http.StatusNotFound {
			t.Fatalf("other teammate %s = %d %s", action, denied.Code, denied.Body.String())
		}
	}
	admin, _ := historyAnswer(t, h, "GET", "/v1/folder/notebooks"+result, "", notebookResultDTO{OK: true, Message: "Reviewed.", Data: json.RawMessage(`{"kept":false}`)})
	if admin.Code != http.StatusOK {
		t.Fatalf("operator review = %d", admin.Code)
	}
	teammateNotebookCall(t, h, "GET", result, "", "review", `{"kept":false}`)
	teammateNotebookCall(t, h, "POST", result+"/keep", "", "keep", `{"done":true}`)
}

// teammateWants sends a request as a teammate and compares the status.
func teammateWants(t *testing.T, h *Handler, id string, status int, method, path, body string) string {
	t.Helper()
	response := teammateRequest(h, id, method, "/v1/folder/notebooks"+path, body)
	if response.Code != status {
		t.Fatalf("%s %s %s = %d %s, want %d", id, method, path, response.Code, response.Body.String(), status)
	}
	return response.Body.String()
}

func TestTeammateWorksInADatabaseNotebook(t *testing.T) {
	h := noteSourcesHandler(t)
	anonymous := httptest.NewRecorder()
	h.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/v1/folder/notebooks", nil))
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("signed-out list = %d", anonymous.Code)
	}
	teammateWants(t, h, "alice", http.StatusCreated, "POST", "", `{"title":"Garden"}`)
	if list := teammateWants(t, h, "alice", http.StatusOK, "GET", "", ""); !strings.Contains(list, `"title":"Garden"`) || !strings.Contains(list, `"name":"plan"`) || strings.Contains(list, `"site"`) {
		t.Fatalf("list = %s", list)
	}
	const page = "/plan/pages/a.md"
	teammateWants(t, h, "alice", http.StatusOK, "PUT", page, `{"content":"First","base_hash":""}`)
	if pages := teammateWants(t, h, "alice", http.StatusOK, "GET", "/plan/pages", ""); !strings.Contains(pages, `"file":"a.md"`) {
		t.Fatalf("pages = %s", pages)
	}
	if read := teammateWants(t, h, "alice", http.StatusOK, "GET", page, ""); !strings.Contains(read, `"content":"First"`) {
		t.Fatalf("read = %s", read)
	}
	teammateWants(t, h, "alice", http.StatusOK, "PUT", page, `{"content":"Second","base_hash":"`+textHash("First")+`"}`)
	teammateWants(t, h, "alice", http.StatusOK, "POST", "/plan/sources", uploadBody("a.txt", 0, []byte("hi"), true))
	if sources := teammateWants(t, h, "alice", http.StatusOK, "GET", "/plan/sources", ""); !strings.Contains(sources, `"a.txt"`) {
		t.Fatalf("sources = %s", sources)
	}
	teammateWants(t, h, "alice", http.StatusOK, "GET", "/plan/download/a.docx", "")
	history := teammateWants(t, h, "alice", http.StatusOK, "GET", page+"/history", "")
	first := teammateWants(t, h, "alice", http.StatusOK, "GET", page+"/history/"+noteVersionID(1), "")
	if strings.Count(history, `"id"`) != 2 || !strings.Contains(history, `"who":"you"`) || !strings.Contains(first, `"content":"First"`) {
		t.Fatalf("history = %s, first = %s", history, first)
	}
}

func TestTeammateHandsOffAndReviewsOnlyTheirOwnDatabaseWork(t *testing.T) {
	h := noteSourcesHandler(t)
	notes := h.notes.(*memoryNotes)
	manager := h.manager.(*restjobs.LocalManager)
	response := teammateRequest(h, "alice", "POST", "/v1/threads", `{"repository":"plan","task":"Alice's draft"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("hand-off = %d %s", response.Code, response.Body.String())
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil || claim.Job.Submitter != "alice" || !strings.Contains(response.Body.String(), claim.Job.ID) {
		t.Fatalf("claimed hand-off = %+v, %v", claim, err)
	}
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	notes.waitForReview("plan", claim.Job.ID)
	if _, _, err := manager.AdmitThreadAs("private", "admin", restjobs.Request{Repository: "plan", Task: "Private request"}); err != nil {
		t.Fatal(err)
	}
	working := teammateWants(t, h, "alice", http.StatusOK, "GET", "/working", "")
	var view workingResponse
	if json.Unmarshal([]byte(working), &view) != nil || len(view.HandOffs) != 1 || !view.HandOffs[0].ChangesWaiting || view.HandOffs[0].Request != "Alice's draft" || view.Counts.Total != 1 || strings.Contains(working, "Private request") {
		t.Fatalf("working = %s", working)
	}
	result := "/plan/results/" + claim.Job.ID
	teammateWants(t, h, "bob", http.StatusNotFound, "GET", result, "")
	teammateWants(t, h, "bob", http.StatusNotFound, "POST", result+"/decide", `{"decisions":[]}`)
	if admin := operatorRequest(h, "GET", "/v1/folder/notebooks"+result, ""); admin.Code != http.StatusOK {
		t.Fatalf("operator review = %d %s", admin.Code, admin.Body.String())
	}
	teammateWants(t, h, "alice", http.StatusOK, "GET", result, "")
	teammateWants(t, h, "alice", http.StatusOK, "POST", result+"/decide", `{"decisions":[]}`)
	if !notes.results[claim.Job.ID].Done {
		t.Fatal("the decision of the teammate was not kept")
	}
}
