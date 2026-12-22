package restapi

import (
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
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
