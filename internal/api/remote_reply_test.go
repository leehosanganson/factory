package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// oldWorkerReplyClaim is what a Worker that answers from text alone sends.
func oldWorkerReplyClaim() string {
	return strings.TrimSuffix(claimBody(true), "}") + `,"reply_jobs":true,"git_projects":true,"checks_presets":true}`
}

func TestReplyClaimOmitsProjectAndBindsEmptyPolicy(t *testing.T) {
	fake := newFakeGitHub(t)
	store := &githubClaimStore{bound: restjobs.RemotePublicationPolicy{Provider: "github"}}
	h := newGitHubTestHandlerWith(t, fake.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	connectGitHub(t, h, githubTestToken)
	if r := addGitHubProject(h, "octo/gadgets"); r.Code != http.StatusCreated {
		t.Fatal(r.Body.String())
	}
	ticket, _, err := h.manager.(restjobs.ThreadStore).CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "gadgets", Task: "Title\nThe details"})
	if err != nil {
		t.Fatal(err)
	}
	store.claim = projectClaimFor("gadgets")
	store.claim.Job.CreatedAt = time.Now()
	store.claim.Job.Request.Reply = &restjobs.ReplyRef{ThreadID: ticket.Thread.ID, Agent: "pi", AgentName: "Pi", RequestedBy: "alice"}
	r := remoteRequest(h, "/v1/worker/claims", oldWorkerReplyClaim(), remoteTestSecret)
	var claim remoteClaimResponse
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &claim) != nil || !claim.Job.Request.Reply {
		t.Fatalf("claim %d: %s", r.Code, r.Body)
	}
	if task := claim.Job.Request.Task; !strings.Contains(task, "You have no tools and no project access.") || !strings.Contains(task, "<ticket>Title\nThe details</ticket>") || !strings.HasSuffix(task, "inspect") {
		t.Fatalf("prompt: %s", task)
	}
	if store.bound != (restjobs.RemotePublicationPolicy{}) || claim.Publication != nil || claim.GitHubProject != nil || claim.GitProject != nil || claim.FolderProject != nil || claim.ChecksPreset != "" || strings.Contains(r.Body.String(), githubTestToken) {
		t.Fatalf("reply received project data: %s policy %+v", r.Body, store.bound)
	}
}

// A Worker that can give a reply the project gets it with its token, and still no publication policy or checks.
func TestReplyClaimCarriesTheProjectForACapableWorker(t *testing.T) {
	fake := newFakeGitHub(t)
	store := &githubClaimStore{bound: restjobs.RemotePublicationPolicy{Provider: "github"}}
	h := newGitHubTestHandlerWith(t, fake.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	connectGitHub(t, h, githubTestToken)
	if r := addGitHubProject(h, "octo/gadgets"); r.Code != http.StatusCreated {
		t.Fatal(r.Body.String())
	}
	ticket, _, err := h.manager.(restjobs.ThreadStore).CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "gadgets", Task: "Title\nThe details"})
	if err != nil {
		t.Fatal(err)
	}
	store.claim = projectClaimFor("gadgets")
	store.claim.Job.CreatedAt = time.Now()
	store.claim.Job.Request.Reply = &restjobs.ReplyRef{ThreadID: ticket.Thread.ID, Agent: "pi", AgentName: "Pi", RequestedBy: "alice"}
	body := strings.TrimSuffix(oldWorkerReplyClaim(), "}") + `,"project_replies":true}`
	r := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
	var claim remoteClaimResponse
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &claim) != nil || !claim.Job.Request.Reply {
		t.Fatalf("claim %d: %s", r.Code, r.Body)
	}
	if claim.ProjectReply == nil || claim.ProjectReply.ThreadID != "" || claim.GitHubProject == nil || claim.GitHubProject.Token != githubTestToken {
		t.Fatalf("the reply has no project: %+v", claim.ProjectReply)
	}
	if store.bound != (restjobs.RemotePublicationPolicy{}) || claim.Publication != nil || claim.ChecksPreset != "" || claim.Job.ThreadID != "" {
		t.Fatalf("the reply may publish or be checked: %+v, %+v", store.bound, claim)
	}
	if task := claim.Job.Request.Task; !strings.Contains(task, "your own copy of the project") || strings.Contains(task, "no project access") {
		t.Fatalf("prompt: %s", task)
	}
}

// Any agent of a Worker that gives replies the project can be asked, also one that cannot answer from text alone.
func TestAnyAgentRepliesOnACapableWorker(t *testing.T) {
	for _, capable := range []bool{false, true} {
		h := newGitHubTestHandlerWith(t, newFakeGitHub(t).URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: &remoteWorkerStoreFake{claimErr: restjobs.ErrNoQueuedJobs}}, true)
		testChoosableAgents(h, "pi", "codex")
		if h.agentStatuses()["pi"].supportsReply {
			t.Fatal("no Worker has reported Pi")
		}
		h.applyHarnessReport(harnessReport{WorkerID: "worker-1", BootID: "boot-1", Agents: []harnessAgentReport{
			{Name: "codex", Adapter: "codex", Result: "idle"}, {Name: "pi", Adapter: "pi", Result: "idle"},
		}})
		body := strings.TrimSuffix(claimBody(false), "}") + `,"ready_agents":["codex","pi"],"reply_jobs":true`
		if capable {
			body += `,"project_replies":true`
		}
		if r := remoteRequest(h, "/v1/worker/claims", body+"}", remoteTestSecret); r.Code != http.StatusNoContent {
			t.Fatalf("claim %d: %s", r.Code, r.Body)
		}
		if got := h.agentStatuses(); got["codex"].supportsReply != capable || !got["pi"].supportsReply {
			t.Errorf("project replies %v: codex replies %v, pi replies %v", capable, got["codex"].supportsReply, got["pi"].supportsReply)
		}
	}
}

// A store without capability filtering can still return an incompatible claim.
func TestReplyClaimRejectsInvalidStoreResultOrStaleJob(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		age        time.Duration
	}{
		{"old Worker", claimBody(false), time.Minute},
		{"stale", strings.TrimSuffix(claimBody(false), "}") + `,"reply_jobs":true}`, 10*time.Minute + time.Second},
		{"project gone", strings.TrimSuffix(claimBody(false), "}") + `,"project_replies":true}`, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &remoteWorkerStoreFake{claim: projectClaimFor("widget")}
			store.claim.Job.Request.Reply = &restjobs.ReplyRef{Agent: "pi"}
			if tc.name == "project gone" {
				store.claim.Job.Request.Repository = "gone"
			}
			store.claim.Job.CreatedAt = time.Now().Add(-tc.age)
			r := remoteRequest(newRemoteWorkerHandler(t, store), "/v1/worker/claims", tc.body, remoteTestSecret)
			if r.Code != http.StatusNoContent || r.Body.Len() != 0 || store.finishCalls != 1 || store.finishStatus != restjobs.StatusFailed {
				t.Fatalf("claim %d: %s, finishes %d: %s", r.Code, r.Body, store.finishCalls, store.finishStatus)
			}
		})
	}
}

func TestPostgresReplyWaitsForCapableWorker(t *testing.T) {
	for _, tc := range []struct{ name, first, last, capable, flags string }{
		{"pi last", "codex", "pi", "pi", `,"reply_jobs":true`},
		{"codex last", "pi", "codex", "pi", `,"reply_jobs":true`},
		{"project only", "codex", "codex", "codex", `,"project_replies":true`},
		{"expired", "codex", "codex", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, h := newPostgresRemoteWorkerHTTPFixture(t)
			th, _, err := store.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "widget", Task: "title"})
			if err != nil {
				t.Fatal(err)
			}
			entry, err := store.AddComment(t.Context(), restjobs.Comment{ThreadID: th.Thread.ID, Key: "comment", Author: "alice", Body: "@writer hi", Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "writer"}}}, Reply: &restjobs.ReplyPolicy{Repository: "widget", ReadyAgents: []string{"writer"}}})
			if err != nil || len(entry.SkippedReplies) > 0 {
				t.Fatalf("comment %+v: %v", entry, err)
			}
			reply := func() restjobs.ThreadReply {
				rows, err := store.ThreadReplies(t.Context(), th.Thread.ID)
				if err != nil || len(rows) != 1 {
					t.Fatalf("replies %+v: %v", rows, err)
				}
				return rows[0]
			}
			queued := reply()
			// The job enters the queue just after its triggering comment is recorded.
			job, err := store.Get(queued.JobID)
			if err != nil {
				t.Fatal(err)
			}
			now := job.CreatedAt.Add(restjobs.ReplyQueueLimit)
			h.now = func() time.Time { return now }
			for _, adapter := range []string{tc.first, tc.last} {
				h.applyHarnessReport(harnessReport{WorkerID: adapter, BootID: "boot", Agents: []harnessAgentReport{{Name: "writer", Adapter: adapter, Result: "idle"}, {Name: "editor", Adapter: "pi", Result: "idle"}}})
			}
			poll := func(worker, id, flags string, want int) postgresHTTPWorkerClaim {
				t.Helper()
				body := `{"claim_id":"` + id + `","worker_id":"` + worker + `","boot_id":"boot","repositories":["widget"],"ready_agents":["writer","editor"],"thread_sessions":true` + flags + "}"
				r := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
				var claim postgresHTTPWorkerClaim
				if r.Code != want || want == http.StatusOK && json.Unmarshal(r.Body.Bytes(), &claim) != nil {
					t.Errorf("%s: status %d, want %d", id, r.Code, want)
				}
				return claim
			}
			if tc.capable == "pi" && !h.agentStatuses()["writer"].supportsReply {
				t.Error("another report hid the Pi Worker")
			}
			poll("unknown", "missing-setup", `,"reply_jobs":true`, http.StatusNoContent)
			poll("codex", "legacy", "", http.StatusNoContent)
			poll("codex", "text", `,"reply_jobs":true`, http.StatusNoContent)
			if tc.name == "expired" {
				now = now.Add(time.Microsecond)
				poll("codex", "expired", `,"reply_jobs":true`, http.StatusNoContent)
				if got := reply().Status; got != restjobs.StatusFailed {
					t.Fatalf("expired reply: %s", got)
				}
				return
			}
			ordinary, _, err := store.AdmitAs("ordinary", "alice", restjobs.Request{Repository: "widget", Agent: "writer", Task: "work"})
			if err != nil {
				t.Fatal(err)
			}
			if got := poll("codex", "work", `,"reply_jobs":true`, http.StatusOK); got.Job.ID != ordinary.ID {
				t.Fatal("skipped ordinary work behind reply")
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				poll("codex", "repeat", `,"reply_jobs":true`, http.StatusNoContent)
			}()
			claim := poll(tc.capable, "capable", tc.flags, http.StatusOK)
			<-done
			if claim.Job.ID != queued.JobID {
				t.Fatal("wrong reply")
			}
			finish := strings.Replace(postgresHTTPFinishBody(claim), `"checks":[]`, `"reply":"hello","checks":[]`, 1)
			if r := remoteRequest(h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", finish, remoteTestSecret); r.Code != http.StatusOK || reply().Text != "hello" {
				t.Fatalf("reply finish: %d", r.Code)
			}
		})
	}
}

func TestPostgresReplyFinishRejectsChangesAndPublication(t *testing.T) {
	store, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.harness.agents = map[string]*agentHarness{"pi": {present: true, created: createdAgent{worker: "http-worker", harness: "writer"}, adapter: "pi", settings: HarnessSettings{Revision: 1, Validation: 1, Provider: "anthropic", Model: "m", Status: "passed", Confirmed: true}}}
	passOnTestWorker(h, "http-worker")
	h.keepWorkerLocked("http-worker", func(w *workerIsolation) {
		w.createdAgents = true
		w.setups = map[string]harnessSetup{"writer": {adapter: "pi"}}
	})
	h.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": {Provider: "github", Repository: "owner/widget", BaseBranch: "main"}}
	th, _, err := store.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "widget", Task: "title"})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.AddComment(context.Background(), restjobs.Comment{ThreadID: th.Thread.ID, Key: "comment", Author: "alice", Body: "@pi hi", Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi"}}}, Reply: &restjobs.ReplyPolicy{Repository: "widget", ReadyAgents: []string{"pi"}}})
	if err != nil || len(entry.SkippedReplies) > 0 {
		t.Fatalf("comment %+v: %v", entry, err)
	}
	r := remoteRequest(h, "/v1/worker/claims", `{"claim_id":"claim-1","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true,"reply_jobs":true}`, remoteTestSecret)
	var claim postgresHTTPWorkerClaim
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &claim) != nil || !strings.Contains(r.Body.String(), `"reply":true`) || strings.Contains(r.Body.String(), `"publication"`) {
		t.Fatalf("claim %d: %s", r.Code, r.Body)
	}
	path := "/v1/worker/attempts/" + claim.Job.ID + "/finish"
	good := strings.Replace(postgresHTTPFinishBody(claim), `"checks":[]`, `"reply":"hello","checks":[]`, 1)
	for _, bad := range []string{
		strings.Replace(good, `"checks":[]`, `"changes":[{"path":"a.txt","added":1}],"checks":[]`, 1),
		strings.Replace(good, `"evidence":`, `"publication":{},"evidence":`, 1),
	} {
		if r := remoteRequest(h, path, bad, remoteTestSecret); r.Code != http.StatusBadRequest {
			t.Fatalf("bad finish %d: %s", r.Code, r.Body)
		}
	}
	if r := remoteRequest(h, path, good, remoteTestSecret); r.Code != http.StatusOK {
		t.Fatalf("valid finish %d: %s", r.Code, r.Body)
	}
	replies, err := store.ThreadReplies(context.Background(), th.Thread.ID)
	if err != nil || len(replies) != 1 || replies[0].Text != "hello" {
		t.Fatalf("replies %+v: %v", replies, err)
	}
}
