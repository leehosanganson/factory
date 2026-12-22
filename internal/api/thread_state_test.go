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

func TestTicketStatesMemory(t *testing.T) {
	testTicketStates(t, newTestManager(t, managerConfig(4, 8, 8)))
}
func TestTicketStatesSQLite(t *testing.T) { testTicketStates(t, openRunNowStore(t)) }
func TestPostgresTicketStates(t *testing.T) {
	store, _ := newPostgresRemoteWorkerHTTPFixture(t)
	testTicketStates(t, store)
}

func testTicketStates(t *testing.T, store interface {
	restjobs.ThreadStore
	restjobs.GoalStore
}) {
	handler := newPrincipalTestHandler(t, store,
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true})
	token := namedPrincipalToken("alice")
	goal := createGoalForTest(t, handler, token, goalTestBody)
	dashboard := func(viewer, path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeAsDashboardSubmitter(w, httptest.NewRequest(http.MethodGet, path, nil), restserver.Principal{ID: viewer, Role: "submitter"})
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	run := func(name string, status restjobs.Status) string {
		t.Helper()
		thread, _, err := store.AdmitThreadAs(name, "alice", restjobs.Request{Repository: "widget", Task: name})
		if err != nil {
			t.Fatal(err)
		}
		id := thread.Thread.ID
		if err := store.SetThreadGoal("alice", id, goal.ID, "widget", false); err != nil {
			t.Fatal(err)
		}

		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if name == "question" {
			if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "private question"}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.FinishAttempt(claim.Attempt, status); err != nil {
			t.Fatal(err)
		}
		return id
	}
	active, _, err := store.AdmitThreadAs("active", "alice", restjobs.Request{Repository: "widget", Task: "Active"})
	if err != nil {
		t.Fatal(err)
	}
	activePath := "/v1/threads/" + active.Thread.ID
	if body := dashboard("alice", activePath); !strings.Contains(body, `"queued":true`) || !strings.Contains(body, `"state":"queued"`) {
		t.Errorf("queued detail: %s", body)
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(claim.Job.ID); err != nil {
		t.Fatal(err)
	}
	if body := dashboard("alice", activePath); !strings.Contains(body, `"stopping":true`) || !strings.Contains(body, `"state":"stopped"`) {
		t.Errorf("stopping detail: %s", body)
	}
	if err := store.FinishAttempt(claim.Attempt, restjobs.StatusCanceled); err != nil {
		t.Fatal(err)
	}
	question := run("question", restjobs.StatusSucceeded)
	path := "/v1/threads/" + question
	for _, url := range []string{path, "/v1/threads?scope=project", "/v1/goals/" + goal.ID} {
		if body := dashboard("bob", url); !strings.Contains(body, `"state":"working"`) || strings.Contains(body, "needs_answer") || strings.Contains(body, "private question") {
			t.Errorf("teammate %s: %s", url, body)
		}
		if body := dashboard("alice", url); !strings.Contains(body, `"state":"needs_you"`) {
			t.Errorf("owner %s: %s", url, body)
		}
	}
	complete := principalRequest(handler, http.MethodPost, path+"/complete", "", token)
	if complete.Code != 200 || !strings.Contains(complete.Body.String(), `"state":"done"`) {
		t.Fatalf("complete: %d %s", complete.Code, complete.Body)
	}
	if body := dashboard("bob", path); !strings.Contains(body, `"state":"done"`) || strings.Contains(body, "private question") {
		t.Errorf("completed: %s", body)
	}
	for _, url := range []string{path, "/v1/threads"} {
		response := principalRequest(handler, http.MethodGet, url, "", namedPrincipalToken("admin"))
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"state":"done"`) {
			t.Errorf("operator %s: %d %s", url, response.Code, response.Body)
		}
	}
	failed := run("failed", restjobs.StatusFailed)
	stopped := active.Thread.ID
	if err := store.SetThreadGoal("alice", stopped, goal.ID, "widget", false); err != nil {
		t.Fatal(err)
	}
	review := run("review", restjobs.StatusSucceeded)
	for id, state := range map[string]string{failed: "failed", stopped: "stopped"} {
		if body := dashboard("bob", "/v1/threads/"+id); !strings.Contains(body, `"outcome":"`+state+`"`) || !strings.Contains(body, `"state":"`+state+`"`) {
			t.Errorf("teammate %s: %s", state, body)
		}
	}
	for _, viewer := range []string{"alice", "bob"} {
		var detail goalDetailResponse
		if err := json.Unmarshal([]byte(dashboard(viewer, "/v1/goals/"+goal.ID)), &detail); err != nil {
			t.Fatal(err)
		}
		if detail.Progress != (goalProgress{Total: 4, Done: 1, Review: 1, Stopped: 1, NeedsAttention: 1}) {
			t.Errorf("%s progress: %+v", viewer, detail.Progress)
		}
	}
	var digest digestResponse
	if err := json.Unmarshal([]byte(dashboard("alice", "/v1/digest")), &digest); err != nil {
		t.Fatal(err)
	}
	if digest.Counts != (digestCounts{Finished: 1, Review: 1, Stopped: 1, NeedsAttention: 1}) {
		t.Fatalf("counts: %+v", digest.Counts)
	}
	for _, tc := range []struct {
		group []digestItem
		id    string
		state restjobs.ThreadState
	}{
		{digest.Finished, question, "done"}, {digest.NeedsAttention, failed, "failed"}, {digest.Stopped, stopped, "stopped"}, {digest.Review, review, "review"},
	} {
		if len(tc.group) != 1 || tc.group[0].ID != tc.id || tc.group[0].State != tc.state {
			t.Errorf("%s: %+v", tc.state, tc.group)
		}
	}
}
