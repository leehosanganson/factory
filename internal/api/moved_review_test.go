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
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestPostgresMovedReview(t *testing.T) {
	for _, mode := range []string{"both", "gone", "unsent", "uncertain", "old", "closed", "merged", "changed", "offline", "different base"} {
		t.Run(mode, func(t *testing.T) {
			f := newFilesTicket(t)
			h, s := f.h, f.store
			dest := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
			h.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": dest}
			f.follow("widget", "codex")
			claim := func(worker, key string, code int) remoteClaimResponse {
				t.Helper()
				req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(fmt.Sprintf(`{"claim_id":%q,"worker_id":%q,"boot_id":"boot","repositories":["widget"],"thread_sessions":true,"sandboxed":true,"ready_agents":["codex"]}`, key, worker)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
				req.Header.Set("Factory-Agent-Sessions", "1")
				if mode != "old" || worker == "one" {
					req.Header.Set("Factory-Continue-PR", "1")
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				var c remoteClaimResponse
				if w.Code != code || code == 200 && json.Unmarshal(w.Body.Bytes(), &c) != nil {
					t.Fatalf("%s: status %d, want %d", key, w.Code, code)
				}
				return c
			}
			initial := claim("one", "publish", 200)
			out := restjobs.ProviderOutcome{Provider: "github", Repository: dest.Repository, Number: 3, URL: "https://github.com/acme/widget/pull/3", Branch: "factory/job/" + initial.Job.ID, Commit: strings.Repeat("a", 40), State: "open"}
			finish := func(c remoteClaimResponse, how string) {
				t.Helper()
				a := c.Attempt
				attempt := restjobs.AttemptHandle{JobID: a.JobID, WorkerID: a.WorkerID, BootID: a.BootID, Generation: a.Generation, OwnerToken: a.OwnerToken}
				if how == "unsent" {
					if err := s.FinishRemoteAttempt(attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureWorkspace}); err != nil {
						t.Fatal(err)
					}
					return
				}
				if err := s.RecordRemotePublicationCommit(attempt, out.Commit); err != nil {
					t.Fatal(err)
				}
				status, result := restjobs.StatusSucceeded, restjobs.RemotePublicationResult{Outcome: &out}
				if how == "uncertain" {
					status, result = restjobs.StatusFailed, restjobs.RemotePublicationResult{Uncertain: true}
				}
				if err := s.FinishRemotePublicationAttempt(attempt, status, restjobs.VerificationEvidence{}, result); err != nil {
					t.Fatal(err)
				}
			}
			finish(initial, "published")
			var offline atomic.Bool
			offline.Store(mode == "offline")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && r.URL.Path == "/repos/acme/widget/pulls/3/reviews" {
					json.NewEncoder(w).Encode([]any{})
					return
				}
				if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/3" {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
				if offline.Load() {
					w.WriteHeader(503)
					return
				}
				pr := restprovider.PullRequest{Number: 3, URL: out.URL, State: "open"}
				if mode == "closed" {
					pr.State = "closed"
				}
				pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = out.Branch, out.Commit, dest.Repository
				pr.Base.Ref, pr.Base.Repo.FullName = "main", dest.Repository
				pr.Merged = mode == "merged"
				if mode == "changed" {
					pr.Head.Ref = "another-branch"
				}
				json.NewEncoder(w).Encode(pr)
			}))
			defer server.Close()
			h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, "fake", server.Client(), nil)
			next := func() { f.claims++; f.follow("widget", "codex") }
			if mode == "unsent" || mode == "uncertain" {
				next()
				c := claim("one", "local", 200)
				out.Commit = strings.Repeat("b", 40)
				finish(c, mode)
			}
			if mode != "gone" {
				next()
			}
			a := h.harness.agents["codex"]
			a.created = createdAgent{worker: "two", harness: "codex"}
			a.moved = 2
			h.harness.compute["one"] = computeRecord{name: "Birch"}
			h.harness.compute["two"] = computeRecord{name: "Alder"}
			h.harness.isolation["two"] = workerIsolation{moveAgents: true, seen: f.now}
			if mode == "gone" {
				delete(h.harness.isolation, "one")
				next()
			} else {
				claim("one", "stale", 204)
			}
			if mode == "different base" {
				dest.BaseBranch = "release"
				h.config.RemoteWorkerAPI.PublicationPolicies["widget"] = dest
			}
			detail := func() string {
				w := httptest.NewRecorder()
				h.ServeAsDashboardSubmitter(w, httptest.NewRequest("GET", "/v1/threads/"+f.thread, nil), restserver.Principal{ID: "alice", Role: "submitter"})
				if w.Code != 200 {
					t.Fatal(w.Code)
				}
				return w.Body.String()
			}
			switch mode {
			case "unsent", "uncertain", "different base":
				claim("two", "wait", 204)
				body := detail()
				if !strings.Contains(body, "Waiting for files on Birch") || mode != "different base" && !strings.Contains(body, `"destination":"Alder"`) {
					t.Fatal("missing wait or confirmation")
				}
				if mode == "different base" {
					return
				}
				var ticket struct {
					Jobs []struct {
						Fresh json.RawMessage `json:"fresh"`
					}
				}
				if err := json.Unmarshal([]byte(body), &ticket); err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest("POST", "/v1/threads/"+f.thread+"/fresh", strings.NewReader(string(ticket.Jobs[len(ticket.Jobs)-1].Fresh)))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h.ServeAsDashboardSubmitter(w, req, restserver.Principal{ID: "alice", Role: "submitter"})
				if w.Code != 204 {
					t.Fatal("fresh confirmation failed", w.Code)
				}
				c := claim("two", "fresh", 200)
				if c.Job.ThreadPosition < 2 || c.Publication == nil || c.Publication.PullNumber != 3 || c.Publication.PreviousCommit != strings.Repeat("a", 40) {
					t.Fatal("fresh start lost original review or used unconfirmed commit")
				}
				return
			case "old", "closed", "merged", "changed", "offline":
				claim("two", "blocked", 204)
				body := detail()
				if strings.Contains(body, `"fresh":`) || strings.Contains(body, "Waiting for files") {
					t.Fatal("review treated as local")
				}
				if mode == "offline" {
					if !strings.Contains(body, `"status":"queued"`) {
						t.Fatal("lost queue position")
					}
					offline.Store(false)
					claim("two", "retry", 200)
				} else if mode == "closed" && !strings.Contains(body, "The pull request is closed.") {
					t.Fatal("missing closed reason")
				} else if mode == "merged" && !strings.Contains(body, "The pull request was merged.") || mode == "changed" && !strings.Contains(body, "The pull request changed.") {
					t.Fatal("missing review refusal")
				} else if mode == "old" && !strings.Contains(body, "needs an update") {
					t.Fatal("missing upgrade reason")
				}
				return
			}
			for i := range 2 {
				key := fmt.Sprint("move-", i)
				c := claim("two", key, 200)
				if c.Job.ID != f.next || c.Publication == nil || c.Publication.PullNumber != 3 || c.Publication.Branch != out.Branch || c.Publication.PreviousCommit != out.Commit || c.Job.ThreadPosition < 2 {
					t.Fatal("did not continue original review")
				}
				if claim("two", key, 200).Job.ID != c.Job.ID {
					t.Fatal("lost claim")
				}
				claim("two", key+"-duplicate", 204)
				if body := detail(); strings.Contains(body, `"fresh":`) || !strings.Contains(body, "Alder") || !strings.Contains(body, out.URL) {
					t.Fatal("missing computer or review")
				}
				out.Commit = strings.Repeat([]string{"b", "c"}[i], 40)
				finish(c, "published")
				if i == 0 {
					next()
				}
			}
		})
	}
}
