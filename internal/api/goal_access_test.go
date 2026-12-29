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

// An outsider cannot read, change, delete, or attach to a Goal they cannot see.
func TestGoalOutsiderCannotTouchHiddenGoal(t *testing.T) {
	handler, manager := goalTestHandler(t)
	hidden, err := manager.CreateGoal("alice", restjobs.GoalInput{Repository: "gadget", Name: "Hidden project goal"})
	if err != nil {
		t.Fatal(err)
	}
	mine, _, err := manager.AdmitThreadAs("outsider-attach", "bob", restjobs.Request{Repository: "widget", Task: "Bob's request"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/goals/" + hidden.ID
	bob := namedPrincipalToken("bob")
	if response := principalRequest(handler, http.MethodPut, path, `{"name":"Taken over","description":"","closed":false}`, bob); response.Code != http.StatusNotFound {
		t.Fatalf("outsider update status=%d body=%s, want 404", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodDelete, path, "", bob); response.Code != http.StatusNotFound {
		t.Fatalf("outsider delete status=%d body=%s, want 404", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPut, "/v1/threads/"+mine.Thread.ID+"/goal", `{"goal_id":"`+hidden.ID+`"}`, bob); response.Code != http.StatusNotFound {
		t.Fatalf("outsider attach status=%d body=%s, want 404", response.Code, response.Body.String())
	}
	if goalID, _ := manager.ThreadGoalID(mine.Thread.ID); goalID != "" {
		t.Fatalf("outsider attach changed membership to %q", goalID)
	}
}

// The legacy shared credential cannot create a Goal.
func TestGoalLegacySharedCredentialCannotCreate(t *testing.T) {
	handler, _ := goalTestHandler(t)
	response := principalRequest(handler, http.MethodPost, "/v1/goals", goalTestBody, testAPIKey)
	if response.Code == http.StatusCreated {
		t.Fatalf("legacy shared create status=%d body=%s, want rejection", response.Code, response.Body.String())
	}
}

// An operator may attach a request they do not own, within the same project.
func TestGoalOperatorCanAttachAnotherPersonsRequest(t *testing.T) {
	handler, manager := goalTestHandler(t)
	goal := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	created, _, err := manager.AdmitThreadAs("operator-attach", "bob", restjobs.Request{Repository: "widget", Task: "Bob's menu work"})
	if err != nil {
		t.Fatal(err)
	}
	response := principalRequest(handler, http.MethodPut, "/v1/threads/"+created.Thread.ID+"/goal", `{"goal_id":"`+goal.ID+`"}`, namedPrincipalToken("admin"))
	if response.Code != http.StatusOK {
		t.Fatalf("operator attach status=%d body=%s, want 200", response.Code, response.Body.String())
	}
	if goalID, _ := manager.ThreadGoalID(created.Thread.ID); goalID != goal.ID {
		t.Fatalf("membership = %q, want %q", goalID, goal.ID)
	}
}

// A finished request whose latest job asks a question is not shipped yet, so it
// needs its holder and has no pull request link on the Goal.
func TestGoalAwaitingAnswerHasNoPullRequestLink(t *testing.T) {
	handler, manager := goalTestHandler(t)
	goal := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	asked := finishedTeammateThread(t, manager, "alice", "widget", "asks a question", restjobs.StatusSucceeded)
	if err := manager.SetThreadGoal("alice", asked, goal.ID, "widget", false); err != nil {
		t.Fatal(err)
	}
	response := principalRequest(handler, http.MethodGet, "/v1/goals/"+goal.ID, "", namedPrincipalToken("alice"))
	if response.Code != http.StatusOK {
		t.Fatalf("goal detail status=%d body=%s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"pull_requests":[]`) {
		t.Fatalf("pull requests = %s, want none while a question is pending", body)
	}
	if !strings.Contains(body, `"needs_attention":1`) {
		t.Fatalf("progress = %s, want the pending request to need attention", body)
	}
}

// requestReader is one kind of caller, and which of canOpenFixture's requests they may open.
type requestReader struct {
	name string
	get  func(path string) *httptest.ResponseRecorder
	// assigned and hidden are whether the caller may open each request. held is whether assigned is theirs.
	assigned, hidden, held bool
}

const (
	assignedRequestTitle = "Private plan"
	hiddenRequestTitle   = "Hidden project plan"
)

// canOpenFixture has Alice's request in a project everyone may read, assigned to Carol, and Alice's request in a
// project no submitter may read, each in a Goal of its own.
func canOpenFixture(t *testing.T) (assigned, hidden restjobs.ThreadSnapshot, assignedGoal, hiddenGoal string, readers []requestReader) {
	t.Helper()
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler := newPrincipalTestHandler(t, manager,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "carol", Role: "submitter", Enabled: true},
	)
	admit := func(project, title string) (restjobs.ThreadSnapshot, string) {
		goal, err := manager.CreateGoal("alice", restjobs.GoalInput{Repository: project, Name: "Goal for " + project})
		if err != nil {
			t.Fatal(err)
		}
		request, _, err := manager.AdmitThreadAs("can-open-"+project, "alice", restjobs.Request{Repository: project, Task: title})
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.SetThreadGoal("alice", request.Thread.ID, goal.ID, project, false); err != nil {
			t.Fatal(err)
		}
		return request, goal.ID
	}
	assigned, assignedGoal = admit("widget", assignedRequestTitle)
	hidden, hiddenGoal = admit("gadget", hiddenRequestTitle)
	if _, err := manager.AssignThreadOwnerAs(assigned.Thread.ID, "alice", false, "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AssignThreadDatesAs(assigned.Thread.ID, "alice", false, "2026-01-01", nil); err != nil {
		t.Fatal(err)
	}
	token := func(id string) func(string) *httptest.ResponseRecorder {
		return func(path string) *httptest.ResponseRecorder {
			return principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken(id))
		}
	}
	dashboard := func(id string) func(string) *httptest.ResponseRecorder {
		return func(path string) *httptest.ResponseRecorder {
			response := httptest.NewRecorder()
			handler.ServeAsDashboardSubmitter(response, httptest.NewRequest(http.MethodGet, path, nil), restserver.Principal{ID: id, Role: "submitter"})
			return response
		}
	}
	return assigned, hidden, assignedGoal, hiddenGoal, []requestReader{
		{"creator", token("alice"), true, true, true},
		{"operator", token("admin"), true, true, true},
		{"assigned owner who did not create it", token("carol"), true, false, true},
		{"assigned owner in the dashboard", dashboard("carol"), true, false, true},
		{"teammate in the dashboard, who cannot read the hidden project", dashboard("bob"), true, false, false},
		{"teammate with an API token", token("bob"), false, false, false},
	}
}

// opens reports whether the request's own page answers the reader, and fails on anything but 200 or 404.
func (reader requestReader) opens(t *testing.T, request restjobs.ThreadSnapshot) bool {
	t.Helper()
	page := reader.get("/v1/threads/" + request.Thread.ID)
	if page.Code != http.StatusOK && page.Code != http.StatusNotFound {
		t.Fatalf("request status=%d body=%s, want 200 or 404", page.Code, page.Body.String())
	}
	return page.Code == http.StatusOK
}

// Goals omit tickets that the reader cannot open. A Goal in a project the caller cannot read stays hidden.
func TestGoalRequestCanOpenMatchesTheRequestPage(t *testing.T) {
	assigned, hidden, assignedGoal, hiddenGoal, readers := canOpenFixture(t)
	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			response := reader.get("/v1/goals/" + assignedGoal)
			var detail goalDetailResponse
			if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil || response.Code != 200 {
				t.Fatalf("goal status=%d body=%s err=%v", response.Code, response.Body.String(), err)
			}
			if reader.opens(t, assigned) {
				if len(detail.Requests) != 1 || !detail.Requests[0].CanOpen || detail.Progress.Total != 1 || detail.Requests[0].DueDate != "2026-01-01" || detail.Requests[0].OwnerName == "" {
					t.Errorf("missing ticket details: %s", response.Body)
				}
			} else if len(detail.Requests) != 0 || detail.Progress.Total != 0 {
				t.Errorf("unreadable ticket: %s", response.Body)
			}
			list := reader.get("/v1/goals?project=widget")
			if strings.Contains(list.Body.String(), `"open_due_dates":["2026-01-01"]`) != reader.assigned {
				t.Errorf("wrong visible dates: %s", list.Body)
			}
			if opens := reader.opens(t, hidden); opens != reader.hidden {
				t.Errorf("request in the hidden project opens = %t, want %t", opens, reader.hidden)
			}
			if response := reader.get("/v1/goals/" + hiddenGoal); response.Code == http.StatusOK && !reader.hidden || strings.Contains(response.Body.String(), hiddenRequestTitle) && !reader.hidden {
				t.Errorf("hidden goal status=%d body=%s, want nothing of it", response.Code, response.Body.String())
			}
		})
	}
}

// This week lists only requests the caller holds, or every request for an operator, and can_open on each row says
// exactly what the request page allows. A request the caller does not get says nothing about itself.
func TestDigestCanOpenMatchesTheRequestPage(t *testing.T) {
	assigned, hidden, _, _, readers := canOpenFixture(t)
	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			response := reader.get("/v1/digest?tz=UTC")
			var digest map[string]json.RawMessage
			if err := json.Unmarshal(response.Body.Bytes(), &digest); err != nil || response.Code != http.StatusOK {
				t.Fatalf("digest status=%d body=%s err=%v", response.Code, response.Body.String(), err)
			}
			canOpen := map[string]*bool{}
			for _, group := range []string{"finished", "review", "stopped", "needs_attention", "in_progress", "waiting"} {
				var rows []struct {
					ID      string `json:"id"`
					CanOpen *bool  `json:"can_open"`
				}
				if err := json.Unmarshal(digest[group], &rows); err != nil {
					t.Fatal(err)
				}
				for _, row := range rows {
					canOpen[row.ID] = row.CanOpen
				}
			}
			for _, request := range []struct {
				snapshot restjobs.ThreadSnapshot
				title    string
				listed   bool
			}{{assigned, assignedRequestTitle, reader.held}, {hidden, hiddenRequestTitle, reader.hidden}} {
				value, listed := canOpen[request.snapshot.Thread.ID]
				if listed != request.listed {
					t.Errorf("%q listed = %t, want %t", request.title, listed, request.listed)
				}
				if listed && (value == nil || *value != reader.opens(t, request.snapshot)) {
					t.Errorf("%q can_open differs from the request page: %s", request.title, response.Body.String())
				}
				if !listed && (strings.Contains(response.Body.String(), request.title) || strings.Contains(response.Body.String(), request.snapshot.Thread.ID)) {
					t.Errorf("%q leaks to a caller who does not get it: %s", request.title, response.Body.String())
				}
			}
		})
	}
}
