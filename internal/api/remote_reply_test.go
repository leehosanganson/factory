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

func TestReplyClaimFailsOldWorkerOrStaleJob(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		age        time.Duration
	}{
		{"old Worker", claimBody(false), time.Minute},
		{"stale", strings.TrimSuffix(claimBody(false), "}") + `,"reply_jobs":true}`, 10*time.Minute + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &remoteWorkerStoreFake{claim: projectClaimFor("widget")}
			store.claim.Job.Request.Reply = &restjobs.ReplyRef{Agent: "pi"}
			store.claim.Job.CreatedAt = time.Now().Add(-tc.age)
			r := remoteRequest(newRemoteWorkerHandler(t, store), "/v1/worker/claims", tc.body, remoteTestSecret)
			if r.Code != http.StatusNoContent || r.Body.Len() != 0 || store.finishCalls != 1 || store.finishStatus != restjobs.StatusFailed {
				t.Fatalf("claim %d: %s, finishes %d: %s", r.Code, r.Body, store.finishCalls, store.finishStatus)
			}
		})
	}
}

func TestPostgresReplyFinishRejectsChangesAndPublication(t *testing.T) {
	store, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.harness.agents = map[string]*agentHarness{"pi": {present: true, settings: HarnessSettings{Revision: 1, Validation: 1, Provider: "anthropic", Model: "m", Status: "passed", Confirmed: true}}}
	passOnTestWorker(h, "http-worker")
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
