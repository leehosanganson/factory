package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// ticketHandler serves the owner-control principals with codex ready and claude known but not ready.
func ticketHandler(t *testing.T) (*Handler, *restjobs.LocalManager) {
	t.Helper()
	manager := newTestManager(t, managerConfig(8, 16, 8))
	handler := ownerControlHandler(t, manager)
	testChoosableAgents(handler, "codex", "claude")
	handler.harness.agents["claude"].settings = HarnessSettings{Revision: 1}
	return handler, manager
}

// keyedRequest sends a JSON body as the named principal with an explicit Idempotency-Key; an empty key sends none.
func keyedRequest(handler http.Handler, method, path, body, token, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, r)
	return res
}

type ticketCreated struct {
	Thread struct {
		ID     string                `json:"id"`
		Status restjobs.ThreadStatus `json:"status"`
		Task   string                `json:"task"`
		Agent  string                `json:"agent"`
		Owner  string                `json:"owner"`
		JobIDs []string              `json:"job_ids"`
	} `json:"thread"`
	Job      *json.RawMessage `json:"job"`
	Replayed bool             `json:"replayed"`
}

type agentAssigned struct {
	Thread struct {
		Owner         string                `json:"owner"`
		ID            string                `json:"id"`
		Status        restjobs.ThreadStatus `json:"status"`
		AssignedAgent string                `json:"assigned_agent"`
		Task          string                `json:"task"`
	} `json:"thread"`
	Job *struct {
		ID     string          `json:"id"`
		Status restjobs.Status `json:"status"`
	} `json:"job"`
	Replayed bool `json:"replayed"`
}

func createTicket(t *testing.T, handler http.Handler, key, body string) ticketCreated {
	t.Helper()
	res := keyedRequest(handler, http.MethodPost, "/v1/threads", body, namedPrincipalToken("alice"), key)
	if res.Code != http.StatusAccepted {
		t.Fatalf("create ticket status=%d body=%s", res.Code, res.Body.String())
	}
	var created ticketCreated
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	return created
}

func assignAgent(t *testing.T, handler http.Handler, threadID, agent, token, key string, want int) agentAssigned {
	t.Helper()
	res := keyedRequest(handler, http.MethodPut, "/v1/threads/"+threadID+"/agent", `{"agent":"`+agent+`"}`, token, key)
	if res.Code != want {
		t.Fatalf("assign %q status=%d body=%s, want %d", agent, res.Code, res.Body.String(), want)
	}
	var assigned agentAssigned
	if want == http.StatusOK {
		if err := json.Unmarshal(res.Body.Bytes(), &assigned); err != nil {
			t.Fatal(err)
		}
	}
	return assigned
}

func jobCount(manager *restjobs.LocalManager) (int, error) {
	page, err := manager.ListJobs(context.Background(), 0, 0, 100)
	return len(page.Jobs), err
}

func errorCode(t *testing.T, res *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(res.Body.Bytes(), &body)
	return body.Error.Code
}

func TestCreateThreadWithoutStartCreatesATodoTicket(t *testing.T) {
	handler, manager := ticketHandler(t)
	created := createTicket(t, handler, "ticket-1", `{"repository":"widget","task":"Fix the login page","start":false,"owner":"bob"}`)
	if created.Job != nil && string(*created.Job) != "null" || created.Replayed {
		t.Fatalf("ticket response job=%v replayed=%v, want no job", created.Job, created.Replayed)
	}
	if created.Thread.Status != restjobs.ThreadStatusTodo || created.Thread.Task != "Fix the login page" || created.Thread.Owner != "bob" || created.Thread.Agent != "" || len(created.Thread.JobIDs) != 0 {
		t.Fatalf("ticket thread=%+v", created.Thread)
	}
	if jobs, err := jobCount(manager); err != nil || jobs != 0 {
		t.Fatalf("jobs after ticket=(%d,%v), want none", jobs, err)
	}
	replay := createTicket(t, handler, "ticket-1", `{"repository":"widget","task":"Fix the login page","start":false,"owner":"bob"}`)
	if !replay.Replayed || replay.Thread.ID != created.Thread.ID {
		t.Fatalf("replay=%+v, want the same ticket replayed", replay)
	}
	if res := keyedRequest(handler, http.MethodPost, "/v1/threads", `{"repository":"widget","task":"Another","start":false}`, namedPrincipalToken("alice"), "ticket-1"); res.Code != http.StatusConflict || errorCode(t, res) != "idempotency_conflict" {
		t.Fatalf("key conflict status=%d body=%s", res.Code, res.Body.String())
	}

	list := keyedRequest(handler, http.MethodGet, "/v1/threads", "", namedPrincipalToken("alice"), "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"status":"todo"`) {
		t.Fatalf("listing status=%d body=%s, want the todo ticket", list.Code, list.Body.String())
	}

	invalid := []struct{ name, body, code string }{
		{"agent with start false", `{"repository":"widget","task":"x","start":false,"agent":"codex"}`, "invalid_request"},
		{"no task", `{"repository":"widget","start":false}`, "invalid_request"},
		{"task too long", `{"repository":"widget","task":"` + strings.Repeat("a", 129) + `","start":false}`, "invalid_request"},
		{"owner with a run", `{"repository":"widget","task":"x","owner":"bob"}`, "invalid_request"},
		{"start not a boolean", `{"repository":"widget","task":"x","start":"no"}`, "invalid_request"},
		{"sources with start false", `{"repository":"widget","task":"x","start":false,"sources":[]}`, "invalid_request"},
		{"unknown owner", `{"repository":"widget","task":"x","start":false,"owner":"gone"}`, "invalid_owner"},
	}
	for i, tc := range invalid {
		res := keyedRequest(handler, http.MethodPost, "/v1/threads", tc.body, namedPrincipalToken("alice"), "invalid-"+string(rune('a'+i)))
		if res.Code != http.StatusBadRequest || errorCode(t, res) != tc.code {
			t.Errorf("%s status=%d body=%s, want 400 %s", tc.name, res.Code, res.Body.String(), tc.code)
		}
	}
	empty := createTicket(t, handler, "ticket-empty-agent", `{"repository":"widget","task":"No agent yet","start":false,"agent":""}`)
	if empty.Thread.Status != restjobs.ThreadStatusTodo {
		t.Fatalf("empty agent ticket=%+v", empty.Thread)
	}
}

func TestAssignAgentStartsExactlyOneJobAndReplays(t *testing.T) {
	handler, manager := ticketHandler(t)
	created := createTicket(t, handler, "ticket-assign", `{"repository":"widget","task":"Fix the login page","start":false,"owner":"bob"}`)
	id := created.Thread.ID

	assigned := assignAgent(t, handler, id, "codex", namedPrincipalToken("bob"), "assign-1", http.StatusOK)
	// bob holds the ticket, so he sees its task and the agent he chose.
	if assigned.Job == nil || assigned.Replayed || assigned.Thread.Status != restjobs.ThreadStatusInProgress || assigned.Thread.AssignedAgent != "codex" || assigned.Thread.Task != "Fix the login page" {
		t.Fatalf("assign=%+v, want one started Job", assigned)
	}
	stored, err := manager.Get(assigned.Job.ID)
	if err != nil || stored.Submitter != "bob" || stored.Request.Task != "Fix the login page" || stored.Request.Agent != "codex" {
		t.Fatalf("started Job=(%+v,%v), want the ticket's task on codex, started by bob", stored, err)
	}
	replay := assignAgent(t, handler, id, "codex", namedPrincipalToken("bob"), "assign-1", http.StatusOK)
	if !replay.Replayed || replay.Job == nil || replay.Job.ID != assigned.Job.ID {
		t.Fatalf("replay=%+v, want the same Job replayed", replay)
	}
	if res := keyedRequest(handler, http.MethodPut, "/v1/threads/"+id+"/agent", `{"agent":""}`, namedPrincipalToken("bob"), "assign-1"); res.Code != http.StatusConflict || errorCode(t, res) != "idempotency_conflict" {
		t.Fatalf("key conflict status=%d body=%s", res.Code, res.Body.String())
	}
	again := assignAgent(t, handler, id, "codex", namedPrincipalToken("alice"), "", http.StatusOK)
	if again.Job != nil {
		t.Fatalf("second assign started %+v, want no new Job", again.Job)
	}
	if jobs, err := jobCount(manager); err != nil || jobs != 1 {
		t.Fatalf("jobs=(%d,%v), want exactly one", jobs, err)
	}
}

func TestAssignAgentConcurrentlyStartsOneJob(t *testing.T) {
	handler, manager := ticketHandler(t)
	created := createTicket(t, handler, "ticket-race", `{"repository":"widget","task":"Race","start":false}`)
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := keyedRequest(handler, http.MethodPut, "/v1/threads/"+created.Thread.ID+"/agent", `{"agent":"codex"}`, namedPrincipalToken("alice"), "race-"+string(rune('a'+i)))
			codes[i] = res.Code
		}(i)
	}
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("assign %d status=%d", i, code)
		}
	}
	if jobs, err := jobCount(manager); err != nil || jobs != 1 {
		t.Fatalf("jobs=(%d,%v), want exactly one", jobs, err)
	}
}

func TestAssignRestore(t *testing.T) {
	h, m := ticketHandler(t)
	id := createTicket(t, h, "restore", `{"repository":"widget","task":"Fix","start":false}`).Thread.ID
	res := keyedRequest(h, "PUT", "/v1/threads/"+id+"/agent", `{"agent":"codex","start":false}`, namedPrincipalToken("alice"), "back")
	s, _ := m.GetThread(id)
	if res.Code != 200 || s.Thread.Agent != "codex" || len(s.Jobs) != 0 {
		t.Fatal(res.Code, s.Thread.Agent, len(s.Jobs))
	}
	assignAgent(t, h, id, "codex", namedPrincipalToken("alice"), "back", 409)
}

func TestAssignOffline(t *testing.T) {
	h, m := ticketHandler(t)
	now := time.Now()
	h.folders = newFolderRegistry(func() time.Time { return now })
	report := folderSyncRequest{WorkerID: "w", BootID: "b", Projects: []FolderProject{{Name: "site", State: "ready"}}}
	h.folders.sync(report)
	s, _, err := m.CreateTicketAs("offline", "alice", restjobs.Ticket{Repository: "site", Task: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * folderReportTTL)
	got := assignAgent(t, h, s.Thread.ID, "codex", namedPrincipalToken("alice"), "start", 200)
	if got.Job == nil {
		t.Fatal("not queued")
	}
	report.Projects = nil
	h.folders.sync(report)
	assignAgent(t, h, s.Thread.ID, "codex", namedPrincipalToken("alice"), "removed", 400)
}

func TestAssignIdleTicketQueuesEvenWhenAgentIsNotReady(t *testing.T) {
	h, m := ticketHandler(t)
	id := createTicket(t, h, "queue", `{"repository":"widget","task":"Fix it","start":false}`).Thread.ID
	first := assignAgent(t, h, id, "codex", namedPrincipalToken("alice"), "one", http.StatusOK)
	if _, err := m.Cancel(first.Job.ID); err != nil {
		t.Fatal(err)
	}
	next := assignAgent(t, h, id, "claude", namedPrincipalToken("alice"), "two", http.StatusOK)
	if next.Job == nil {
		t.Fatal("assignment did not start a run")
	}
	job, err := m.Get(next.Job.ID)
	if err != nil || job.Status != restjobs.StatusQueued || job.Request.Task != "Fix it" || job.Request.Agent != "claude" {
		t.Fatalf("run: %+v %v", job, err)
	}
}

func TestAssignAgentRejections(t *testing.T) {
	handler, manager := ticketHandler(t)
	created := createTicket(t, handler, "ticket-reject", `{"repository":"widget","task":"Rejections","start":false}`)
	path := "/v1/threads/" + created.Thread.ID + "/agent"
	cases := []struct {
		name, body, token string
		status            int
		code              string
	}{
		{"unknown", `{"agent":"nope"}`, "alice", http.StatusBadRequest, "invalid_request"},
		{"invalid name", `{"agent":"no spaces"}`, "alice", http.StatusBadRequest, "invalid_request"},
		{"missing agent", `{}`, "alice", http.StatusBadRequest, "invalid_request"},
		{"stranger", `{"agent":"codex"}`, "dana", http.StatusNotFound, "not_found"},
	}
	for _, tc := range cases {
		res := keyedRequest(handler, http.MethodPut, path, tc.body, namedPrincipalToken(tc.token), "")
		if res.Code != tc.status || errorCode(t, res) != tc.code {
			t.Errorf("%s status=%d body=%s, want %d %s", tc.name, res.Code, res.Body.String(), tc.status, tc.code)
		}
	}
	if res := keyedRequest(handler, http.MethodPut, "/v1/threads/missing/agent", `{"agent":"codex"}`, namedPrincipalToken("admin"), ""); res.Code != http.StatusNotFound {
		t.Errorf("missing Thread status=%d, want 404", res.Code)
	}
	if res := keyedRequest(handler, http.MethodGet, path, "", namedPrincipalToken("admin"), ""); res.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET agent status=%d, want 405", res.Code)
	}
	if jobs, _ := jobCount(manager); jobs != 0 {
		t.Fatalf("rejected assigns started %d Jobs", jobs)
	}

	if res := keyedRequest(handler, http.MethodPost, "/v1/threads/"+created.Thread.ID+"/complete", "", namedPrincipalToken("alice"), ""); res.Code != http.StatusOK {
		t.Fatalf("completing a todo Thread status=%d body=%s", res.Code, res.Body.String())
	}
	if res := keyedRequest(handler, http.MethodPut, path, `{"agent":"codex"}`, namedPrincipalToken("admin"), ""); res.Code != http.StatusConflict || errorCode(t, res) != "thread_closed" {
		t.Errorf("completed Thread status=%d body=%s, want 409 thread_closed", res.Code, res.Body.String())
	}
}

func TestAssignAgentOperatorAndAutomatic(t *testing.T) {
	handler, manager := ticketHandler(t)
	created := createTicket(t, handler, "ticket-auto", `{"repository":"widget","task":"Pick for me","start":false}`)
	assigned := assignAgent(t, handler, created.Thread.ID, restjobs.AgentAutomatic, namedPrincipalToken("admin"), "", http.StatusOK)
	if assigned.Job == nil || assigned.Thread.Owner != "admin" || assigned.Thread.AssignedAgent != restjobs.AgentAutomatic {
		t.Fatalf("operator automatic=%+v, want a started Job", assigned)
	}
	stored, err := manager.Get(assigned.Job.ID)
	if err != nil || stored.Request.Agent != "" || stored.Submitter != "admin" {
		t.Fatalf("automatic Job=(%+v,%v), want no named agent, started by the operator", stored, err)
	}
	if _, err := handler.viewerOf(restserver.Principal{ID: "admin", Role: "operator"}).DownloadJob(stored.ID); err != nil {
		t.Fatalf("operator lost their own run: %v", err)
	}
	res := keyedRequest(handler, "POST", "/v1/threads/"+created.Thread.ID+"/jobs", `{"repository":"widget","task":"Again"}`, namedPrincipalToken("admin"), "again")
	if res.Code != http.StatusAccepted {
		t.Fatalf("operator follow-up as owner: %d %s", res.Code, res.Body)
	}
}

func TestClearingTheAgentNeverCancelsAJob(t *testing.T) {
	handler, manager := ticketHandler(t)
	created := createTicket(t, handler, "ticket-clear", `{"repository":"widget","task":"Keep running","start":false}`)
	assigned := assignAgent(t, handler, created.Thread.ID, "codex", namedPrincipalToken("alice"), "", http.StatusOK)
	cleared := assignAgent(t, handler, created.Thread.ID, "", namedPrincipalToken("alice"), "", http.StatusOK)
	if cleared.Job != nil || cleared.Thread.AssignedAgent != "" {
		t.Fatalf("clear=%+v, want the agent cleared and no Job", cleared)
	}
	stored, err := manager.Get(assigned.Job.ID)
	if err != nil || stored.Status != restjobs.StatusQueued || stored.CancellationRequested {
		t.Fatalf("Job after clearing=(%+v,%v), want it still queued", stored, err)
	}
}

func TestPinnedAgentIsInheritedByFollowups(t *testing.T) {
	handler, manager := ticketHandler(t)
	admitted, _, err := manager.AdmitThreadAs("pinned-run", "alice", restjobs.Request{Repository: "widget", Task: "first run"})
	if err != nil {
		t.Fatal(err)
	}
	pinned := assignAgent(t, handler, admitted.Thread.ID, "codex", namedPrincipalToken("alice"), "", http.StatusOK)
	if pinned.Job != nil || pinned.Thread.AssignedAgent != "codex" {
		t.Fatalf("pin=%+v, want the agent set and no new Job", pinned)
	}
	if snapshot, err := manager.GetThread(admitted.Thread.ID); err != nil || len(snapshot.Jobs) != 1 {
		t.Fatalf("Thread after pin=(%d,%v), want one Job", len(snapshot.Jobs), err)
	}
	if got := followupAgent(t, handler, manager, admitted.Thread.ID, `{"repository":"widget","task":"next"}`, "pinned-followup"); got != "codex" {
		t.Fatalf("follow-up agent=%q, want the pinned codex", got)
	}
	if got := followupAgent(t, handler, manager, admitted.Thread.ID, `{"repository":"widget","task":"named","agent":""}`, "pinned-named"); got != "" {
		t.Fatalf("follow-up naming Automatic agent=%q, want empty", got)
	}
}

func TestDashboardTicketShowsTaskAndNullJob(t *testing.T) {
	handler, _ := ticketHandler(t)
	r := httptest.NewRequest(http.MethodPost, "/v1/threads", strings.NewReader(`{"repository":"widget","task":"Board ticket","start":false}`))
	r.Header.Set("Idempotency-Key", "dashboard-ticket")
	r.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, r, restserver.Principal{ID: "alice", Role: "submitter"})
	if res.Code != http.StatusAccepted || !strings.Contains(res.Body.String(), `"job":null`) || !strings.Contains(res.Body.String(), `"task":"Board ticket"`) || !strings.Contains(res.Body.String(), `"status":"todo"`) || !strings.Contains(res.Body.String(), `"title":"Board ticket"`) {
		t.Fatalf("dashboard ticket status=%d body=%s", res.Code, res.Body.String())
	}
}
