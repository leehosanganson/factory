package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/issue"
	"github.com/leehosanganson/factory/internal/issue/poller"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestGitHubIssueConnectedAgent(t *testing.T) {
	w := newLeakWorld(t)
	i := restjobs.GitHubIssue{Number: 12, Repository: "octo/widget", Title: "UnseenTitle", Body: "- [ ] UnseenCriterion", Version: "v1", State: "open"}
	made, _, err := w.store.CreateTicketAs("import", "alice", restjobs.Ticket{Repository: "widget", Task: "UnseenTask", GitHub: &i})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/threads/" + made.Thread.ID
	linked := w.created(aliceHere, "/v1/threads", `{"repository":"widget","task":"Depends on import","start":false}`)
	if err := w.store.SetBlockerAs(linked, made.Thread.ID, "alice", false, true); err != nil {
		t.Fatal(err)
	}
	for _, who := range []leakCaller{aliceHere, adminHere} {
		for _, url := range []string{path, "/v1/threads", "/v1/threads/" + linked + "/blockers"} {
			r := w.asAgent(who, "GET", url, "")
			if r.Code != 200 || strings.Contains(r.Body.String(), "Unseen") {
				t.Errorf("%v %s: %d returned unsafe or unreadable ticket", who, url, r.Code)
			}
		}
	}
	if !strings.Contains(w.must(aliceHere, "GET", path, "").Body.String(), i.Title) {
		t.Fatal("human cannot read report")
	}
}

type issueClaimStore interface {
	restjobs.ThreadStore
	restjobs.GitHubTicketStore
	AddComment(context.Context, restjobs.Comment) (restjobs.ThreadEntry, error)
}

func TestGitHubIssueWorkerRequest(t *testing.T) {
	cfg := restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 128, MaxEventsPerJob: 16, MaxTaskBytes: 65536}
	t.Run("memory", func(t *testing.T) { checkIssueClaims(t, newTestManager(t, cfg)) })
	t.Run("SQLite", func(t *testing.T) {
		s, err := restjobs.OpenSQLiteStore(filepath.Join(webhookPrivateDir(t), "issue.db"), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseStore()
		checkIssueClaims(t, s)
	})
	t.Run("Postgres", func(t *testing.T) { checkIssueClaims(t, newPostgresAPIStore(t, 1, cfg)) })
}

func checkIssueClaims(t *testing.T, s issueClaimStore) {
	// Only PostgreSQL serves remote workers. Use the same claim encoder for all three queues.
	remote := &remoteWorkerStoreFake{}
	h := newGitHubTestHandlerWith(t, newFakeGitHub(t).URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: remote}, true)
	h.manager = s
	h.config.MaxTaskBytes = 65536
	number, claims := 0, 0
	take := func(t *testing.T) (restjobs.AttemptClaim, error) {
		if pg, ok := s.(*restjobs.PostgresStore); ok {
			claims++
			return pg.ClaimRemoteAttemptWithHarness(t.Context(), fmt.Sprintf("claim-%d", claims), "worker", "boot", []string{"widget"}, false, []string{"codex", "pi"}, []restjobs.HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "one"}, {Agent: "pi", Revision: 1, Provider: "local", Model: "two"}})
		}
		return s.ClaimNextAttempt()
	}
	for _, kind := range []string{"start", "answer", "send back", "mention", "check", "retry", "reassigned", "moved"} {
		for _, when := range []string{"before review", "before admission", "before claim", "running"} {
			t.Run(kind+"/"+when, func(t *testing.T) {
				number++
				i := restjobs.GitHubIssue{ID: int64(number), Number: number, Repository: "octo/widget", State: "open", Version: "v1", Title: "August", Body: "old report"}
				quote := func() string {
					return poller.IssueTask(issue.IssueSnapshot{Repository: i.Repository, Number: number, Title: i.Title, Body: i.Body, Version: i.Version})
				}
				initial := i
				made, _, err := s.CreateTicketAs(fmt.Sprint(number), "alice", restjobs.Ticket{Repository: "widget", Task: quote(), GitHub: &initial})
				if err != nil {
					t.Fatal(err)
				}
				id := made.Thread.ID
				edit := func() {
					old := i
					i.Title, i.Body, i.Version, i.Changed = "September", "new report", "v2", true
					if err := s.RefreshGitHubTicket(t.Context(), id, old, i, quote()); err != nil {
						t.Fatal(err)
					}
				}
				if kind != "start" {
					if _, err := s.AssignThreadAgentAs(id, "initial", "alice", false, "codex", true, i.Version); err != nil {
						t.Fatal(err)
					}
					first, err := take(t)
					if err != nil {
						t.Fatal(err)
					}
					if kind == "answer" {
						if err := s.RecordVerificationEvidenceForAttempt(first.Attempt, restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationAgentNotVerdict}, AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which month?"}}); err != nil {
							t.Fatal(err)
						}
					}
					if err := s.FinishAttempt(first.Attempt, restjobs.StatusSucceeded); err != nil {
						t.Fatal(err)
					}
				}
				admit := func(version string) error {
					switch kind {
					case "start", "reassigned":
						_, err := s.AssignThreadAgentAs(id, "start", "alice", false, "pi", true, version)
						return err
					case "check", "retry":
						if _, err := s.AddComment(t.Context(), restjobs.Comment{ThreadID: id, Author: "alice", CanStart: true, RecordOnly: true, Key: "review", Body: "reviewed", IssueVersion: version}); err != nil {
							return err
						}
						req := restjobs.Request{Repository: "widget", Task: "check the month"}
						_, _, _, err := s.AdmitThreadJobAs(id, "check", "alice", req)
						if kind == "retry" && err == nil {
							_, _, again, e := s.AdmitThreadJobAs(id, "check", "alice", req)
							if !again {
								t.Fatal("retry made a second job")
							}
							return e
						}
						return err
					}
					c := restjobs.Comment{ThreadID: id, Key: "answer", Author: "alice", CanStart: true, Body: "use the month", IssueVersion: version}
					if kind == "mention" {
						c.RecordOnly = true
						c.Body = "@pi use the month"
						c.Directory = restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi"}}}
						c.Reply = &restjobs.ReplyPolicy{Repository: "widget", ReadyAgents: []string{"pi"}}
					}
					_, err := s.AddComment(t.Context(), c)
					return err
				}
				if when == "before review" || when == "before admission" {
					edit()
				}
				if when == "before admission" {
					if err := admit("v1"); !errors.Is(err, restjobs.ErrIssueChanged) {
						t.Fatalf("stale review: %v", err)
					}
				}
				if err := admit(i.Version); err != nil {
					t.Fatal(err)
				}
				want, report := i, quote()
				if when == "before claim" {
					edit()
				}
				claim, err := take(t)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := s.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
						t.Error(err)
					}
				}()
				public, err := json.Marshal(claim.Job.Request)
				if err != nil || strings.Contains(string(public), "_reviewed") {
					t.Fatal("private prompt fields leaked to public request")
				}
				remote.claim = claim
				remote.claim.Attempt = projectClaimFor("widget").Attempt
				remote.claim.Attempt.JobID = claim.Job.ID
				if kind == "moved" {
					remote.claim.ThreadID = id
					remote.claim.ThreadPosition = 2
					remote.claim.TicketStart = 2
				}
				check := func() {
					body := strings.TrimSuffix(oldWorkerReplyClaim(), "}") + `,"thread_sessions":true}`
					r := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
					var got remoteClaimResponse
					if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil {
						t.Fatalf("claim status %d", r.Code)
					}
					task := got.Job.Request.Task
					if strings.Count(task, report) != 1 || got.Job.ID != claim.Job.ID {
						t.Errorf("wanted one copy of reviewed %s in %q", want.Version, task)
					}
					if kind == "mention" && (!got.Job.Request.Reply || !strings.Contains(task, "Ticket title: "+want.Title+"\n")) {
						t.Error("missing frozen mention title")
					}
					if kind == "moved" && got.TicketHistory == "" {
						t.Error("no history for moved agent")
					}
					if want.Version == "v1" && (strings.Contains(r.Body.String(), "September") || strings.Contains(r.Body.String(), "new report")) {
						t.Error("unreviewed edit reached worker")
					}
					if kind != "start" && kind != "reassigned" && !strings.Contains(task, "the month") {
						t.Error("missing answer")
					}
				}
				check()
				if when == "running" {
					edit()
					check()
				}
			})
		}
	}
}
