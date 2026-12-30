package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// historyAnswer runs one browser request against the notebook routes while a fake Worker
// answers its call with the given result, and returns the browser's response and the call.
func historyAnswer(t *testing.T, handler *Handler, method, path, body string, result notebookResultDTO) (*httptest.ResponseRecorder, notebookOpDeliver) {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	notebookWorkerSync(handler)
	go func() {
		answered <- operatorRequest(handler, method, path, body)
	}()
	call := awaitNotebookCall(t, handler)
	result.ID = call.ID
	notebookWorkerSync(handler, result)
	return <-answered, call
}

func TestNotebookHistoryRoutesQueueTheirCalls(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	version := strings.Repeat("a", 40)
	page := "/v1/folder/notebooks/plan/pages/welcome.md/history"

	response, call := historyAnswer(t, handler, http.MethodGet, page, "", notebookResultDTO{OK: true, Message: "Listed.", Data: json.RawMessage(`{"versions":[{"id":"` + version + `","who":"You","added":2,"removed":1}],"truncated":false}`)})
	if call.Kind != "history" || call.Notebook != "plan" || !strings.Contains(string(call.Args), `"path":"pages/welcome.md"`) {
		t.Fatalf("history call = %+v", call)
	}
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"who":"Before names were recorded"`) || !strings.Contains(response.Body.String(), `"added":2,"removed":1`) {
		t.Fatalf("history status=%d body=%s", response.Code, response.Body.String())
	}

	response, call = historyAnswer(t, handler, http.MethodGet, page+"?latest=true", "", notebookResultDTO{OK: true, Message: "Listed.", Data: json.RawMessage(`{"versions":[{"id":"` + version + `"},{"id":"old"}]}`)})
	if response.Code != 200 || !strings.Contains(string(call.Args), `"latest":"yes"`) || strings.Contains(response.Body.String(), `"old"`) {
		t.Fatal("latest read did not request and return one version")
	}
	response, call = historyAnswer(t, handler, http.MethodGet, page+"/"+version, "", notebookResultDTO{OK: true, Message: "Read.", Data: json.RawMessage(`{"content":"# Old\n"}`)})
	if call.Kind != "read_version" || !strings.Contains(string(call.Args), version) || response.Code != http.StatusOK {
		t.Fatalf("read version call=%+v status=%d", call, response.Code)
	}

	restoreBody := `{"base_hash":"` + strings.Repeat("b", 64) + `"}`
	response, call = historyAnswer(t, handler, http.MethodPost, page+"/"+version+"/restore", restoreBody, notebookResultDTO{OK: false, Code: "page_changed", Message: "This page changed while you were editing. Reload it to see the new version."})
	if call.Kind != "restore_page" || !strings.Contains(string(call.Args), `"base_hash":"`+strings.Repeat("b", 64)) || !strings.Contains(string(call.Args), version) {
		t.Fatalf("restore call = %+v", call)
	}
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "Reload it to see the new version.") {
		t.Fatalf("stale restore status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestHistoryResolvesNamesForEachReader(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	h.config.People = []Person{{ID: "p1", Name: "Old"}, {ID: "p2", Name: "Leo"}}
	writers := []projectsfolder.Contribution{h.contribution("p1", ""), h.contribution("p2", ""), {Person: "p1", Agent: "agent", Label: "Claude Code"}, {Person: "admin"}}
	h.config.People = []Person{{ID: "p1", Name: "Mira"}}
	for _, tc := range []struct {
		credits      []projectsfolder.Contribution
		reader, want string
		makers       []pageMaker
	}{
		{writers[:1], "p1", "you", []pageMaker{{Name: "you"}}},
		{writers[:1], "admin", "Mira", []pageMaker{{Name: "Mira"}}},
		{writers[:2], "admin", "Mira and Leo", []pageMaker{{Name: "Mira"}, {Name: "Leo"}}},
		{writers[2:3], "admin", "Claude Code, approved by Mira", []pageMaker{{Name: "Mira", Agent: "Claude Code"}}},
		{writers, "admin", "Mira, Leo and 2 others", []pageMaker{{Name: "Mira"}, {Name: "Leo"}, {Name: "Mira", Agent: "Claude Code"}, {Name: "you"}}},
		{[]projectsfolder.Contribution{{Person: "p9", Name: "Mira; Leo"}}, "admin", "Mira; Leo", []pageMaker{{Name: "Mira; Leo"}}},
		{nil, "admin", projectsfolder.BeforeNames, nil},
	} {
		v := h.pageVersion(projectsfolder.Version{Credits: projectsfolder.EncodeContributors(tc.credits)}, tc.reader, false)
		if v.Who != tc.want || v.Credits != "" || !slices.Equal(v.Makers, tc.makers) {
			t.Fatalf("version: %+v", v)
		}
	}
	h.config.People = []Person{{ID: "p1", Name: "private@example.com"}}
	if got := h.pageVersion(projectsfolder.Version{Credits: h.pageCredits("p1", "")}, "admin", true); got.Who != "Someone" || got.Description != "Saved version" {
		t.Fatalf("private name: %+v", got)
	}
}

func TestNotebookHistoryRefusesBadVersionsAndBasesBeforeAnyCall(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	good := strings.Repeat("c", 40)
	hash := strings.Repeat("d", 64)
	cases := []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/welcome.md/history/" + strings.Repeat("A", 40), "", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/welcome.md/history/abc", "", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/welcome.md/history/" + good + "/restore", "", http.StatusNotFound},
		{http.MethodPost, "/v1/folder/notebooks/plan/pages/welcome.md/history/" + good + "/restore", `{"base_hash":""}`, http.StatusBadRequest},
		{http.MethodPost, "/v1/folder/notebooks/plan/pages/welcome.md/history/" + good + "/restore", `{"base_hash":"xyz"}`, http.StatusBadRequest},
		{http.MethodPost, "/v1/folder/notebooks/plan/pages/welcome.md/history", `{}`, http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/welcome.md/history/" + good + "/restore", "", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/../history", "", http.StatusBadRequest},
	}
	for _, tc := range cases {
		body := tc.body
		if tc.method == http.MethodPost && tc.body == "" {
			body = `{"base_hash":"` + hash + `"}`
		}
		response := operatorRequest(handler, tc.method, tc.path, body)
		if response.Code != tc.status {
			t.Fatalf("%s %s status=%d body=%s, want %d", tc.method, tc.path, response.Code, response.Body.String(), tc.status)
		}
	}
	if len(handler.notebooks.ops) != 0 {
		t.Fatalf("a refused history request queued %d calls", len(handler.notebooks.ops))
	}
}

func TestHistoryNamesTheAdminPublicly(t *testing.T) {
	credits := projectsfolder.EncodeContributors([]projectsfolder.Contribution{{Person: "local-operator"}})
	h := &Handler{config: Config{People: []Person{{ID: "local-operator", Role: "operator", Enabled: true}}}}
	if v := h.pageVersion(projectsfolder.Version{Credits: credits}, "alice", false); v.Who != "Admin" {
		t.Fatalf("no name set: %q", v.Who)
	}
	h.config.People[0].AccountName = "Jo Lee"
	if v := h.pageVersion(projectsfolder.Version{Credits: credits}, "alice", false); v.Who != "Jo Lee" {
		t.Fatalf("name set: %q", v.Who)
	}
}
