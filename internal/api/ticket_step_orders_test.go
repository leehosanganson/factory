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
		criteria, proofLines                       int
		report, stale                              bool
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
		move := func(action string, next state) {
			next.criteria = v.criteria
			walk(next, append(slices.Clone(path), action))
		}
		change := func(action string, delta int) {
			next := v
			next.criteria += delta
			if next.criteria == 0 {
				if v.turn == "tester" && !v.stopped && !v.question {
					next = state{turn: v.check, result: v.result}
				}
				if v.check == "tester" {
					next.check = "todo"
					next.paired = false
				}
			}
			// Deleting an appended line can restore the exact original list.
			if action != "add" && v.criteria <= v.proofLines {
				next.proofLines = -1
			}
			next.stale = v.report && next.criteria != next.proofLines
			walk(next, append(slices.Clone(path), action))
		}
		change("add", 1)
		if v.criteria > 0 {
			change("edit", 0)
			change("mark", 0)
			change("delete", -1)
		}
		if v.stale && v.criteria > 0 {
			check := "todo"
			if v.paired {
				check = "review"
			}
			move("recheck", state{turn: "tester", check: check, paired: v.paired, second: v.second, result: v.result})
		}
		if v.stopped || v.question {
			if v.turn == "tester" && v.criteria == 0 {
				return
			}
			action := "restart"
			if v.question {
				action = "answer"
			}
			v.stopped, v.question, v.dispute = false, false, false
			v.report, v.stale = false, false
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
				move("pass", state{turn: "review", result: v.result, paired: v.paired, second: v.second, report: true, proofLines: v.criteria})
				if !v.paired || v.second {
					question.report, question.proofLines = true, v.criteria
					question.dispute = v.paired
					move("changes", question)
				} else {
					move("changes", state{turn: "builder", check: "tester", second: true, paired: true})
				}
			}
		}
		if v.turn == "builder" || v.turn == "person" && v.check != "" {
			for _, change := range []struct{ action, check string }{{"skip-check", "todo"}, {"take-check", "person"}} {
				if v.check != change.check && (v.criteria > 0 || change.check == "person") {
					after := v
					after.check = change.check
					after.paired = false
					move(change.action, after)
				}
			}
		}
	}
	walk(state{turn: "builder", check: "tester", paired: true, criteria: 1}, nil)
	t.Logf("%d orders", len(orders))
	if len(orders) > 2000 {
		rand.New(rand.NewPCG(1140, 5)).Shuffle(len(orders), func(i, j int) { orders[i], orders[j] = orders[j], orders[i] })
		// Always include the short paths, including both stale-check regressions.
		short := slices.DeleteFunc(slices.Clone(orders), func(o order) bool { return len(o.path) > 3 })
		long := slices.DeleteFunc(orders, func(o order) bool { return len(o.path) <= 3 })
		orders = append(short, long[:2000-len(short)]...)
	}
	orders = append(orders,
		order{state{turn: "review", result: "publish", paired: true, report: true, stale: true, criteria: 1}, []string{"publish", "pass", "new-commit"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, stale: true, criteria: 1}, []string{"publish", "ask", "answer", "pass", "new-commit"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, criteria: 1}, []string{"publish", "outside", "pass"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, criteria: 1}, []string{"publish", "pass", "new-commit", "recheck", "pass"}},
		order{state{turn: "review", report: true, criteria: 1, stale: true}, []string{"skip-build", "pass", "owner", "edit"}},
		order{state{turn: "review", report: true, criteria: 1}, []string{"skip-build", "pass", "owner", "edit", "recheck", "pass"}},
		order{state{turn: "review", report: true, criteria: 0, stale: true}, []string{"skip-build", "pass", "owner", "delete"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, criteria: 0, stale: true}, []string{"publish", "pass", "owner", "delete"}},
		order{state{turn: "tester", paired: true, second: true, question: true, dispute: true, report: true, stale: true}, []string{"publish", "changes", "publish", "changes", "delete"}},
	)
	for _, v := range orders {
		pairedDecision := v.paired && (v.report || v.stopped)
		wantBack := pairedDecision && v.criteria > 0
		wantComment := v.criteria == 0 && !v.question && (v.turn == "review" || v.stopped && v.turn == "tester")
		retry := v.criteria > 0 && v.stale || v.stopped && !v.paired && (v.turn != "tester" || v.criteria > 0)
		for _, back := range []bool{false, true} {
			if back && !((wantBack || wantComment) && (v.turn == "review" || v.stale)) {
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
				owner := alice
				h.config.People = []Person{{ID: alice.ID, Role: alice.Role, Enabled: true}, {ID: "bob", Role: alice.Role, Enabled: true}}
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
					res := keyedRequest(h, method, "/v1/threads/"+id+"/"+resource, body, namedPrincipalToken(owner.ID), key)
					if res.Code/100 != 2 {
						t.Fatalf("%s %s: %d %s", resource, body, res.Code, res.Body.String())
					}
				}
				call(http.MethodPut, "agent", `{"agent":"builder","checker":"tester"}`, name+"-pair")
				var published *fakeGitHub
				for i, action := range path {
					before := read()
					row := h.projectDashboardThread(before, owner.ID)
					step := row.Steps[len(row.Steps)-1]
					key := fmt.Sprintf("%s-%d", name, i)
					switch action {
					case "edit", "add", "delete", "mark":
						lines, err := s.ThreadCriteria(t.Context(), id)
						must(err)
						text := key
						change := restjobs.CriterionChange{Text: &text}
						if action != "add" {
							line := lines[len(lines)-1]
							change.ID, change.Revision = line.ID, line.Revision
							if action == "delete" {
								change.Text, change.Delete = nil, true
							} else if action == "mark" {
								checked := !line.Checked
								change.Text, change.Checked = nil, &checked
							}
						}
						_, err = s.ChangeCriterionAs(id, owner.ID, false, change)
						must(err)
					case "stop":
						if !row.CanStop {
							t.Fatal("missing stop")
						}
						res := keyedRequest(h, http.MethodPost, "/v1/jobs/"+step.JobID+"/cancel", "", namedPrincipalToken(owner.ID), "")
						if res.Code != http.StatusOK {
							t.Fatalf("stop: %d %s", res.Code, res.Body.String())
						}
					case "owner":
						_, err := s.AssignThreadOwnerAs(id, "alice", false, "bob")
						must(err)
						owner.ID = "bob"
						if _, ok := h.projectThreadJobs(t.Context(), read(), owner)[0].(teammateThreadJobResponse); !ok {
							t.Fatal("new owner can see the old task")
						}
					case "outside":
						published.head = strings.Repeat("c", 40)
					case "new-commit":
						published.head = strings.Repeat("b", 40)
						h.projectThreadJobs(t.Context(), before, alice)
						if !h.projectDashboardThread(before, alice.ID).Review.Restart {
							t.Fatal("no Check again on changed commit")
						}
					case "restart", "answer", "recheck":
						call(http.MethodPost, "jobs", `{"repository":"widget","task":"Continue"}`, key)
					case "finish", "ask", "folder", "publish", "pass", "changes":
						c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{step.Agent}, []restjobs.HarnessSelection{{Agent: step.Agent, Revision: 1, Provider: "local", Model: "test"}})
						must(err)
						if c.Review != nil && c.Review.PendingBuild != "" {
							must(s.PinCheck(t.Context(), &c, h.checkHead))
							if c.Review.Commit != published.head {
								t.Fatalf("checking %s instead of %s", c.Review.Commit, published.head)
							}
						}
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
							published = &fakeGitHub{head: out.Commit, branch: out.Branch}
							github := httptest.NewServer(published)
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
							var results []string
							for _, line := range lines {
								results = append(results, fmt.Sprintf(`{"id":%q,"passed":%t,"proof":"Read title"}`, line.ID, action == "pass"))
							}
							e.Reply = fmt.Sprintf(`{"answer":%q,"results":[%s]}`, answer, strings.Join(results, ","))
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
				row := h.projectDashboardThread(snap, owner.ID)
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
					body := `{"body":"A note"}`
					if wantComment {
						body = `{"body":"A note","start":false}`
					}
					call(http.MethodPost, "comments", body, name+key)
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
				for _, raw := range h.projectThreadJobs(t.Context(), snap, owner) {
					job, full := raw.(submitterThreadJobResponse)
					if !full {
						other := raw.(teammateThreadJobResponse)
						job.CanAccept, job.PullRequest, job.FolderResult = other.CanAccept, other.PullRequest, other.FolderResult
					}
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
				if v.turn == "review" && (!v.stale || v.criteria == 0) {
					wantOffer = v.result
					if wantOffer == "" {
						wantOffer = "finish"
					}
				}
				if offer != wantOffer {
					t.Errorf("offered %q, want %q", offer, wantOffer)
				}
				if row.Review == nil || row.Review.Paired != wantBack || row.Review.SendBack != wantBack || row.Review.CommentBack != wantComment || row.Review.TakeOver != (v.dispute && wantBack) || row.Review.Restart != retry {
					t.Fatalf("unexpected review: %+v", row.Review)
				}
				if v.report && !retry && !v.question {
					res := keyedRequest(h, http.MethodPost, "/v1/threads/"+id+"/jobs", `{"repository":"widget","task":"Continue"}`, namedPrincipalToken(owner.ID), name+"-again")
					if res.Code != http.StatusConflict {
						t.Fatalf("restart of a current check: %d", res.Code)
					}
				}
				if !back {
					merge := keyedRequest(h, http.MethodPost, "/v1/threads/"+id+"/merge", "", namedPrincipalToken(owner.ID), "")
					if (merge.Code/100 == 2) != (offer != "") {
						t.Fatalf("offer %q: merge %d %s", offer, merge.Code, merge.Body)
					}

					if offer == "publish" && (len(published.shas) != 1 || published.shas[0] != published.head) {
						t.Fatal("did not merge the checked head")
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
				if v.stale && retry && !back {
					call(http.MethodPost, "jobs", `{"repository":"widget","task":"Continue"}`, name+"-again")
					after := read()
					last := after.Steps[len(after.Steps)-1]
					if len(after.Jobs) != len(snap.Jobs)+1 || last.JobID != after.Jobs[len(snap.Jobs)].ID || last.Agent != "tester" || last.Kind != "check" || last.State != restjobs.StatusQueued {
						t.Fatalf("did not queue a fresh check: %+v", last)
					}
					return
				}
				if back || offer == "" {
					res := keyedRequest(h, http.MethodPut, "/v1/threads/"+id+"/agent", `{"agent":"builder","checker":"tester"}`, namedPrincipalToken(owner.ID), name+"-send")
					if (res.Code/100 == 2) != wantBack {
						t.Fatalf("send back: %d %s", res.Code, res.Body)
					}
					if wantComment {
						call(http.MethodPost, "comments", `{"body":"Fix the title"}`, name+"-note")
					}
					if wantBack || wantComment {
						after := read()
						if wantComment && len(after.Steps) != 0 {
							t.Fatal("comment started another pair")
						}
						agent := "builder"
						if snap.Steps[len(snap.Steps)-1].Builder == restjobs.SkipStep {
							agent = "tester"
						}
						if len(after.Jobs) != len(snap.Jobs)+1 || after.Jobs[len(snap.Jobs)].Request.Agent != agent {
							t.Fatal("send back did not start Build")
						}
						return
					}
				}
				if queued || v.stopped || v.question {
					if v.question && row.Question == "" {
						t.Fatal("no question to answer")
					}
					if row.Agent != v.turn || row.StepTurn != restjobs.AgentTurn {
						t.Fatalf("expected %s, got %s", v.turn, row.Agent)
					}
					if queued {
						res := keyedRequest(h, http.MethodPost, "/v1/jobs/"+row.ActiveStep+"/cancel", "", namedPrincipalToken(owner.ID), "")
						if res.Code != 200 {
							t.Fatalf("owner cannot stop: %d", res.Code)
						}
					} else if v.question || retry {
						call(http.MethodPost, "jobs", `{"repository":"widget","task":"Continue"}`, name+"-continue")
						after := read()
						if len(after.Jobs) != len(snap.Jobs)+1 || v.criteria == 0 && len(after.Steps) > 0 && after.Steps[len(after.Steps)-1].Kind == "check" {
							t.Fatal("owner could not continue")
						}
					} else {
						t.Fatal("no owner action")
					}
					return
				}
				if row.Agent != "" || row.AssignedAgent != "" || snap.Thread.Owner != owner.ID {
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
