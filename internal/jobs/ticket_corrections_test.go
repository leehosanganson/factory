package restjobs

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestStuckQuestion(t *testing.T) {
	var s ThreadSnapshot
	for i := 1; i <= 5; i++ {
		id := fmt.Sprint(i)
		s.Steps = append(s.Steps, TicketStep{Kind: "build", Round: i + 1, JobID: id})
		s.Jobs = append(s.Jobs, Snapshot{ID: id, Status: StatusSucceeded, Verification: &VerificationEvidence{Reply: strings.Repeat("語", 1000)}})
	}
	failed := false
	report := &CheckReport{Results: []CriterionProof{{Passed: &failed, Proof: strings.Repeat("x", 2048)}}}
	github := &GitHubChecks{Failed: []GitHubFailure{{Required: true, Name: "CI\x07" + strings.Repeat("語", 1024)}}}
	for _, q := range []string{s.stuck(report, nil).Question, s.stuck(report, github).Question} {
		lines := strings.Split(q, "\u2028")
		if !ValidAwaitingAnswer(&AwaitingAnswer{Question: q}) || len(lines) != 8 || lines[0] != "Five corrections did not finish it." || lines[7] != "What should the builder try next?" {
			t.Errorf("invalid question: %q", q)
			continue
		}
		for _, line := range lines[:7] {
			if !strings.HasSuffix(line, ".") {
				t.Errorf("missing punctuation: %q", line)
			}
		}
	}
}

func TestStuckQuestionOmitsFailedBuild(t *testing.T) {
	s := ThreadSnapshot{
		Steps: []TicketStep{{Kind: "build", JobID: "failed", Round: 2}, {Kind: "build", JobID: "done", Round: 3}},
		Jobs: []Snapshot{
			{ID: "failed", Status: StatusFailed, Verification: &VerificationEvidence{Reply: "private"}},
			{ID: "done", Status: StatusSucceeded, Verification: &VerificationEvidence{Reply: "public"}},
		},
	}
	if q := s.stuck(nil, nil).Question; strings.Contains(q, "private") || !strings.Contains(q, "public") {
		t.Fatal("wrong build replies in question")
	}
}

func TestPostgresCorrectionProgress(t *testing.T) {
	for _, test := range []struct {
		name string
		// One letter per unmet criterion, in order of completed checks.
		failures []string
		plans    string
	}{
		{"improving to limit", []string{"abcdef", "abcde", "abcd", "abc", "ab", "a"}, ""},
		{"access", []string{"a", "a", ""}, "2"},
		{"spending", []string{"abcdef", "abcde", "abcd", "abc", "ab", ""}, ""},
		{"held", []string{"a", "a"}, ""},
		{"checker question", []string{"a", "a"}, ""},
		{"swapped", []string{"a", "b", "a"}, "2"},
		{"best not last", []string{"a", "abc", "ab"}, "2"},
		{"recovered", []string{"abc", "abc", "ab", "a", ""}, "2"},
		{"edited", []string{"a", "a", "abc", "ab", "a", "a"}, "2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := postgresTicketStore(t)
			ctx := t.Context()
			ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Document", Repository: "widget", Sessions: true, Criteria: []string{"a", "b", "c", "d", "e", "f"}})
			must(t, err)
			id := ticket.Thread.ID
			_, err = s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
			must(t, err)
			claim := func(i int, agent string) AttemptClaim {
				t.Helper()
				c, err := s.ClaimRemoteAttemptWithFolders(ctx, fmt.Sprintf("%s-%d", agent, i), "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
				must(t, err)
				return c
			}
			for i, failures := range test.failures {
				b := claim(i, "builder")
				for _, phrase := range []string{"reversible", "name them", "Stop and ask", "missing access", "spending", "irreversible", "change to what was requested"} {
					if !strings.Contains(b.StepPrompt, phrase) {
						t.Fatalf("missing %s", phrase)
					}
				}
				if strings.Contains(b.StepPrompt, "new plan") != strings.Contains(test.plans, fmt.Sprint(i)) {
					t.Fatalf("wrong plan at correction %d", i)
				}
				if (test.name == "access" || test.name == "spending") && failures == "" {
					question := "Can you approve " + test.name + "?"
					must(t, s.FinishRemoteAttempt(b.Attempt, StatusSucceeded, VerificationEvidence{AwaitingAnswer: &AwaitingAnswer{Question: question}}))
					snap, err := s.GetThread(id)
					must(t, err)
					if d := snap.ReviewDecision(); d.TakeOver || d.Paired || !snap.Jobs[len(snap.Jobs)-1].AwaitingAnswer() {
						t.Fatal("agent question became a stuck decision")
					}
					return
				}
				if test.name == "edited" && i == 2 {
					lines, err := s.ThreadCriteria(ctx, id)
					must(t, err)
					text := "different"
					_, err = s.ChangeCriterionAs(id, "alice", false, CriterionChange{ID: lines[0].ID, Revision: lines[0].Revision, Text: &text})
					must(t, err)
				}
				built := VerificationEvidence{Reply: fmt.Sprintf("Tried %d %s", i, strings.Repeat("語", 100)), Changes: []ChangedFile{{Path: "note.md", Added: 1}}}
				onlyReport := test.name == "best not last" && i == 2
				if onlyReport {
					built.Reply, built.Report = "", &AgentReport{State: ReportFinished, Result: "The table works."}
				}
				must(t, s.FinishRemoteAttempt(b.Attempt, StatusSucceeded, built))
				c := claim(i, "tester")
				if strings.Contains(c.StepPrompt, `builder: "The table works."`) != onlyReport {
					t.Fatalf("what the builder said: %s", c.StepPrompt)
				}
				lines, err := s.ThreadCriteria(ctx, id)
				must(t, err)
				var results []string
				for j, line := range lines {
					results = append(results, fmt.Sprintf(`{"id":%q,"passed":%t,"proof":"Read line %d"}`, line.ID, !strings.ContainsRune(failures, rune('a'+j)), j))
				}
				answer := "needs_changes"
				if failures == "" {
					answer = "good"
				}
				e := VerificationEvidence{Reply: fmt.Sprintf(`{"answer":%q,"results":[%s]}`, answer, strings.Join(results, ","))}
				if i == 1 && test.name == "held" {
					goal, err := s.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Deliver"})
					must(t, err)
					must(t, s.SetThreadGoal("alice", id, goal.ID, "widget", false))
					closed := true
					_, err = s.UpdateGoal(goal.ID, "alice", false, GoalUpdate{Closed: &closed})
					must(t, err)
				}
				if i == 1 && test.name == "checker question" {
					e = VerificationEvidence{AwaitingAnswer: &AwaitingAnswer{Question: "What should the builder try next?"}}
				}
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, e))
			}
			snap, err := s.GetThread(id)
			must(t, err)
			if len(snap.Jobs) != 2*len(test.failures) || snap.Thread.CompletedAt != nil {
				t.Fatal("unexpected continuation or approval")
			}
			last := snap.Jobs[len(snap.Jobs)-1]
			if test.name == "held" || test.name == "checker question" {
				if !last.AwaitingAnswer() || snap.ReviewDecision().TakeOver {
					t.Fatal("ordinary question treated as a stalled correction")
				}
				if test.name == "held" {
					factoryAsked(t, snap, "The goal is closed.")
				}
				if test.name == "checker question" {
					after, job, _, err := s.AdmitThreadJobAs(id, "answer", "alice", ticketRequest("widget", "Check the note", "builder"))
					must(t, err)
					if step := after.Steps[4]; step.Kind != "check" || step.Round != 2 || job.Request.Agent != "tester" {
						t.Fatal("answer did not resume checker")
					}
				}
			} else if test.name == "recovered" {
				if last.AwaitingAnswer() || snap.ReviewDecision().JobID == "" {
					t.Fatal("not ready for approval")
				}
			} else if !last.AwaitingAnswer() || !ValidAwaitingAnswer(last.Verification.AwaitingAnswer) || !strings.Contains(last.Verification.AwaitingAnswer.Question, "Tried 1") || !strings.Contains(last.Verification.AwaitingAnswer.Question, "Read line") || !snap.ReviewDecision().TakeOver {
				t.Fatal("missing explanation or decision")
			} else if asked := last.Verification.AwaitingAnswer.Factory; asked == nil || !strings.Contains(asked.Happened, "Met ") || strings.Contains(asked.Happened, "Read line") || strings.Contains(asked.Happened, "Tried") {
				t.Fatalf("an agent's words as what happened: %+v", asked)
			} else if test.name == "swapped" {
				entry, err := s.AddComment(ctx, Comment{ThreadID: id, Author: "alice", Key: "answer", Body: "Try a table", Agent: "tester", CanStart: true})
				must(t, err)
				b := claim(3, "builder")
				if b.Job.ID != entry.JobID || b.Job.Request.Task != "Try a table" || !strings.Contains(b.StepPrompt, "Read line") {
					t.Fatal("comment did not send findings back")
				}
			}
		})
	}
}

func TestPostgresCorrectionIntervention(t *testing.T) {
	for _, action := range []string{"comment", "stop", "take", "send back", "legacy"} {
		for _, running := range []bool{false, true} {
			if action == "legacy" && !running {
				continue
			}
			t.Run(fmt.Sprintf("%s/running=%t", action, running), func(t *testing.T) {
				s := postgresTicketStore(t)
				ctx := t.Context()
				ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
				must(t, err)
				id := ticket.Thread.ID
				_, err = s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
				must(t, err)
				claim := func(key, agent string) AttemptClaim {
					c, err := s.ClaimRemoteAttemptWithFolders(ctx, key, "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
					must(t, err)
					return c
				}
				lines, err := s.ThreadCriteria(ctx, id)
				must(t, err)
				must(t, s.FinishRemoteAttempt(claim("first", "builder").Attempt, StatusSucceeded, VerificationEvidence{Reply: "Built"}))
				must(t, s.FinishRemoteAttempt(claim("check", "tester").Attempt, StatusSucceeded, VerificationEvidence{Reply: rejection(lines[0].ID)}))
				var c AttemptClaim
				if running {
					c = claim("fix", "builder")
				}
				current, err := s.GetThread(id)
				must(t, err)
				job := current.Jobs[2].ID
				switch action {
				case "comment":
					entry, err := s.AddComment(ctx, Comment{ThreadID: id, Author: "alice", Key: "note", Body: "Include a title"})
					must(t, err)
					if entry.JobID != "" {
						t.Fatal("comment started duplicate work")
					}
				case "stop":
					_, err = s.Cancel(job)
					must(t, err)
					if running {
						must(t, s.FinishRemoteAttempt(c.Attempt, StatusCanceled, VerificationEvidence{}))
					}
				case "send back":
					_, err = s.StartTicketSteps(id, "again", "alice", false, "builder", "tester")
					if !errors.Is(err, ErrInvalidTransition) {
						t.Fatalf("unsafe restart: %v", err)
					}
				case "take":
					shown := &ShownAssignment{Agent: "builder", Step: job, Owner: current.Thread.Owner, Revision: current.Thread.OwnerRevision()}
					_, err = s.ChangeTicketStep(ctx, id, "alice", false, job, "build", "builder", OwnerStep, shown)
					if running && !errors.Is(err, ErrInvalidTransition) || !running && err != nil {
						t.Fatal(err)
					}
				case "legacy":
					must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Tried", Changes: []ChangedFile{{Path: "file", Added: 1}}}))
					must(t, s.FinishRemoteAttempt(claim("old", "tester").Attempt, StatusSucceeded, VerificationEvidence{Reply: "Needs help", AwaitingAnswer: &AwaitingAnswer{Question: "Two checks asked for changes. What should we do next?"}}))
					_, err = s.db.Exec(`ALTER TABLE factory_ticket_steps DROP COLUMN new_plan, DROP COLUMN stuck;
 DROP TABLE factory_worker_codes, factory_worker_keys, factory_shared_workers, factory_worker_join_tries, factory_ticket_task_runs;
 ALTER TABLE factory_ticket_tasks DROP COLUMN assignee_kind, DROP COLUMN agent, DROP COLUMN notified;
 ALTER TABLE factory_threads DROP COLUMN tasks_started_by, DROP COLUMN tasks_stopped, DROP COLUMN tasks_wait, DROP COLUMN agent_tasks_added;
 ALTER TABLE factory_notebook_homes DROP COLUMN import_undoable;
 DELETE FROM factory_rest_schema_migrations WHERE name LIKE '%worker_keys.sql' OR name LIKE '%ticket_corrections.sql' OR name LIKE '%task_runs.sql' OR name LIKE '%task_answers.sql' OR name LIKE '%agent_tasks_added.sql' OR name LIKE '%notebook_import.sql'`)
					must(t, err)
					must(t, s.migrate(ctx))
				}
				after, err := s.GetThread(id)
				must(t, err)
				if action == "legacy" {
					if len(after.Jobs) != 4 || !after.Jobs[3].AwaitingAnswer() {
						t.Fatal("upgrade restarted work")
					}
					return
				}
				if action == "take" && !running {
					if after.StepTurn() != PersonTurn {
						t.Fatal("lost takeover")
					}
					return
				}
				if len(after.Jobs) != 3 || action == "stop" && after.Jobs[2].Status != StatusCanceled {
					t.Fatal("unexpected correction")
				}
			})
		}
	}
}
