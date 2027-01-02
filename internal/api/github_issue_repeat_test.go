package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestPostgresImportedTicketRepeats(t *testing.T) {
	for _, action := range []string{"start again", "check", "try comment again", "reassign", "start afresh"} {
		for _, history := range []string{"failed", "stopped", "answered", "send back failed"} {
			for edits := 0; edits <= 2; edits++ {
				t.Run(fmt.Sprintf("%s/%s/%d", action, history, edits), func(t *testing.T) {
					checkImportedRepeat(t, action, history, edits)
				})
			}
		}
	}
}

func checkImportedRepeat(t *testing.T, action, history string, edits int) {
	var revision atomic.Int32
	fake := newIntakeIssueFake(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/issues/1") {
			fmt.Fprint(w, strings.Replace(issueOneJSON, "blank page", []string{"August", "September", "October"}[revision.Load()], 1))
			return
		}
		fake.server.Config.Handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	h := newGitHubTestHandler(t, server.URL)
	var pg *restjobs.PostgresStore
	if action == "start afresh" {
		pg, _ = newPostgresRemoteWorkerHTTPFixture(t)
		h = newGitHubTestHandlerWith(t, server.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: pg}, true)
		h.manager = pg
		testChoosableAgents(h, "codex")
	}
	h.config.MaxTaskBytes = 65536
	h.config.People = []Person{{ID: "admin", Role: "operator", Enabled: true}}
	connectGitHub(t, h, githubTestToken)
	if r := addGitHubProject(h, "octo/gadgets"); r.Code != 201 {
		t.Fatal(r.Code)
	}
	r := intakeCall(h, "POST", "/v1/projects/gadgets/github-issues", `{"repository":"octo/gadgets","id":101,"number":1}`)
	var result struct{ Ticket string }
	if json.Unmarshal(r.Body.Bytes(), &result) != nil || result.Ticket == "" {
		t.Fatal(r.Code)
	}
	m := h.manager.(issueClaimStore)
	id := result.Ticket
	read := func() restjobs.ThreadSnapshot {
		s, err := m.GetThread(id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	key := 0
	post := func(path, body string) {
		t.Helper()
		key++
		method, status := "POST", 200
		if path == "agent" {
			method = "PUT"
		}
		if path == "jobs" {
			status = 202
		}
		version := read().Thread.GitHub.Version
		req := httptest.NewRequest(method, "/v1/threads/"+id+"/"+path, strings.NewReader(strings.ReplaceAll(body, "VERSION", version)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", fmt.Sprintf("action-%d", key))
		if path == "jobs" {
			req.Header.Set("Factory-Issue-Version", version)
		}
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %.150s", path, w.Code, w.Body.String())
		}
	}
	claim := func() restjobs.AttemptClaim {
		t.Helper()
		if pg != nil {
			c, err := pg.ClaimRemoteAttemptWithHarness(t.Context(), fmt.Sprintf("claim-%d", key), "one", "boot", []string{"gadgets"}, true, []string{"codex"}, []restjobs.HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "one"}})
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		c, err := m.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	finish := func(c restjobs.AttemptClaim, status restjobs.Status) {
		if err := m.FinishAttempt(c.Attempt, status); err != nil {
			t.Fatal(err)
		}
	}
	assign := `{"agent":"automatic","issue_version":"VERSION"}`
	if pg != nil {
		assign = strings.Replace(assign, "automatic", "codex", 1)
	}
	post("agent", assign)
	first := claim()
	var instructions string
	comment := func(text string) {
		post("comments", fmt.Sprintf(`{"body":%q,"issue_version":"VERSION"}`, text))
		instructions += "\n\nFollow-up:\n" + text
	}
	switch history {
	case "failed":
		finish(first, restjobs.StatusFailed)
	case "stopped":
		finish(first, restjobs.StatusCanceled)
	default:
		if err := m.RecordVerificationEvidenceForAttempt(first.Attempt, restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationAgentNotVerdict}, AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which day?"}}); err != nil {
			t.Fatal(err)
		}
		finish(first, restjobs.StatusSucceeded)
		comment("Use Monday.")
		if history == "send back failed" {
			finish(claim(), restjobs.StatusSucceeded)
			comment("Also show the year.")
		}
		finish(claim(), restjobs.StatusFailed)
	}
	for n := 1; n <= edits; n++ {
		revision.Store(int32(n))
		if !h.refreshIssue(t.Context(), read(), true) {
			t.Fatal("refresh")
		}
	}
	const check = "Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply."
	switch action {
	case "check":
		post("jobs", fmt.Sprintf(`{"repository":"gadgets","task":%q}`, check))
		instructions += "\n\nFollow-up:\n" + check
	case "try comment again":
		comment("Keep the calendar.")
	case "reassign":
		post("agent", assign)
	default:
		post("jobs", `{"repository":"gadgets"}`)
	}
	if pg != nil {
		checkFreshIssue(t, pg, read(), instructions)
		return
	}
	c := claim()
	defer finish(c, restjobs.StatusSucceeded)
	remote := &remoteWorkerStoreFake{claim: c}
	worker := newGitHubTestHandlerWith(t, server.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: remote}, true)
	worker.manager, worker.config.MaxTaskBytes = m, 65536
	worker.config.RepositoryAliases["gadgets"] = struct{}{}
	remote.claim.Attempt = projectClaimFor("gadgets").Attempt
	remote.claim.Attempt.JobID = c.Job.ID
	body := strings.Replace(strings.TrimSuffix(oldWorkerReplyClaim(), "}")+`,"thread_sessions":true}`, "widget", "gadgets", 1)
	w := remoteRequest(worker, "/v1/worker/claims", body, remoteTestSecret)
	var got remoteClaimResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Job.ID != c.Job.ID {
		t.Fatalf("claim: %d %.150s", w.Code, w.Body.String())
	}
	if want := read().Thread.Task + instructions; got.Job.Request.Task != want || strings.Contains(got.TicketHistory, "UNTRUSTED ISSUE") || strings.Contains(got.TicketHistory, "Use Monday.") {
		t.Fatalf("want %q, got %q history %q", want, got.Job.Request.Task, got.TicketHistory)
	}
}

// Start afresh confirms the already queued job, not a new admission.
func checkFreshIssue(t *testing.T, pg *restjobs.PostgresStore, ticket restjobs.ThreadSnapshot, instructions string) {
	h := newPostgresRemoteWorkerHandler(t, pg)
	h.config.DashboardOperatorID = "admin"
	h.config.RepositoryAliases["gadgets"] = struct{}{}
	testChoosableAgents(h, "codex")
	a := h.harness.agents["codex"]
	a.created, a.moved = createdAgent{worker: "two", harness: "codex"}, 2
	h.harness.isolation = map[string]workerIsolation{"two": {moveAgents: true, seen: h.now()}}
	claim := func(key string, status int) remoteClaimResponse {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(fmt.Sprintf(`{"claim_id":%q,"worker_id":"two","boot_id":"boot","repositories":["gadgets"],"thread_sessions":true,"sandboxed":true,"ready_agents":["codex"]}`, key)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
		req.Header.Set("Factory-Agent-Sessions", "1")
		req.Header.Set("Factory-Fresh-Copy", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var got remoteClaimResponse
		if w.Code != status || status == 200 && json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("claim %s: %d", key, w.Code)
		}
		return got
	}
	claim("before", 204)
	choice := h.freshChoice(t.Context(), ticket, "admin", nil)
	if choice == nil {
		t.Fatal("no fresh choice")
	}
	body, _ := json.Marshal(choice)
	if r := githubCall(h, "POST", "/v1/threads/"+ticket.Thread.ID+"/fresh", string(body)); r.Code != 204 {
		t.Fatal(r.Code, r.Body.String())
	}
	got := claim("fresh", 200)
	if !got.FreshCopy || got.Job.ID != choice.Job || got.Job.Request.Task != ticket.Thread.Task+instructions || strings.Contains(got.TicketHistory, "UNTRUSTED ISSUE") || strings.Contains(got.TicketHistory, "Use Monday.") {
		t.Fatalf("fresh: %t task %q history %q", got.FreshCopy, got.Job.Request.Task, got.TicketHistory)
	}
}
