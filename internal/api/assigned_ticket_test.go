package restapi

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestFirstRunCannotMoveATicketBetweenProjects(t *testing.T) {
	h, m := ticketHandler(t)
	ticket, _, err := m.CreateTicketAs("todo", "alice", restjobs.Ticket{Repository: "retired", Task: "Private"})
	if err != nil {
		t.Fatal(err)
	}
	res := keyedRequest(h, "POST", "/v1/threads/"+ticket.Thread.ID+"/jobs", `{"repository":"widget","task":"Start"}`, namedPrincipalToken("alice"), "first")
	if res.Code != 400 || errorCodeOf(t, res) != "invalid_request" {
		t.Fatalf("first run: %d %s", res.Code, res.Body)
	}
}

// Run a reassignment after the handler's initial access check, when it reads the request body.
type reassignOnRead struct {
	*strings.Reader
	move func()
}

func (r *reassignOnRead) Read(p []byte) (int, error) {
	if r.move != nil {
		r.move()
		r.move = nil
	}
	return r.Reader.Read(p)
}

func TestReassignmentDuringTicketWrite(t *testing.T) {
	for _, tc := range []struct{ method, resource, body string }{{"PUT", "goal", `{"goal_id":null}`}, {"POST", "comments", `{"body":"late"}`}} {
		t.Run(tc.resource, func(t *testing.T) {
			h, m := ticketHandler(t)
			id := assignedRun(t, m)
			body := &reassignOnRead{strings.NewReader(tc.body), func() {
				if _, err := m.AssignThreadOwnerAs(id, "alice", false, ""); err != nil {
					t.Fatal(err)
				}
			}}
			r := httptest.NewRequest(tc.method, "/v1/threads/"+id+"/"+tc.resource, body)
			r.Header.Set("Authorization", "Bearer "+namedPrincipalToken("bob"))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", "late")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if body.move != nil || w.Code != 404 {
				t.Fatalf("pending write: %d %s", w.Code, w.Body)
			}
			if comments, err := m.ThreadComments(t.Context(), id); err != nil || len(comments) != 0 {
				t.Fatalf("comments: %+v %v", comments, err)
			}
		})
	}
}

func TestJobRoutesAfterReassignment(t *testing.T) {
	h, m := ticketHandler(t)
	downloads, err := newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	h.downloads = downloads
	ticket, _, err := m.CreateTicketAs("todo", "alice", restjobs.Ticket{Repository: "widget", Task: "Work", Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	id := ticket.Thread.ID
	_, job, _, err := m.AdmitThreadJobAs(id, "first", "bob", restjobs.Request{Repository: "widget", Task: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordVerificationEvidence(job.ID, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "index.html", Added: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := m.Finish(job.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if err := downloads.save(t.Context(), job.ID, testChangeFilesZip(t, map[string][]byte{"index.html": []byte("private")})); err != nil {
		t.Fatal(err)
	}
	path := "/v1/jobs/" + job.ID
	for _, owner := range []string{"bob", "dana"} {
		if _, err := m.AssignThreadOwnerAs(id, "alice", false, owner); err != nil {
			t.Fatal(err)
		}
		want := 200
		if owner != "bob" {
			want = 404
		}
		for _, suffix := range []string{"", "/history", "/events", "/download", "/files?path=index.html"} {
			res := keyedRequest(h, "GET", path+suffix, "", namedPrincipalToken("bob"), "")
			if res.Code != want {
				t.Errorf("owner %s %s: %d want %d", owner, suffix, res.Code, want)
			}
		}
		res := keyedRequest(h, "GET", "/v1/jobs", "", namedPrincipalToken("bob"), "")
		if res.Code != 200 || strings.Contains(res.Body.String(), job.ID) != (owner == "bob") {
			t.Errorf("list: %d %s", res.Code, res.Body)
		}
	}
	if res := keyedRequest(h, "POST", "/v1/threads/"+id+"/comments", `{"body":"stop","steer_job_id":"`+job.ID+`"}`, namedPrincipalToken("bob"), "steer"); res.Code != 404 {
		t.Errorf("steer: %d", res.Code)
	}
	if res := keyedRequest(h, "POST", path+"/cancel", "", namedPrincipalToken("bob"), ""); res.Code != 404 {
		t.Errorf("cancel: %d", res.Code)
	}
}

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
