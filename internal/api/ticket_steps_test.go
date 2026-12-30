package restapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

func TestTicketStepAssignment(t *testing.T) {
	h, m := ticketHandler(t)
	created := createTicket(t, h, "pair-ticket", `{"repository":"widget","task":"Make the page","start":false,"owner":"bob"}`)
	path := "/v1/threads/" + created.Thread.ID + "/agent"
	res := keyedRequest(h, http.MethodPut, path, `{"agent":"codex","checker":"claude"}`, namedPrincipalToken("bob"), "")
	if res.Code != 400 || !strings.Contains(res.Body.String(), "Idempotency-Key") {
		t.Errorf("keyless assignment: %d %s", res.Code, res.Body.String())
	}
	for _, body := range []string{`{"agent":"codex","checker":"codex"}`, `{"agent":"codex","checker":"missing"}`, `{"agent":"codex","checker":null}`, `{"agent":"automatic","checker":"claude"}`, `{"agent":"codex","checker":"claude","start":false}`} {
		res := keyedRequest(h, http.MethodPut, path, body, namedPrincipalToken("bob"), "assign")
		if res.Code != 400 {
			t.Fatalf("%s: %d", body, res.Code)
		}
	}
	if n, err := jobCount(m); n != 0 || err != nil {
		t.Fatalf("unexpected runs: %d %v", n, err)
	}
}

func TestTicketStepWait(t *testing.T) {
	h, _ := ticketHandler(t)
	snap := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "check", Request: restjobs.Request{Repository: "widget"}, Status: restjobs.StatusQueued}}, Steps: []restjobs.TicketStep{{JobID: "check", Agent: "tester", Kind: "check", State: restjobs.StatusQueued}}}
	worker := workerIsolation{seen: h.now(), ticketSteps: true, offer: &workerOffer{agents: []string{"tester"}, projects: []string{"other"}}}
	h.harness.isolation = map[string]workerIsolation{"second": worker}
	if got := h.projectDashboardThread(snap, "alice").Steps[0].WaitReason; got == "" {
		t.Error("wrong project counted as eligible")
	}
	worker.offer.projects = []string{"widget"}
	if got := h.projectDashboardThread(snap, "alice").Steps[0].WaitReason; got != "" {
		t.Errorf("unexpected wait: %s", got)
	}
}

func TestPostgresTicketStepResume(t *testing.T) {
	for _, waiting := range []string{"builder", "tester"} {
		for _, route := range []string{"jobs", "comments", "override", "race"} {
			t.Run(waiting+"/"+route, func(t *testing.T) {
				s, h := newPostgresRemoteWorkerHTTPFixture(t)
				testChoosableAgents(h, "builder", "tester", "other")
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				snap, _, err := s.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "widget", Task: "Build", Sessions: true, Criteria: []string{"Show title"}})
				must(err)
				id := snap.Thread.ID
				_, err = s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
				must(err)
				claim := func(agent, key string) restjobs.AttemptHandle {
					c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
					must(err)
					return c.Attempt
				}
				if waiting == "tester" {
					must(s.FinishRemoteAttempt(claim("builder", "first"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built"}))
				}
				must(s.FinishRemoteAttempt(claim(waiting, "ask"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which title?"}}))
				post := func(path, body, key string) *httptest.ResponseRecorder {
					return keyedRequest(h, http.MethodPost, "/v1/threads/"+id+"/"+path, body, namedPrincipalToken("alice"), key)
				}
				answer := func(key string) *httptest.ResponseRecorder {
					return post("jobs", `{"repository":"widget","task":"Main title"}`, key)
				}
				switch route {
				case "race":
					start := make(chan struct{})
					results := make(chan *httptest.ResponseRecorder, 2)
					for _, key := range []string{"one", "two"} {
						go func() { <-start; results <- answer(key) }()
					}
					close(start)
					a, b := <-results, <-results
					if a.Code == 409 {
						a, b = b, a
					}
					if a.Code != 202 || b.Code != 409 || !strings.Contains(b.Body.String(), "step_active") {
						t.Fatalf("answers: %d and %d: %s", a.Code, b.Code, b.Body.String())
					}
				case "comments":
					if res := post("comments", `{"body":"Main title"}`, "comment"); res.Code != 200 {
						t.Fatalf("comment: %d %s", res.Code, res.Body.String())
					}
				case "override":
					if res := post("jobs", `{"repository":"widget","task":"Main title","agent":"other"}`, "answer"); res.Code != 202 {
						t.Fatalf("answer: %d %s", res.Code, res.Body.String())
					}
				default:
					for range 2 {
						if res := answer("answer"); res.Code != 202 {
							t.Fatalf("answer: %d %s", res.Code, res.Body.String())
						}
					}
				}
				snap, err = s.GetThread(id)
				must(err)
				last := snap.Jobs[len(snap.Jobs)-1]
				if last.Status != restjobs.StatusQueued || last.Request.Agent != waiting || snap.Thread.Agent != waiting {
					t.Fatalf("queued %s for %s, want %s", last.Status, last.Request.Agent, waiting)
				}
				// A fresh Controller must see the queued step without in-process state.
				h = newPostgresRemoteWorkerHandler(t, s)
				testChoosableAgents(h, "builder", "tester", "other")
				if res := answer("after-restart"); res.Code != 409 || !strings.Contains(res.Body.String(), "step_active") {
					t.Fatalf("after restart: %d", res.Code)
				}
				claim(waiting, "resume")
				if res := answer("late"); res.Code != 409 || !strings.Contains(res.Body.String(), "step_active") {
					t.Fatalf("running: %d", res.Code)
				}
				if res := post("comments", `{"body":"One more detail"}`, "detail"); res.Code != 200 || strings.Contains(res.Body.String(), "started_job_id") || !strings.Contains(res.Body.String(), "One more detail") {
					t.Fatalf("detail: %d", res.Code)
				}
			})
		}
	}
}

func TestPostgresTicketStepApproval(t *testing.T) {
	for _, scenario := range []string{"edited", "added", "new commit", "missing head", "merged with new commit", "refused", "valid", "checker question"} {
		t.Run(scenario, func(t *testing.T) {
			s, h := newPostgresRemoteWorkerHTTPFixture(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			ticket, _, err := s.CreateTicketAs("ticket", "alice", restjobs.Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Show title"}})
			must(err)
			id := ticket.Thread.ID
			_, err = s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
			must(err)
			claimNumber := 0
			claim := func(agent string) restjobs.AttemptHandle {
				claimNumber++
				c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), fmt.Sprintf("%s-%d", agent, claimNumber), "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
				must(err)
				return c.Attempt
			}
			build := claim("builder")
			out := githubOutcome(strings.Repeat("a", 40))
			out.Branch = "factory/job/" + build.JobID
			_, err = s.BindRemotePublicationPolicy(build, restjobs.RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
			must(err)
			must(s.RecordRemotePublicationCommit(build, out.Commit))
			must(s.FinishRemotePublicationAttempt(build, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built"}, restjobs.RemotePublicationResult{Outcome: &out}))
			lines, err := s.ThreadCriteria(t.Context(), id)
			must(err)
			reply := fmt.Sprintf(`{"answer":"good","results":[{"id":%q,"passed":true,"proof":"Saw title"}]}`, lines[0].ID)
			if scenario == "checker question" {
				must(s.FinishRemoteAttempt(claim("tester"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which title?"}}))
				_, _, _, err = s.AdmitThreadJobAs(id, "answer", "alice", restjobs.Request{Repository: "widget", Task: "The main title"})
				must(err)
			}
			must(s.FinishRemoteAttempt(claim("tester"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: reply}))

			github := &fakeGitHub{head: out.Commit}
			switch scenario {
			case "edited", "added":
				text := "Show subtitle"
				change := restjobs.CriterionChange{Text: &text}
				if scenario == "edited" {
					change.ID, change.Revision = lines[0].ID, lines[0].Revision
				}
				_, err := s.ChangeCriterionAs(id, "alice", false, change)
				must(err)
			case "refused":
				github.refuse = 405
			case "new commit", "merged with new commit":
				github.head = strings.Repeat("b", 40)
				github.merged = scenario == "merged with new commit"
			case "missing head":
				github.head = ""
			}
			server := httptest.NewServer(github)
			defer server.Close()
			h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, mergeToken, server.Client(), nil)
			f := mergeFixture{handler: h, threadID: id}
			res := f.merge(t, alice, false)
			snap, err := s.GetThread(id)
			must(err)
			if scenario == "refused" {
				if res.Code < 400 || snap.Thread.CompletedAt != nil || github.puts.Load() != 1 || res.Body.Len() == 0 {
					t.Fatalf("refusal: %d %s", res.Code, res.Body.String())
				}
				return
			}
			if scenario == "valid" || scenario == "checker question" {
				if res.Code != 200 || snap.Thread.CompletedAt == nil || github.puts.Load() != 1 || github.shas[0] != out.Commit {
					t.Fatalf("expected one merge of the checked commit and completion: %d %s", res.Code, res.Body.String())
				}
				if retry := f.merge(t, alice, false); retry.Code != 200 || github.puts.Load() != 1 {
					t.Fatalf("retry: %d %s", retry.Code, retry.Body.String())
				}
				return
			}
			if snap.Thread.CompletedAt != nil || github.puts.Load() != 0 {
				t.Fatalf("stale check closed or merged the ticket: %d", res.Code)
			}
			wantMergeError(t, res, http.StatusConflict, "stale_check")
			_, err = s.StartTicketSteps(id, "retry", "alice", false, "builder", "tester")
			must(err)
		})
	}
}

func TestTicketStepAnswerOnly(t *testing.T) {
	h := &Handler{}
	answer := &restjobs.VerificationEvidence{Reply: "No files needed"}
	snap := restjobs.ThreadSnapshot{
		Jobs:  []restjobs.Snapshot{{ID: "build", Status: restjobs.StatusSucceeded, Verification: answer}, {ID: "check", Status: restjobs.StatusSucceeded}},
		Steps: []restjobs.TicketStep{{JobID: "check", Kind: "check", Report: &restjobs.CheckReport{Answer: "good"}}},
	}
	if _, err := h.mergeTarget(snap); err == nil {
		t.Fatal("accepted an empty check")
	}
	snap.Steps[0].Report.Results = []restjobs.CriterionProof{{ID: "line", Proof: "Read the note", Passed: new(true)}}
	if pr, err := h.mergeTarget(snap); pr != nil || err != nil {
		t.Fatalf("answer only: %v", err)
	}
	answer.ChangesTruncated = true
	if _, err := h.mergeTarget(snap); err == nil {
		t.Fatal("accepted a missing change as a plain answer")
	}
}

func TestTicketStepApproval(t *testing.T) {
	h, _ := ticketHandler(t)
	outcome := githubOutcome(strings.Repeat("a", 40))
	report := &restjobs.CheckReport{Answer: "good", Commit: outcome.Commit, Results: []restjobs.CriterionProof{{ID: "line", Proof: "Ran tests", Passed: new(true)}}}
	thread := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "build", Status: restjobs.StatusSucceeded, Provider: &outcome}, {ID: "check", Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{Reply: "Looks good"}}}, Steps: []restjobs.TicketStep{{JobID: "check", Kind: "check", Report: report}}}
	if pr, err := h.mergeTarget(thread); err != nil || pr == nil || pr.ID != "build" {
		t.Fatal("check hid the original pull request")
	}
	if len(h.projectDashboardThread(thread, "alice").Steps) != 1 || len(h.projectDashboardThread(thread, "bob").Steps) != 0 {
		t.Fatal("report visibility")
	}
	markCheckedHead(thread.Steps, "check", report.Commit)
	if report.Stale {
		t.Fatal("unchanged report is stale")
	}
	markCheckedHead(thread.Steps, "check", strings.Repeat("b", 40))
	if !report.Stale {
		t.Fatal("proof ignored new commit")
	}
	if pr, err := h.mergeTarget(thread); pr != nil || err == nil {
		t.Fatal("stale report offered for merge")
	}
}
