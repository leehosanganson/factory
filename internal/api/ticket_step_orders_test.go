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
// Every order has a ticket of its own, so the long list runs in four tests, side by side.
func TestPostgresTicketStepOrders1(t *testing.T) { ticketStepOrders(t, 0) }
func TestPostgresTicketStepOrders2(t *testing.T) { ticketStepOrders(t, 1) }
func TestPostgresTicketStepOrders3(t *testing.T) { ticketStepOrders(t, 2) }
func TestPostgresTicketStepOrders4(t *testing.T) { ticketStepOrders(t, 3) }

func ticketStepOrders(t *testing.T, quarter int) {
	t.Helper()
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
	// Keep every path through two moves and a deterministic sample of longer ones.
	rand.New(rand.NewPCG(1140, 5)).Shuffle(len(orders), func(i, j int) { orders[i], orders[j] = orders[j], orders[i] })
	short := slices.DeleteFunc(slices.Clone(orders), func(o order) bool { return len(o.path) > 2 })
	long := slices.DeleteFunc(orders, func(o order) bool { return len(o.path) <= 2 })
	orders = append(short, long[:24]...)
	// Exercise assignment at every short prefix, before and after a handoff.
	for _, o := range orders {
		if len(o.path) <= 2 {
			orders = append(orders, order{path: append(slices.Clone(o.path), "ticket")})
		}
	}
	orders = append(orders,
		order{path: []string{"automatic"}},
		order{path: []string{"skip-build", "pass", "board"}},
		order{path: []string{"finish", "automatic"}},
		order{path: []string{"instruct", "finish", "instruct", "ticket"}},
		order{path: []string{"comment", "mention", "stop", "ticket"}},
		order{path: []string{"assign-build", "assign-check", "finish", "board"}},
		order{path: []string{"person", "start-later", "start", "ticket"}},
		order{path: []string{"unassign", "unassign", "metadata", "board"}},
		order{path: []string{"finish", "pass", "add", "move", "handover"}},
		order{path: []string{"finish", "pass", "reopen", "ticket"}},
		order{path: []string{"fail", "ticket"}},
		order{path: []string{"skip-build", "instruct", "ticket"}},
		order{path: []string{"publish", "changes", "publish", "changes", "publish", "changes", "owner", "ticket"}},
		order{path: []string{"skip-check", "skip-build", "pin", "undo", "ticket"}},
		order{path: []string{"skip-check", "skip-build", "delete", "board"}},
		order{path: []string{"skip-build", "skip-check", "delete", "ticket"}},
		order{path: []string{"finish", "pass", "edit", "ticket"}},
		order{path: []string{"finish", "pass", "owner", "add", "board"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, stale: true, criteria: 1}, []string{"publish", "pass", "new-commit"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, stale: true, criteria: 1}, []string{"publish", "ask", "answer", "pass", "new-commit"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, criteria: 1}, []string{"publish", "outside", "pass"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, criteria: 1}, []string{"publish", "pass", "new-commit", "recheck", "pass"}},
		order{state{turn: "review", report: true, criteria: 1, stale: true}, []string{"skip-build", "pass", "owner", "edit"}},
		order{state{turn: "review", report: true, criteria: 1}, []string{"skip-build", "pass", "owner", "edit", "recheck", "pass"}},
		order{state{turn: "review", report: true, criteria: 0, stale: true}, []string{"skip-build", "pass", "owner", "delete"}},
		order{state{turn: "review", result: "publish", paired: true, report: true, criteria: 0, stale: true}, []string{"publish", "pass", "owner", "delete"}},
		order{state{turn: "tester", paired: true, second: true, question: true, dispute: true, report: true, stale: true}, []string{"publish", "changes", "publish", "changes", "publish", "changes", "delete"}},
	)
	// A claim changes which edits are legal. Replay a prefix on a new ticket
	// to claim work that the next action might cancel, replace or skip.
	seen := map[string]bool{}
	for _, v := range orders {
		seen[strings.Join(v.path, "_")] = true
	}
	selected := len(orders)
	for _, v := range orders {
		for i := range v.path {
			prefix := strings.Join(v.path[:i], "_")
			if !seen[prefix] {
				seen[prefix] = true
				orders = append(orders, order{state{turn: "preview"}, v.path[:i]})
			}
		}
	}
	// Replay Updates at every prefix where a publication is ready for review.
	// Other prefixes cannot admit an Update, including a pending Check.
	for _, o := range slices.Clone(orders) {
		if o.turn != "review" || o.result != "publish" || o.stale && o.criteria != 0 {
			continue
		}
		for _, update := range []string{"updated", "failed-update", "stopped-update", "queued-update", "timeout-update"} {
			after := o.state
			after.stale = after.stale || update == "updated" && after.report && !slices.Contains(o.path, "outside") && !slices.Contains(o.path, "new-commit")
			path := append(slices.Clone(o.path), update)
			orders = append(orders, order{after, path})
			if len(o.path) == 2 && o.report && update != "queued-update" {
				orders = append(orders, order{o.state, append(slices.Clone(path), "edit", "recheck", "pass")})
			}
		}
	}
	project := newOrderProject(t)
	prepared, compared, approvals, checks := 0, 0, 0, 0
	// Probe every position, even where the owner cannot currently admit
	// an Update. A successful no-op has no publication, just like a failure.
	compare := func(t *testing.T, s restjobs.ThreadSnapshot) {
		t.Helper()
		if len(s.Steps) == 0 {
			return
		}
		want := s.ReviewDecision()
		want.LatestID, want.Result = "", nil
		base := restjobs.SummarizeThread(s)
		update := restjobs.Snapshot{ID: "update", Request: restjobs.Request{UpdateOf: "previous"}}
		if result := s.DeliveredResult(); result != nil {
			update.Request.UpdateOf = result.ID
		}
		for _, status := range []restjobs.Status{restjobs.StatusQueued, restjobs.StatusRunning, restjobs.StatusFailed, restjobs.StatusCanceled, restjobs.StatusSucceeded} {
			update.Status = status
			with := s
			with.Jobs = append(slices.Clip(s.Jobs), update)
			got := with.ReviewDecision()
			got.LatestID, got.Result = "", nil
			row := restjobs.SummarizeThread(with)
			if got != want || row.StepTurn != base.StepTurn || row.ActiveStep != base.ActiveStep || row.Queued != base.Queued || row.Stopping != base.Stopping || row.Question != base.Question {
				t.Fatalf("%s Update changed turn or actions: %+v, want %+v", status, got, want)
			}
			compared++
		}
	}
	defer func() {
		t.Logf("%d orders selected, %d extra prefixes and Update paths; %d comparisons, %d jobs prepared (%d Checks), %d approvals", selected, len(orders)-selected, compared, prepared, checks, approvals)
	}()
	for i, v := range orders {
		if i%4 != quarter {
			continue
		}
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
				testChoosableAgents(h, "builder", "tester", "audit")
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
				oneLive := func(snap restjobs.ThreadSnapshot, agent string) {
					t.Helper()
					count := 0
					for _, job := range snap.Jobs {
						if job.Request.UpdateOf == "" && (job.Status == restjobs.StatusQueued || job.Status == restjobs.StatusRunning) {
							count++
							if job.Request.Agent != agent {
								t.Fatalf("live agent %q, want %q", job.Request.Agent, agent)
							}
						}
					}
					if count != 1 {
						t.Fatalf("got %d live jobs, want one for %q", count, agent)
					}
				}
				call(http.MethodPut, "agent", `{"agent":"builder","checker":"tester"}`, name+"-pair")
				oneLive(read(), "builder")
				var published *fakeGitHub
				base := t.TempDir()
				claim := func(key, agent, action string) restjobs.AttemptClaim {
					t.Helper()
					if agent == "" {
						agent = "audit"
					}
					worker := "worker"
					if agent == "tester" && published != nil && slices.Contains(path, "recheck") {
						worker = "other-worker"
					}
					c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, worker, "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true, ContinuePR: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
					must(err)
					if c.Review != nil && published != nil && c.Review.PendingBuild == "" {
						t.Fatal("published Check has no pinned delivery")
					}
					if c.Review != nil && c.Review.PendingBuild != "" {
						must(s.PinCheck(t.Context(), &c, h.checkHead))
						if published == nil || c.Review.Commit != published.head {
							t.Fatalf("wrong check head %s", c.Review.Commit)
						}
					}
					project.prepare(t, base, c, action)
					if c.Review != nil {
						checks++
					}
					prepared++
					return c
				}
				// Exercise the queued start before testing the owner's Stop action.
				stop := func(job restjobs.Snapshot) {
					t.Helper()
					c := claim(job.ID, job.Request.Agent, "stop")
					if c.Job.ID != job.ID {
						t.Fatalf("claimed %s, expected %s", c.Job.ID, job.ID)
					}
					res := keyedRequest(h, http.MethodPost, "/v1/jobs/"+job.ID+"/cancel", "", namedPrincipalToken(owner.ID), "")
					if res.Code != http.StatusAccepted {
						t.Fatalf("owner cannot stop: %d", res.Code)
					}
					must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusCanceled, restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationAgentNotVerdict}}))
				}

				roles := map[string]string{"build": "builder", "check": "tester"}
				for i, action := range path {
					before := read()
					compare(t, before)
					row := h.projectDashboardThread(before, owner.ID)
					if len(row.Steps) == 0 {
						t.Fatalf("before %s: pair ended unexpectedly", action)
					}
					step := row.Steps[len(row.Steps)-1]
					if row.Owner != owner.ID || !restjobs.HoldsThread(owner.ID, before.Thread.Submitter, before.Thread.Owner) {
						t.Fatalf("before %s: lost owner access", action)
					}
					for _, job := range before.Jobs {
						if !job.Status.Terminal() && (!row.CanStop || job.ID != row.ActiveStep || job.Request.Agent != step.Agent || step.Agent != roles[step.Kind] || step.Agent == "") {
							t.Fatalf("before %s: unexpected job or no owner stop", action)
						}
					}
					key := fmt.Sprintf("%s-%d", name, i)
					switch action {
					case "pin", "undo":
						chosen := ""
						if action == "pin" {
							chosen = "tester"
						}
						call(http.MethodPut, "agent", fmt.Sprintf(`{"agent":%q,"start":false,%s}`, chosen, shownAssignment(before)), key)
						if after := read(); len(after.Jobs) != 0 || after.Thread.Agent != chosen {
							t.Fatal("pin or undo started a run or lost the choice")
						}
					case "comment", "mention":
						body := "Read this first"
						if action == "mention" {
							body = "@bob @audit please review"
						}
						call(http.MethodPost, "comments", fmt.Sprintf(`{"body":%q}`, body), key)
					case "assign-build", "assign-check":
						kind, chosen, previous := "build", "audit", step.Builder
						if action == "assign-check" {
							kind, chosen, previous = "check", "builder", step.Checker
						}
						call(http.MethodPut, "agent", fmt.Sprintf(`{"agent":%q,"step":{"job_id":%q,"kind":%q,"previous":%q,"action":"assign"},%s}`, chosen, step.JobID, kind, previous, shownAssignment(before)), "")
						roles[kind] = chosen
						oneLive(read(), roles[step.Kind])
					case "person", "unassign":
						person := ""
						if action == "person" {
							person = "bob"
						}
						call(http.MethodPut, "agent", fmt.Sprintf(`{"agent":"","owner":%q,%s}`, person, shownAssignment(before)), key)
						if person != "" {
							owner.ID = person
							if after := read(); len(after.Jobs) != 0 || after.Thread.Owner != person {
								t.Fatal("person assignment started a job or lost ownership")
							}
						}
					case "start-later", "start":
						call(http.MethodPut, "working", fmt.Sprintf(`{"working":%t}`, action == "start"), "")
					case "reopen":
						closed, err := s.FinishKeptThreadAs(id, owner.ID, false, step.JobID, step.JobID)
						must(err)
						if closed.Thread.CompletedAt == nil {
							t.Fatal("not closed")
						}
						_, err = s.ReopenKeptThreadAs(id, owner.ID, false, step.JobID)
						must(err)
					case "metadata":
						presence := httptest.NewRecorder()
						req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"client_id":"test","state":"typing"}`))
						req.Header.Set("Content-Type", "application/json")
						h.setThreadPresence(presence, req, id, owner)
						if presence.Code != http.StatusNoContent {
							t.Fatalf("presence: %d", presence.Code)
						}
						_, err := s.SetThreadPriorityAs(id, owner.ID, false, "high")
						must(err)
						_, err = s.SetThreadLabelsAs(id, owner.ID, false, []string{"draft"})
						must(err)
						_, err = s.AssignThreadDatesAs(id, owner.ID, false, "2030-01-01", nil)
						must(err)
						goal, err := s.CreateGoal(owner.ID, restjobs.GoalInput{Repository: "widget", Name: "Ship"})
						must(err)
						must(s.SetThreadGoal(owner.ID, id, goal.ID, "widget", false))
						_, err = s.AddThreadAssetAs(id, owner.ID, false, restjobs.ThreadAsset{Number: 12, AddedByKind: "person"})
						must(err)
						must(s.RemoveThreadAssetAs(id, owner.ID, false, 12))
						other, _, err := s.CreateTicketAs(key, owner.ID, restjobs.Ticket{Repository: "widget", Task: "Before"})
						must(err)
						must(s.SetBlockerAs(id, other.Thread.ID, owner.ID, false, true))
						must(s.SetBlockerAs(id, other.Thread.ID, owner.ID, false, false))
					case "board", "ticket", "handover", "automatic":
						chosen, requested := "audit", "audit"
						if action == "automatic" {
							chosen, requested = restjobs.AgentAutomatic, ""
						}
						// Both pickers send the assignment the person saw, not a step edit.
						if action == "handover" {
							source, _, err := s.CreateTicketAs(key, owner.ID, restjobs.Ticket{Repository: "widget", Task: "Delegate", Sessions: true})
							must(err)
							_, err = s.AssignThreadAgentAs(source.Thread.ID, key+"-start", owner.ID, false, "builder", true)
							must(err)
							source, err = s.GetThread(source.Thread.ID)
							must(err)
							oneLive(source, "builder")
							c := claim(key, "builder", action)
							files, err := s.BeginHandIn(c.Attempt, 1)
							must(err)
							plan := restjobs.HandInPlan{Results: files.Results, AddList: func(*restjobs.VerificationEvidence, []string) {}, Assignments: []restjobs.HandInAssignment{{ThreadID: id, SourceThreadID: source.Thread.ID, Repository: "widget", Actor: owner.ID, Agent: "audit", Name: "Audit"}}}
							must(s.FinishHandInAttempt(c.Attempt, restjobs.VerificationEvidence{Reply: "Sent"}, nil, plan))
						} else {
							call(http.MethodPut, "agent", fmt.Sprintf(`{"agent":%q,%s}`, chosen, shownAssignment(before)), key)
						}
						after := read()
						oneLive(after, requested)
						want := len(before.Jobs) + 1
						if row.ActiveStep != "" {
							want--
						}
						if want < 1 || len(after.Jobs) != want || len(after.Steps) != 0 || after.Thread.Agent != chosen || after.Jobs[want-1].Request.Agent != requested || after.Jobs[want-1].Status != restjobs.StatusQueued {
							t.Fatalf("assignment did not start ordinary work with %s", chosen)
						}
						stop(after.Jobs[want-1])
						return
					case "edit", "add", "delete", "mark", "move":
						lines, err := s.ThreadCriteria(t.Context(), id)
						must(err)
						text := key
						change := restjobs.CriterionChange{Text: &text}
						if action != "add" {
							line := lines[len(lines)-1]
							change.ID, change.Revision = line.ID, line.Revision
							if action == "move" {
								change.Text, change.Above = nil, lines[0].ID
							} else if action == "delete" {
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
					case "updated", "failed-update", "stopped-update", "queued-update", "timeout-update":
						prior := before.ReviewDecision()
						_, _, _, err := s.AdmitThreadJobAs(id, key, owner.ID, restjobs.Request{Repository: "widget", Task: "Update", UpdateOf: prior.JobID})
						must(err)
						if action != "queued-update" {
							c := claim(key, "builder", action)
							switch action {
							case "updated":
								out := *prior.Result.Provider
								out.Commit = project.outside
								_, err = s.BindRemotePublicationPolicy(c.Attempt, restjobs.RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
								must(err)
								must(s.RecordRemotePublicationCommit(c.Attempt, out.Commit))
								must(s.FinishRemotePublicationAttempt(c.Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Updated"}, restjobs.RemotePublicationResult{Outcome: &out}))
								published.head = out.Commit
							case "stopped-update":
								_, err = s.Cancel(c.Job.ID)
								must(err)
								must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusCanceled, restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationAgentNotVerdict}}))
							default:
								failure := restjobs.FailureReviewMoved
								if action == "timeout-update" {
									failure = restjobs.FailureTimeout
								}
								must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: failure}))
							}
						}
						after := read()
						if after.StepTurn() != before.StepTurn() || len(after.Steps) != len(before.Steps) || after.Steps[len(after.Steps)-1].JobID != step.JobID {
							t.Fatal("Update changed the step or turn")
						}
					case "outside":
						published.head = project.outside
					case "new-commit":
						published.head = project.outside
						h.projectThreadJobs(t.Context(), before, alice)
						if !h.projectDashboardThread(before, alice.ID).Review.Restart {
							t.Fatal("no Check again on changed commit")
						}
					case "restart", "answer", "recheck":
						call(http.MethodPost, "jobs", `{"repository":"widget","task":"Continue"}`, key)
						oneLive(read(), step.Agent)
					case "finish", "fail", "instruct", "ask", "folder", "publish", "pass", "changes":
						c := claim(key, step.Agent, action)
						oneLive(read(), step.Agent)
						e := restjobs.VerificationEvidence{Reply: "Built"}
						switch action {
						case "instruct":
							call(http.MethodPost, "comments", fmt.Sprintf(`{"body":"Do this instead","steer_job_id":%q,"stop":true}`, step.JobID), key)
							must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusCanceled, restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationAgentNotVerdict}}))
							after := read()
							oneLive(after, step.Agent)
							if len(after.Jobs) != len(before.Jobs)+1 || after.Jobs[len(before.Jobs)].Request.Task != "Do this instead" || len(after.Steps) == 0 || after.Steps[len(after.Steps)-1].Kind != step.Kind {
								t.Fatal("instruction did not repeat the same step with the new task")
							}
							continue
						case "fail":
							must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusFailed, e))
							continue
						case "ask":
							e.AwaitingAnswer = &restjobs.AwaitingAnswer{Question: "Which title?"}
						case "folder":
							e = changed("title")
						case "publish":
							out := githubOutcome(project.published)
							if step.Round > 1 {
								out.Commit = project.corrections[step.Round-2]
							}
							policy, err := s.BindRemotePublicationPolicy(c.Attempt, restjobs.RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
							must(err)
							out.Branch = policy.TargetBranch(c.Attempt.JobID)
							must(s.RecordRemotePublicationCommit(c.Attempt, out.Commit))
							must(s.FinishRemotePublicationAttempt(c.Attempt, restjobs.StatusSucceeded, e, restjobs.RemotePublicationResult{Outcome: &out}))
							published = &fakeGitHub{head: out.Commit, branch: out.Branch, base: "main", checks: "success"}
							github := httptest.NewServer(published)
							defer github.Close()
							h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(github.URL, mergeToken, github.Client(), nil)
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
						if action != "publish" {
							must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusSucceeded, e))
							if action == "pass" && published != nil {
								h.pollGitHubChecks(t.Context())
							}
						}
						if (action == "publish" || action == "folder" || action == "finish" && step.Round == 1) && roles["check"] != "" && step.Checker != restjobs.SkipStep && step.Checker != restjobs.OwnerStep {
							oneLive(read(), roles["check"])
						}
						if action == "changes" && step.Round == 1 && step.Builder != restjobs.SkipStep {
							oneLive(read(), roles["build"])
						}
					default:
						edit, kind, _ := strings.Cut(action, "-")
						delete(roles, kind)
						previous := step.Checker
						if kind == "build" {
							previous = step.Builder
						}
						call(http.MethodPut, "agent", fmt.Sprintf(`{"agent":"","step":{"job_id":%q,"kind":%q,"previous":%q,"action":%q},"shown":{"agent":%q,"owner":%q,"step":%q,"revision":%d}}`, step.JobID, kind, previous, edit, row.AssignedAgent, before.Thread.Owner, row.ActiveStep, row.OwnerRevision), "")
						if row.ActiveStep != "" && kind != step.Kind {
							oneLive(read(), step.Agent)
						} else if action == "skip-build" && roles["check"] != "" && step.Checker != restjobs.SkipStep && step.Checker != restjobs.OwnerStep {
							oneLive(read(), roles["check"])
						}
					}
				}
				snap := read()
				compare(t, snap)
				if v.turn == "preview" {
					for _, job := range snap.Jobs {
						if job.Status == restjobs.StatusQueued {
							stop(job)
						}
					}
					return
				}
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
					if job.Request.UpdateOf == "" && !job.Status.Terminal() && (!queued || job.ID != row.ActiveStep || job.Request.Agent != v.turn) {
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
					if merge.Code >= 500 || (merge.Code/100 == 2) != (offer != "") {
						t.Fatalf("offer %q: merge %d %s", offer, merge.Code, merge.Body)
					}

					if offer != "" {
						approvals++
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
					oneLive(after, "tester")
					last := after.Steps[len(after.Steps)-1]
					if len(after.Jobs) != len(snap.Jobs)+1 || last.JobID != after.Jobs[len(snap.Jobs)].ID || last.Agent != "tester" || last.Kind != "check" || last.State != restjobs.StatusQueued {
						t.Fatalf("did not queue a fresh check: %+v", last)
					}
					stop(after.Jobs[len(after.Jobs)-1])
					return
				}
				if back || offer == "" {
					body := `{"agent":"builder","checker":"tester"}`
					if len(snap.Steps) > 0 {
						if report := snap.Steps[len(snap.Steps)-1].Report; report != nil && report.Answer == "good" {
							body = `{"agent":"builder","checker":"tester","feedback":"Fix the title"}`
						}
					}
					res := keyedRequest(h, http.MethodPut, "/v1/threads/"+id+"/agent", body, namedPrincipalToken(owner.ID), name+"-send")
					if res.Code >= 500 || (res.Code/100 == 2) != wantBack {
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
						oneLive(after, agent)
						if len(after.Jobs) != len(snap.Jobs)+1 || after.Jobs[len(snap.Jobs)].Request.Agent != agent {
							t.Fatal("send back did not start Build")
						}
						if slices.Contains(path, "queued-update") {
							_, err := s.Cancel(snap.Jobs[len(snap.Jobs)-1].ID)
							must(err)
						}
						stop(after.Jobs[len(after.Jobs)-1])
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
						stop(snap.Jobs[len(snap.Jobs)-1])
					} else if v.question || retry {
						call(http.MethodPost, "jobs", `{"repository":"widget","task":"Continue"}`, name+"-continue")
						after := read()
						oneLive(after, v.turn)
						if len(after.Jobs) != len(snap.Jobs)+1 || v.criteria == 0 && len(after.Steps) > 0 && after.Steps[len(after.Steps)-1].Kind == "check" {
							t.Fatal("owner could not continue")
						}
						stop(after.Jobs[len(after.Jobs)-1])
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
