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
// is in progress and has no pull request link on the Goal.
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
	if !strings.Contains(body, `"in_progress":1`) {
		t.Fatalf("progress = %s, want the pending request in progress", body)
	}
}

// can_open says exactly what the request page allows: whoever gets true reads the request, and whoever gets false
// is told it does not exist and gets no private title.
func TestGoalRequestCanOpenMatchesTheRequestPage(t *testing.T) {
	handler, manager := goalTestHandler(t)
	goal := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	request, _, err := manager.AdmitThreadAs("goal-can-open", "alice", restjobs.Request{Repository: "widget", Task: "Private plan"})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SetThreadGoal("alice", request.Thread.ID, goal.ID, "widget", false); err != nil {
		t.Fatal(err)
	}
	direct := func(token string) func(string) *httptest.ResponseRecorder {
		return func(path string) *httptest.ResponseRecorder {
			return principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken(token))
		}
	}
	dashboard := func(path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		handler.ServeAsDashboardSubmitter(response, httptest.NewRequest(http.MethodGet, path, nil), restserver.Principal{ID: "bob", Role: "submitter"})
		return response
	}
	for _, test := range []struct {
		name string
		get  func(string) *httptest.ResponseRecorder
		want bool
	}{
		{"creator", direct("alice"), true},
		{"operator", direct("admin"), true},
		{"teammate in the dashboard", dashboard, true},
		{"teammate with an API token", direct("bob"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := test.get("/v1/goals/" + goal.ID)
			var detail struct {
				Requests []struct {
					Title   string `json:"title"`
					CanOpen *bool  `json:"can_open"`
				} `json:"requests"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil || len(detail.Requests) != 1 || detail.Requests[0].CanOpen == nil {
				t.Fatalf("goal status=%d body=%s err=%v, want one request with can_open", response.Code, response.Body.String(), err)
			}
			row := detail.Requests[0]
			if *row.CanOpen != test.want {
				t.Errorf("can_open = %t, want %t", *row.CanOpen, test.want)
			}
			if !test.want && row.Title != "" {
				t.Errorf("title = %q for a request the caller cannot open, want none", row.Title)
			}
			wantStatus := http.StatusNotFound
			if test.want {
				wantStatus = http.StatusOK
			}
			if page := test.get("/v1/threads/" + request.Thread.ID); page.Code != wantStatus {
				t.Errorf("request status=%d, want %d", page.Code, wantStatus)
			}
		})
	}
}
