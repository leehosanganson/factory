package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func (f *filesTicket) checkCorrectionOwner(mode string, claim func(string, string, int) remoteClaimResponse, finish func(remoteClaimResponse, string)) {
	t, h := f.t, f.h
	switch mode {
	case "files missing", "start confirmed", "owner retry", "older owner retry":
		f.claims++
		f.follow("widget", "codex")
		claim("two", "before-report", 204)
		finish(claim("one", "report", 200), mode)
	}
	f.claims++
	agent := "codex"
	if mode == "any agent" {
		agent = ""
	}
	f.follow("widget", agent)
	switch mode {
	case "agent moved":
		a := h.harness.agents[agent]
		a.created = createdAgent{worker: "two", harness: agent}
		a.moved = 2
		h.harness.isolation["two"] = workerIsolation{moveAgents: true, seen: f.now}
	case "start confirmed":
		claim("two", "before", 204)
		delete(h.harness.isolation, "one")
		ticket, err := f.store.GetThread(f.thread)
		if err != nil {
			t.Fatal(err)
		}
		choice := h.freshChoice(t.Context(), ticket, "alice", nil)
		if choice == nil || choice.Destination != "two" || h.freshChoice(t.Context(), ticket, "alice", choice) == nil {
			t.Fatal("cannot confirm on second Worker")
		}
	case "owner offline":
		delete(h.harness.isolation, "one")
		claim("two", "other", 204)
		return
	case "ordinary", "older owner", "any agent", "owner retry", "older owner retry":
		claim("two", "other", 204)
		if c := claim("one", "owner", 200); c.Job.ID != f.next || c.TicketStart != 0 || c.FreshCopy {
			t.Fatal("owner did not resume the correction in place")
		}
		return
	}
	if c := claim("two", "other", 200); c.Job.ID != f.next || c.TicketStart == 0 || c.FreshCopy != (mode == "start confirmed") {
		t.Fatal("wrong start on second Worker")
	}
}

func TestPostgresMovedReview(t *testing.T) {
	ownership := []string{"ordinary", "agent moved", "files missing", "start confirmed", "owner offline", "older owner", "any agent", "owner retry", "older owner retry"}
	afterStart := []string{"older target", "downgraded owner", "interrupted start"}
	for _, mode := range append(append(ownership, afterStart...), "both", "gone", "unsent", "uncertain", "unknown folder", "old", "queue", "restart", "retry", "return", "return after workspace", "onward", "after fetch", "agent failed", "different base", "gitlab") {
		t.Run(mode, func(t *testing.T) {
			f := newFilesTicket(t)
			h, s := f.h, f.store
			dest := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
			if mode == "gitlab" {
				dest.Provider = "gitlab"
				dest.BaseURL = "https://gitlab.example.org"
			}
			h.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": dest}
			f.follow("widget", "codex")
			ownerCase := slices.Contains(ownership, mode)
			olderOwner := strings.HasPrefix(mode, "older owner") || mode == "return after workspace"
			claim := func(worker, key string, code int) remoteClaimResponse {
				t.Helper()
				req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(fmt.Sprintf(`{"claim_id":%q,"worker_id":%q,"boot_id":"boot","repositories":["widget"],"thread_sessions":true,"sandboxed":true,"ready_agents":["codex"]}`, key, worker)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
				req.Header.Set("Factory-Agent-Sessions", "1")
				req.Header.Set("Factory-Continue-PR", "1")
				if mode != "old" || worker == "one" {
					req.Header.Set("Factory-Move-PR", "1")
					req.Header.Set("Factory-Fresh-Copy", "1")
				}
				supportsStart := (ownerCase || mode == "return after workspace") && !(olderOwner && worker == "one")
				if slices.Contains(afterStart, mode) {
					supportsStart = worker == "two" && (mode != "downgraded owner" || key == "move")
				}
				if supportsStart {
					req.Header.Set("Factory-Ticket-Start", "1")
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
				if how == "interrupted start" {
					if _, err := s.Cancel(a.JobID); err != nil {
						t.Fatal(err)
					}
					if err := s.FinishRemoteAttempt(attempt, restjobs.StatusCanceled, restjobs.VerificationEvidence{}); err != nil {
						t.Fatal(err)
					}
					return
				}
				if how == "agent failed" {
					if err := s.FinishRemoteAttempt(attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureChecks, Run: &restjobs.RunSummary{Isolation: restjobs.IsolationProcess}}); err != nil {
						t.Fatal(err)
					}
					return
				}
				switch how {
				case "owner retry", "older owner retry", "unsent", "fetch failed", "unknown folder", "files missing", "start confirmed":
					failure := restjobs.FailureWorkspace
					if how == "files missing" {
						failure = restjobs.FailureNoFiles
					}
					if how == "unknown folder" || how == "start confirmed" {
						failure = restjobs.FailureTicketIdentity
					}
					if how == "fetch failed" {
						failure = restjobs.FailureReviewFetch
					}
					if err := s.FinishRemoteAttempt(attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: failure}); err != nil {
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
				evidence := restjobs.VerificationEvidence{}
				if c.Job.ID == initial.Job.ID {
					evidence.Checks = []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationPassed, Output: "Birch passed", DurationMS: 1234}}
				}
				if err := s.FinishRemotePublicationAttempt(attempt, status, evidence, result); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "gitlab" {
				finish(initial, "uncertain")
			} else {
				finish(initial, "published")
			}
			if ownerCase {
				f.checkCorrectionOwner(mode, claim, finish)
				return
			}
			ordinary := func(key string) string {
				t.Helper()
				ticket, _, err := s.AdmitSessionThreadAs(key, "alice", restjobs.Request{Repository: "widget", Task: "unrelated", Agent: "codex"})
				if err != nil {
					t.Fatal(err)
				}
				return ticket.Jobs[0].ID
			}
			var older string
			if mode == "queue" {
				older = ordinary("older")
			}
			var reads atomic.Int32
			checking := make(chan struct{}, 1)
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if mode == "restart" {
					select {
					case checking <- struct{}{}:
					case <-r.Context().Done():
						return
					}
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				if r.Method == "GET" && r.URL.Path == "/repos/acme/widget/pulls/3/reviews" {
					json.NewEncoder(w).Encode([]any{})
					return
				}
				if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/3" {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
				pr := restprovider.PullRequest{Number: 3, URL: out.URL, State: "open"}
				pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = out.Branch, out.Commit, dest.Repository
				pr.Base.Ref, pr.Base.Repo.FullName = "main", dest.Repository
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
			confirm := func(body string) {
				t.Helper()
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
			}
			if slices.Contains(afterStart, mode) {
				move := claim("two", "move", 200)
				if move.TicketStart == 0 {
					t.Fatal("missing start record")
				}
				finish(move, mode)
				next()
				if mode != "interrupted start" {
					claim("one", "other", 204)
					c := claim("two", "owner", 200)
					if c.Job.ID != f.next || c.TicketStart != 0 || c.FreshCopy {
						t.Fatal("downgraded owner did not resume in place")
					}
					if mode == "downgraded owner" {
						return
					}
					finish(c, "agent failed")
					next()
				}
				a.created.worker = "three"
				a.moved++
				h.harness.isolation["three"] = workerIsolation{moveAgents: true, seen: f.now}
				claim("three", "wait", 204)
				body := detail()
				if mode == "interrupted start" {
					if strings.Contains(body, `"fresh":`) || !strings.Contains(body, restjobs.FailureUpdateWorker.Reason()) {
						t.Fatal("expected update instead of unclaimable confirmation")
					}
					return
				}
				confirm(body)
				if c := claim("three", "fresh", 200); c.Job.ID != f.next || !c.FreshCopy || c.TicketStart != 0 {
					t.Fatal("older target did not receive the confirmed start")
				}
				return
			}
			switch mode {
			case "different base":
				claim("two", "wait", 204)
				body := detail()
				if strings.Contains(body, `"fresh":`) || !strings.Contains(body, "The pull request changed.") {
					t.Fatal("changed base offered fresh start or missing reason")
				}
				return
			case "queue":
				later := ordinary("later")
				for i, want := range []string{older, f.next, later} {
					c := claim("two", fmt.Sprint("queue-", i), 200)
					if c.Job.ID != want || reads.Load() != 0 {
						t.Fatalf("claim %d: got %s want %s; provider calls %d", i, c.Job.ID, want, reads.Load())
					}
					if i != 1 { // Keep the review in flight while the other slot takes work.
						finish(c, "unsent")
					}
				}
				return
			case "return after workspace":
				finish(claim("two", "move", 200), "unsent")
				next()
				h.harness.isolation["one"] = workerIsolation{moveAgents: true, seen: f.now}
				a.created.worker = "one"
				a.moved++
				claim("one", "return", 200)
				return
			case "retry", "return", "onward", "after fetch", "agent failed":
				worker := "two"
				for i, failure := range []restjobs.Failure{restjobs.FailureReviewLookup, restjobs.FailureReviewFetch, restjobs.FailureFetchTimeout, restjobs.FailureReviewHistory, restjobs.FailureReviewChanged, restjobs.FailureReviewClosed, restjobs.FailureReviewMerged, restjobs.FailureReviewPermission, restjobs.FailureReviewLocal, restjobs.FailureFreshSpace, restjobs.FailureWorkspace, restjobs.FailureSave} {
					c := claim(worker, fmt.Sprint("try-", i), 200)
					if worker == "one" {
						if c.Publication == nil || c.Publication.Moved || c.Publication.PreviousCommit != out.Commit {
							t.Fatal("return to the file owner must use ordinary continuation")
						}
						return
					}
					if c.Publication == nil || !c.Publication.Moved || c.Publication.PreviousCommit != out.Commit {
						t.Fatal("retry bypassed the moved review check")
					}
					next()
					claim(worker, fmt.Sprint("blocked-", i), 204)
					if owner, err := s.FilesWorker(f.next, false); err != nil || owner != "one" {
						t.Errorf("before fetch: owner %q, error %v", owner, err)
					}
					if mode == "after fetch" || mode == "agent failed" {
						if mode == "agent failed" {
							finish(c, mode)
						} else {
							finish(c, "uncertain")
						}
						if owner, err := s.FilesWorker(f.next, false); err != nil || owner != "two" {
							t.Fatal("lost local work after fetch", owner, err)
						}
						return
					}
					a := c.Attempt
					body := fmt.Sprintf(`{"generation":%d,"owner_token":%q,"worker_id":%q,"boot_id":%q,"status":"failed","evidence":{"failure":%q,"checks":[],"limitations":[%q]}}`, a.Generation, a.OwnerToken, a.WorkerID, a.BootID, failure, restjobs.LimitationAgentNotVerdict)
					w := remoteRequest(h, "/v1/worker/attempts/"+c.Job.ID+"/finish", body, remoteTestSecret)
					bodyAfter := detail()
					var ticket struct{ Jobs []submitterThreadJobResponse }
					if err := json.Unmarshal([]byte(bodyAfter), &ticket); err != nil || len(ticket.Jobs) < 4 {
						t.Fatalf("missing runs after %s: %v", failure, err)
					}
					if ticket.Jobs[len(ticket.Jobs)-2].Delivery != nil {
						t.Fatalf("offered a delivery for a failed preparation: %s", failure)
					}
					if v := ticket.Jobs[1].Verification; v == nil || len(v.Checks) != 1 || v.Checks[0].Output != "Birch passed" || v.Checks[0].DurationMS != 1234 {
						t.Errorf("lost the earlier computer's check result after %s", failure)
					}
					if w.Code != 200 || !strings.Contains(bodyAfter, failure.Reason()) {
						t.Fatalf("missing reason for %s; status %d", failure, w.Code)
					}
					if owner, err := s.FilesWorker(f.next, false); err != nil || owner != "one" {
						t.Errorf("after %s: owner %q, error %v", failure, owner, err)
					}
					switch failure {
					case restjobs.FailureReviewLookup, restjobs.FailureReviewFetch, restjobs.FailureFetchTimeout:
						if ticket.Jobs[len(ticket.Jobs)-1].Fresh != nil {
							t.Fatal("temporary failure required confirmation", failure)
						}
					default:
						claim(worker, fmt.Sprint("wait-", i), 204)
						confirm(bodyAfter)
					}
					if i == 0 && mode != "retry" {
						worker = "one"
						if mode == "onward" {
							worker = "three"
						}
						h.harness.isolation[worker] = workerIsolation{moveAgents: true, seen: f.now}
						h.harness.agents["codex"].created.worker = worker
						h.harness.agents["codex"].moved++
					}
				}
				return
			case "restart":
				c := claim("two", "retry", 200)
				if reads.Load() != 0 {
					t.Fatal("claim contacted GitHub")
				}
				publisher := restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, "fake", server.Client(), nil)
				result := make(chan restjobs.Failure, 1)
				go func() {
					_, failure := publisher.CheckMovedReview(t.Context(), *c.Publication)
					result <- failure
				}()
				select {
				case <-checking:
				case <-time.After(2 * time.Second):
					t.Fatal("review never started")
				}
				other := ordinary("other")
				if claim("two", "other", 200).Job.ID != other {
					t.Fatal("review blocked other slot")
				}
				h = newPostgresRemoteWorkerHandler(t, s)
				h.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": dest}
				again := claim("two", "retry", 200)
				if c.Job.ID != f.next || again.Attempt != c.Attempt || again.Publication == nil || !again.Publication.Moved || *again.Publication != *c.Publication || reads.Load() != 1 {
					t.Fatal("restart lost the claimed review or contacted GitHub")
				}
				close(release)
				if failure := <-result; failure != "" {
					t.Fatal(failure)
				}
				finish(again, "published")
				return
			case "unsent", "uncertain", "gitlab", "unknown folder":
				if mode == "unknown folder" {
					move := claim("two", "move", 200)
					if move.FreshCopy {
						t.Fatal("automatic move granted consent")
					}
					finish(move, mode)
					next()
				}
				claim("two", "wait", 204)
				body := detail()
				if mode != "unknown folder" && !strings.Contains(body, "Waiting for files on Birch") || !strings.Contains(body, `"destination":"Alder"`) {
					t.Fatal("missing wait or confirmation")
				}

				confirm(body)
				if mode == "gitlab" {
					claim("two", "fresh", 204)
					if run, err := s.Get(f.next); err != nil || run.Status != restjobs.StatusFailed {
						t.Fatal("did not stop uncertain send")
					}
					return
				}
				c := claim("two", "fresh", 200)
				if !c.FreshCopy || c.Job.ThreadPosition < 2 || c.Publication == nil || !c.Publication.Moved || c.Publication.PullNumber != 3 || c.Publication.PreviousCommit != strings.Repeat("a", 40) {
					t.Fatal("fresh start lost original review or used unconfirmed commit")
				}
				finish(c, "fetch failed")
				next()
				claim("two", "without-consent", 204)
				if !strings.Contains(detail(), `"destination":"Alder"`) {
					t.Fatal("failed fetch prevented another confirmation")
				}
				return
			case "old":
				claim("two", "blocked", 204)
				if body := detail(); strings.Contains(body, "Waiting for files") || !strings.Contains(body, "needs an update") {
					t.Fatal("missing upgrade reason")
				}
				return
			}
			for i := range 2 {
				key := fmt.Sprint("move-", i)
				c := claim("two", key, 200)
				if c.Job.ID != f.next || c.Publication == nil || c.Publication.Moved != (i == 0) || c.Publication.PullNumber != 3 || c.Publication.Branch != out.Branch || c.Publication.PreviousCommit != out.Commit || c.Job.ThreadPosition < 2 {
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
