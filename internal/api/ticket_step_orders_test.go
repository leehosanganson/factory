package restapi

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Replay each path on a fresh ticket. The table models the choices independently
// of the server, including changing the future check before touching Build.
func TestPostgresTicketStepOrders(t *testing.T) {
	s, _ := newPostgresRemoteWorkerHTTPFixture(t)
	alice := restserver.Principal{ID: "alice", Role: "submitter"}
	type state struct {
		turn, check, result                        string
		stopped, question, second, paired, dispute bool
	}
	type order struct {
		state
		path []string
	}
	var orders []order
	var walk func(state, []string)
	walk = func(v state, path []string) {
		orders = append(orders, order{v, path})
		if len(path) == 5 {
			return
		}
		move := func(action string, next state) { walk(next, append(slices.Clone(path), action)) }
		if v.stopped || v.question {
			action := "restart"
			if v.question {
				action = "answer"
			}
			v.stopped, v.question, v.dispute = false, false, false
			move(action, v)
			return
		}
		if v.turn == "builder" || v.turn == "tester" {
			stopped, question := v, v
			stopped.stopped = true
			question.question = true
			move("stop", stopped)
			move("ask", question)
			if v.turn == "builder" {
				move("take-build", state{turn: "person", check: v.check})
				after := state{turn: v.check, second: v.second}
				if v.check == "tester" {
					after.check = "todo"
				}
				move("skip-build", after)
				for _, result := range []string{"finish", "publish", "folder"} {
					after := state{turn: v.check, result: result, second: v.second}
					switch v.check {
					case "tester":
						after.check = "review"
						after.paired = true
						if v.second && result == "finish" {
							after = question
						}
					case "todo":
						after.turn = "review"
					}
					move(result, after)
				}
			} else {
				move("skip-check", state{turn: v.check, result: v.result})
				move("take-check", state{turn: "person"})
				move("pass", state{turn: "review", result: v.result, paired: v.paired})
				if !v.paired || v.second {
					question.dispute = v.paired
					move("changes", question)
				} else {
					move("changes", state{turn: "builder", check: "tester", second: true, paired: true})
				}
			}
		}
		if v.turn == "builder" || v.turn == "person" && v.check != "" {
			for _, change := range []struct{ action, check string }{{"skip-check", "todo"}, {"take-check", "person"}} {
				if v.check != change.check {
					after := v
					after.check = change.check
					after.paired = false
					move(change.action, after)
				}
			}
		}
	}
	walk(state{turn: "builder", check: "tester", paired: true}, nil)
	t.Logf("%d orders", len(orders))
	if len(orders) > 2000 {
		rand.New(rand.NewPCG(1140, 5)).Shuffle(len(orders), func(i, j int) { orders[i], orders[j] = orders[j], orders[i] })
		orders = orders[:2000]
	}
	for _, v := range orders {
		wantBack := v.paired && (v.turn == "review" || v.stopped || v.dispute)
		for _, back := range []bool{false, true} {
			if back && !(wantBack && v.turn == "review") {
				continue
			}
			path := v.path
			name := strings.Join(path, "_")
			if name == "" {
				name = "initial"
			}
			if back {
				name += "_back"
			}
			t.Run(name, func(t *testing.T) {
				h := newPostgresRemoteWorkerHandler(t, s)
				h.config.People = []Person{{ID: alice.ID, Role: alice.Role, Enabled: true}}
				testChoosableAgents(h, "builder", "tester")
				folder := folderSyncRequest{BranchChecks: true, WorkerID: "worker", BootID: "boot", Projects: []FolderProject{{Name: "widget", State: "ready", Versioned: true}}}
				if slices.Contains(path, "folder") {
					delete(h.config.RepositoryAliases, "widget")
					h.folders.sync(folder)
				}
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				ticket, _, err := s.CreateTicketAs(name, "alice", restjobs.Ticket{Repository: "widget", Task: "Build", Sessions: true, Criteria: []string{"Show title"}})
				must(err)
				id := ticket.Thread.ID
				read := func() restjobs.ThreadSnapshot { snap, err := s.GetThread(id); must(err); return snap }
				defer func() {
					for _, job := range read().Jobs {
						if !job.Status.Terminal() {
							_, err := s.Cancel(job.ID)
							must(err)
						}
					}
				}()
				call := func(method, resource, body, key string) {
					t.Helper()
					res := keyedRequest(h, method, "/v1/threads/"+id+"/"+resource, body, namedPrincipalToken("alice"), key)
					if res.Code/100 != 2 {
						t.Fatalf("%s %s: %d %s", resource, body, res.Code, res.Body.String())
					}
				}
				call(http.MethodPut, "agent", `{"agent":"builder","checker":"tester"}`, name+"-pair")
				for i, action := range path {
					before := read()
					row := h.projectDashboardThread(before, "alice")
					step := row.Steps[len(row.Steps)-1]
					key := fmt.Sprintf("%s-%d", name, i)
					switch action {
					case "stop":
						if !row.CanStop {
							t.Fatal("missing stop")
						}
						res := keyedRequest(h, http.MethodPost, "/v1/jobs/"+step.JobID+"/cancel", "", namedPrincipalToken("alice"), "")
						if res.Code != http.StatusOK {
							t.Fatalf("stop: %d %s", res.Code, res.Body.String())
						}
					case "restart", "answer":
						call(http.MethodPost, "jobs", `{"repository":"widget","task":"Build"}`, key)
					case "finish", "ask", "folder", "publish", "pass", "changes":
						c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{step.Agent}, []restjobs.HarnessSelection{{Agent: step.Agent, Revision: 1, Provider: "local", Model: "test"}})
						must(err)
						e := restjobs.VerificationEvidence{Reply: "Built"}
						switch action {
						case "ask":
							e.AwaitingAnswer = &restjobs.AwaitingAnswer{Question: "Which title?"}
						case "folder":
							e = changed("title")
						case "publish":
							out := githubOutcome(strings.Repeat("a", 40))
							policy, err := s.BindRemotePublicationPolicy(c.Attempt, restjobs.RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
							must(err)
							out.Branch = policy.TargetBranch(c.Attempt.JobID)
							must(s.RecordRemotePublicationCommit(c.Attempt, out.Commit))
							must(s.FinishRemotePublicationAttempt(c.Attempt, restjobs.StatusSucceeded, e, restjobs.RemotePublicationResult{Outcome: &out}))
							github := httptest.NewServer(&fakeGitHub{head: out.Commit, branch: out.Branch})
							defer github.Close()
							h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(github.URL, mergeToken, github.Client(), nil)
							continue
						case "pass", "changes":
							lines, err := s.ThreadCriteria(t.Context(), id)
							must(err)
							answer := "good"
							if action == "changes" {
								answer = "needs_changes"
							}
							e.Reply = fmt.Sprintf(`{"answer":%q,"results":[{"id":%q,"passed":%t,"proof":"Read title"}]}`, answer, lines[0].ID, action == "pass")
						}
						must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusSucceeded, e))
					default:
						edit, kind, _ := strings.Cut(action, "-")
						previous := step.Checker
						if kind == "build" {
							previous = step.Builder
						}
						call(http.MethodPut, "agent", fmt.Sprintf(`{"agent":"","step":{"job_id":%q,"kind":%q,"previous":%q,"action":%q},"shown":{"agent":%q,"owner":%q,"step":%q,"revision":%d}}`, step.JobID, kind, previous, edit, row.AssignedAgent, before.Thread.Owner, row.ActiveStep, row.OwnerRevision), "")
					}
				}
				snap := read()
				row := h.projectDashboardThread(snap, "alice")
				want := map[string]restjobs.ThreadState{"person": restjobs.ThreadStateWorking, "todo": restjobs.ThreadStateTodo, "review": restjobs.ThreadStateReview, "builder": restjobs.ThreadStateQueued, "tester": restjobs.ThreadStateQueued}[v.turn]
				if v.stopped {
					want = restjobs.ThreadStateStopped
				}
				if v.question {
					want = restjobs.ThreadStateNeedsYou
				}
				queued := want == restjobs.ThreadStateQueued
				if row.State != want || row.CanStop != queued || row.Queued != queued {
					t.Fatalf("want %s, got %s (stop %t, queued %t)", want, row.State, row.CanStop, row.Queued)
				}
				comment := func(key string) {
					t.Helper()
					before := read()
					call(http.MethodPost, "comments", `{"body":"A note"}`, name+key)
					after := read()
					if len(after.Jobs) != len(before.Jobs) || after.StepTurn() != before.StepTurn() || after.Thread.Backlog != before.Thread.Backlog || (after.Thread.StartedAt == nil) != (before.Thread.StartedAt == nil) {
						t.Fatal("comment started work or changed the turn")
					}
				}
				if !v.question {
					comment("-comment")
				}
				for _, job := range snap.Jobs {
					if !job.Status.Terminal() && (!queued || job.ID != row.ActiveStep || job.Request.Agent != v.turn) {
						t.Fatal("unexpected live job")
					}
				}
				offer := ""
				for _, raw := range h.projectThreadJobs(t.Context(), snap, alice) {
					job := raw.(submitterThreadJobResponse)
					if job.CanAccept {
						offer += "finish"
					}
					if job.PullRequest != nil && job.PullRequest.CanMerge {
						offer += "publish"
					}
					if job.FolderResult != nil && job.FolderResult.CanApprove {
						offer += "folder"
					}
				}
				wantOffer := ""
				if v.turn == "review" {
					wantOffer = v.result
					if wantOffer == "" {
						wantOffer = "finish"
					}
				}
				if offer != wantOffer {
					t.Errorf("offered %q, want %q", offer, wantOffer)
				}
				if row.Review == nil || row.Review.Paired != wantBack || row.Review.SendBack != wantBack || row.Review.TakeOver != v.dispute || row.Review.Restart != (v.stopped && !wantBack) {
					t.Fatalf("unexpected review: %+v", row.Review)
				}
				if !back {
					merge := keyedRequest(h, http.MethodPost, "/v1/threads/"+id+"/merge", "", namedPrincipalToken("alice"), "")
					if (merge.Code/100 == 2) != (offer != "") {
						t.Fatalf("offer %q: merge %d %s", offer, merge.Code, merge.Body)
					}

					if offer == "folder" {
						if merge.Code != http.StatusAccepted {
							t.Fatal("folder not queued")
						}
						actions := h.folders.sync(folder).Actions
						if len(actions) != 1 || actions[0].Kind != "apply" || actions[0].ShortID != row.Review.JobID[:8] {
							t.Fatalf("wrong folder change: %+v", actions)
						}
						folder.Results = []folderResultDTO{{ID: actions[0].ID, OK: true}}
						h.folders.sync(folder)
					}
				}
				if back || offer == "" {
					res := keyedRequest(h, http.MethodPut, "/v1/threads/"+id+"/agent", `{"agent":"builder","checker":"tester"}`, namedPrincipalToken("alice"), name+"-send")
					if (res.Code/100 == 2) != wantBack {
						t.Fatalf("send back: %d %s", res.Code, res.Body)
					}
					if wantBack {
						after := read()
						if len(after.Jobs) != len(snap.Jobs)+1 || after.Jobs[len(snap.Jobs)].Request.Agent != "builder" {
							t.Fatal("send back did not start Build")
						}
						if back {
							return
						}
					}
				}
				if queued || v.stopped || v.question {
					if v.question && row.Question == "" {
						t.Fatal("no question to answer")
					}
					if row.Agent != v.turn || row.StepTurn != restjobs.AgentTurn {
						t.Fatalf("expected %s, got %s", v.turn, row.Agent)
					}
					return
				}
				if row.Agent != "" || row.AssignedAgent != "" || snap.Thread.Owner != "alice" {
					t.Errorf("not personal: %q %q %q", row.Agent, row.AssignedAgent, snap.Thread.Owner)
				}
				if v.turn != "review" {
					if v.turn == "person" {
						call(http.MethodPut, "working", `{"working":false}`, "")
					}
					comment("-todo")
					backlog := true
					_, err := s.MoveThreadAs(id, "alice", false, "", "", &backlog)
					must(err)
					comment("-backlog")
					call(http.MethodPut, "working", `{"working":true}`, "")
					call(http.MethodPost, "complete", "", "")
				}
				if read().Thread.CompletedAt == nil {
					t.Fatal("ticket still open")
				}
			})
		}
	}
}
