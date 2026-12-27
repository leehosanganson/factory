package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// The admin reads why Factory paused a schedule. Its owner reads it too, once the project is not hidden from them.
func TestAPausedScheduleSaysWhy(t *testing.T) {
	const ownerLost, assigneeLost = "The owner can no longer open this project.", "The assignee can no longer open this project."
	for name, test := range map[string]struct {
		member, former, want string
		owner                int
	}{
		"owner lost access":      {member: "dana", want: ownerLost, owner: http.StatusNotFound},
		"assignee lost access":   {member: "bob", want: assigneeLost, owner: http.StatusOK},
		"owner has no account":   {member: "bob", former: "bob", want: ownerLost, owner: http.StatusOK},
		"admin's name is needed": {member: "bob"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLeakWorld(t)
			bob, admin := leakCaller{"bob", false}, leakCaller{"admin", true}
			owner, assignee := bob, "dana"
			if test.want == "" {
				owner, assignee = leakCaller{"admin", false}, "bob"
			}
			id, _ := w.scheduleOf(owner, limitedProject, `{"kind":"person","owner":"`+assignee+`"}`)
			w.limit(test.member)
			for i := range w.handler.config.People {
				w.handler.config.People[i].Enabled = w.handler.config.People[i].ID != test.former
			}
			schedule, err := w.store.GetSchedule(id)
			w.check(err)
			if test.want != "" {
				assertError(t, w.ask(admin, "POST", "/v1/schedules/"+id+"/run", ""), http.StatusConflict, "schedule_blocked")
			}
			w.check(w.store.DispatchDueScheduleOccurrences(t.Context(), schedule.NextOccurrence(), 10))

			reason := func(body string) string {
				var answer struct {
					Schedules []struct {
						Reason string `json:"pause_reason"`
					} `json:"schedules"`
					Reason string `json:"pause_reason"`
				}
				w.check(json.Unmarshal([]byte(body), &answer))
				if len(answer.Schedules) == 1 {
					return answer.Schedules[0].Reason
				}
				return answer.Reason
			}
			for _, path := range []string{"/v1/schedules", "/v1/schedules/" + id} {
				if body := w.must(leakCaller{"admin", false}, "GET", path, "").Body.String(); reason(body) != test.want {
					t.Errorf("%s = %s, want %q", path, body, test.want)
				}
			}
			if body := w.must(admin, "GET", "/v1/schedules", "").Body.String(); reason(body) != test.want || strings.Contains(body, `"paused"`) != (test.want != "") {
				t.Errorf("dashboard = %s, want %q", body, test.want)
			}
			if test.want == "" {
				return
			}
			answer := w.ask(bob, "GET", "/v1/schedules/"+id, "")
			if answer.Code != test.owner || answer.Code == http.StatusOK && reason(answer.Body.String()) != test.want {
				t.Errorf("owner reads %d %s", answer.Code, answer.Body)
			}
			w.limit("bob", "dana")
			if body := w.must(bob, "GET", "/v1/schedules/"+id, "").Body.String(); reason(body) != test.want {
				t.Errorf("owner with access reads %s, want %q", body, test.want)
			}
			if page, err := w.store.ListThreads(t.Context(), 0, 0, 10); err != nil || len(page.Threads) != 0 {
				t.Errorf("tickets = %d, %v, want none", len(page.Threads), err)
			}
		})
	}
}

const sandboxNeeded = "This project's runs need the sandbox, which is not available right now. This starts when it is."

// A queued run of a limited project says that it waits for a Worker with the sandbox, wherever its person sees it.
func TestARunSaysItWaitsForTheSandbox(t *testing.T) {
	w := newLeakWorld(t)
	bob := leakCaller{"bob", true}
	thread, job := w.run("bob", limitedProject, "limited")
	open, _ := w.run("bob", "widget", "open")
	// The page of a ticket says it for the ticket and for the run.
	paths := map[string]int{"/v1/threads": 1, "/v1/threads/" + thread: 2, "/v1/jobs/" + job: 1}
	says := func(when string, want bool) {
		t.Helper()
		for path, times := range paths {
			if !want {
				times = 0
			}
			if body := w.must(bob, "GET", path, "").Body.String(); strings.Count(body, sandboxNeeded) != times {
				t.Errorf("%s: %s = %s, want the reason %v", when, path, body, want)
			}
		}
		if body := w.must(bob, "GET", "/v1/threads/"+open, "").Body.String(); strings.Contains(body, sandboxNeeded) {
			t.Errorf("%s: the run of an open project says %s", when, body)
		}
	}
	now := time.Now()
	w.handler.now = func() time.Time { return now }
	worker := func(id string, sandboxed bool) {
		w.handler.harness.mu.Lock()
		defer w.handler.harness.mu.Unlock()
		w.handler.recordSandboxedLocked(id, sandboxed, false, nil)
	}
	forget := func() { w.handler.live.access.until = time.Time{} }

	says("nothing limited", false)
	w.limit("bob")
	forget()
	says("no Worker yet", true)
	worker("old", false)
	says("a Worker without the sandbox", true)
	worker("new", true)
	says("a Worker with the sandbox", false)
	now = now.Add(workerIsolationLifetime - time.Second)
	w.handler.harness.mu.Lock()
	w.handler.recordWorkerLocked(harnessReport{WorkerID: "new"}, nil, now)
	w.handler.harness.mu.Unlock()
	now = now.Add(time.Minute)
	says("a busy Worker still reports", false)
	now = now.Add(workerIsolationLifetime)
	says("the Worker is gone", true)

	w.store.fail.Store(true)
	forget()
	if got := w.handler.sandboxWait(limitedProject); got != "" {
		t.Errorf("without the access it says %q", got)
	}
}

// A Worker from before the field and one that sends it both take runs of open projects. Only the second takes one of a
// limited project, and that run does not hold up the others.
func TestPostgresWorkerSaysItIsSandboxed(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	handler.config.RepositoryAliases["secret"] = struct{}{}
	handler.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	run := func(key, project string) string {
		thread, _, err := store.AdmitThreadAs(key, "alice", restjobs.Request{Repository: project, Task: key})
		if err != nil {
			t.Fatal(err)
		}
		return thread.Jobs[0].ID
	}
	claim := func(id, more string) string {
		response := remoteRequest(handler, "/v1/worker/claims", `{"claim_id":"`+id+`","worker_id":"worker-`+id+`","boot_id":"boot","repositories":["widget","secret"]`+more+`}`, remoteTestSecret)
		if response.Code == http.StatusNoContent {
			return ""
		}
		var claimed postgresHTTPWorkerClaim
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &claimed) != nil {
			t.Fatalf("claim %s = %d %s", id, response.Code, response.Body)
		}
		if finished := remoteRequest(handler, "/v1/worker/attempts/"+claimed.Job.ID+"/finish", postgresHTTPFinishBody(claimed), remoteTestSecret); finished.Code != http.StatusOK && finished.Code != http.StatusNoContent {
			t.Fatalf("finish = %d %s", finished.Code, finished.Body)
		}
		return claimed.Job.ID
	}

	if id, got := run("before", "secret"), claim("before", ""); got != id {
		t.Errorf("with nothing limited an old Worker got %q, want %s", got, id)
	}
	if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"widget"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	limited, open := run("limited", "secret"), run("open", "widget")
	if got := claim("old", ""); got != open {
		t.Errorf("an old Worker got %q, want the open run %s", got, open)
	}
	if got := claim("plain", `,"sandboxed":false`); got != "" {
		t.Errorf("a Worker without the sandbox got %q", got)
	}
	if got := claim("new", `,"sandboxed":true`); got != limited {
		t.Errorf("a sandboxed Worker got %q, want the limited run %s", got, limited)
	}
	if id, got := run("after", "widget"), claim("after", `,"sandboxed":true`); got != id {
		t.Errorf("a sandboxed Worker got %q, want the open run %s", got, id)
	}
}

// The shared API key is an operator, not a person, so its runs start for as long as it is configured.
func TestTheSharedKeyIsAnAdmin(t *testing.T) {
	h := newLeakWorld(t).handler
	if !h.isAdmin("legacy-shared") || h.isAdmin("someone") {
		t.Error("the shared key is not the admin")
	}
	h.key = restserver.APIKey{}
	if h.isAdmin("legacy-shared") {
		t.Error("a removed shared key is still the admin")
	}
}

// The admin reads on the project why its labelled issues make no tickets, and the other projects are still checked in time.
func TestPostgresIssueIntakeSaysThatItsOwnerCannotOpenTheProject(t *testing.T) {
	store, h := newPostgresIntakeFixture(t)
	fake := newIntakeIssueFake(t)
	h.github.apiBase = fake.server.URL
	h.github.client = &http.Client{Timeout: 5 * time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", response.Code, response.Body.String())
	}
	access, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "gadgets", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	poll := func(lastError string, tickets, removed int) {
		t.Helper()
		if err := h.pollIssueIntake(t.Context()); err != nil {
			t.Errorf("poll = %v", err)
		}
		if body := intakeCall(h, http.MethodGet, "/v1/intake", "").Body.String(); !strings.Contains(body, `"last_error":"`+lastError+`"`) {
			t.Errorf("intake = %s, want error %q", body, lastError)
		}
		if got := threadCount(t, store); got != tickets || len(fake.removedLabels()) != removed {
			t.Errorf("%d tickets, labels removed %v", got, fake.removedLabels())
		}
	}
	h.config.DashboardOperatorID = "someone-else"
	poll("owner_no_access", 0, 0)
	if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "gadgets", Revision: access.Revision, ChangedBy: "someone-else"}); err != nil {
		t.Fatal(err)
	}
	poll("", 1, 1)
}

// GitHub shows the admin this answer beside the delivery, like every other webhook problem.
func TestPostgresIssueWebhookSaysThatItsOwnerCannotOpenTheProject(t *testing.T) {
	store, _ := newPostgresIntakeFixture(t)
	handler := configuredGitHubWebhook(t, store, 4096, 2048)
	handler.config.GitHubWebhook.Generations = map[string]int64{"acme/issues": 1}
	if _, err := store.RegisterIntakeOwner(t.Context(), "acme/issues", "factory:ready", restjobs.IntakeOwnerWebhook); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	body := `{"action":"labeled","label":{"name":"factory:ready"},"issue":{"number":42,"title":"Fix","state":"open","labels":[{"name":"factory:ready"}]},"repository":{"full_name":"acme/issues"}}`
	response := githubWebhookRequest(handler, body, "one", "issues", true)
	assertError(t, response, http.StatusConflict, "owner_no_access")
	if threadCount(t, store) != 0 {
		t.Error("a refused issue made a ticket")
	}
}
