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
	_, nonce, ok := strings.Cut(claim.Attempt.CriteriaPrompt(), "FACTORY-CRITERIA-")
	if !ok {
		t.Fatal("missing criteria")
	}
	reply := "FACTORY-CRITERIA-" + nonce + "\n" + lines[0].ID + ": done\nEND-FACTORY-CRITERIA"
	claim.Attempt.ReadCriteriaReport(&restjobs.VerificationEvidence{}, restjobs.ParseCriteria(reply, claim.Attempt.CriteriaPrompt(), false, strings.TrimSpace))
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
