package restapi

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// assignedRun is alice's finished run on a project that nobody can read through the server, assigned to bob.
func assignedRun(t *testing.T, manager *restjobs.LocalManager) string {
	t.Helper()
	id := finishedTeammateThread(t, manager, "alice", "retired", "Plan the party\nSECRET-BRIEF", restjobs.StatusSucceeded)
	if _, err := manager.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	return id
}

// The API answers an assignee with the outcome of a run the submitter started, not its request, reply or worker.
func TestAssigneeReadsOnlyTheOutcomeOfAnothersRunThroughTheAPI(t *testing.T) {
	handler, manager := ticketHandler(t)
	id := assignedRun(t, manager)
	get := func(who string) (int, string) {
		res := keyedRequest(handler, http.MethodGet, "/v1/threads/"+id, "", namedPrincipalToken(who), "")
		return res.Code, res.Body.String()
	}
	code, body := get("bob")
	if code != http.StatusOK || !strings.Contains(body, `"title":"Plan the party"`) || !strings.Contains(body, teammateLink) {
		t.Errorf("assignee = %d %s, want the title and the pull request", code, body)
	}
	for _, hidden := range []string{"SECRET-BRIEF", "private reply", `"worker"`, "hello.txt"} {
		if strings.Contains(body, hidden) {
			t.Errorf("assignee reads %q: %s", hidden, body)
		}
	}
	for _, who := range []string{"alice", "admin"} {
		if code, body := get(who); code != http.StatusOK || !strings.Contains(body, "SECRET-BRIEF") {
			t.Errorf("%s = %d %s, want the whole run", who, code, body)
		}
	}
	if code, body := get("dana"); code != http.StatusNotFound || strings.Contains(body, id) {
		t.Errorf("unrelated = %d %s, want 404", code, body)
	}
}

// The live board tells the assignee about their ticket and stops when it moves on; a teammate never hears of it.
func TestThreadEventsFollowTheAssignment(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	id := assignedRun(t, manager)
	_, server := boardEventServer(t, manager)
	bob := openReadyBoardStream(t, server, "X-Test-User", "bob")
	dana := openReadyBoardStream(t, server, "X-Test-User", "dana")
	setPriority(t, manager, id, "high")
	if got := bob.ids(); !slices.Equal(got, []string{id}) {
		t.Errorf("assignee got %v, want %s", got, id)
	}
	if _, err := manager.AssignThreadOwnerAs(id, "bob", false, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	setPriority(t, manager, id, "low")
	bob.silent(300 * time.Millisecond)
	dana.silent(300 * time.Millisecond)
}

func TestAssignmentAlertNamesTheRequestOnlyWhenAllowed(t *testing.T) {
	handler, manager := ticketHandler(t)
	id := assignedRun(t, manager)
	notice := restjobs.ThreadNotification{ThreadID: id, Status: restjobs.NotificationAssigned}
	if got := handler.notificationAlert("bob", notice, "", true); got.Title != `"Plan the party" was assigned to you` || strings.Contains(got.Body, "SECRET-BRIEF") {
		t.Errorf("alert = %+v", got)
	}
	if got := handler.notificationAlert("bob", notice, "", false); got.Title != "A request was assigned to you" {
		t.Errorf("alert on a public relay = %+v", got)
	}
	// By the time it is sent the ticket may have moved on.
	if got := handler.notificationAlert("dana", notice, "", true); got.Title != "A request was assigned to you" {
		t.Errorf("alert for someone who does not hold it = %+v", got)
	}
}

// A Goal names a request in full to whoever may open it, and only publicly to an API caller who may not.
func TestGoalRequestTitleFollowsWhoMayOpenTheRequest(t *testing.T) {
	handler, manager := ticketHandler(t)
	goal := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	id := boardThread(t, manager, "alice", "Call the landlord")
	if _, err := manager.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	if res := jsonRequest(handler, http.MethodPut, "/v1/threads/"+id+"/goal", `{"goal_id":"`+goal.ID+`"}`, namedPrincipalToken("bob")); res.Code != http.StatusOK {
		t.Fatalf("assignee sets the Goal = %d %s", res.Code, res.Body.String())
	}
	for who, want := range map[string]bool{"alice": true, "bob": true, "admin": true, "dana": false} {
		res := keyedRequest(handler, http.MethodGet, "/v1/goals/"+goal.ID, "", namedPrincipalToken(who), "")
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "Call the landlord") != want {
			t.Errorf("%s reads the Goal = %d %s, want title %v", who, res.Code, res.Body.String(), want)
		}
	}
}
