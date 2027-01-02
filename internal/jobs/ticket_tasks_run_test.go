package restjobs

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func taskRunBook(t *testing.T) (*PostgresStore, *taskBook) {
	s := postgresTicketStore(t)
	s.db.SetMaxOpenConns(4)
	thread, _, err := s.CreateTicketAs("start", "alice", Ticket{Task: "whole ticket", Repository: "widget", Owner: "bob", Sessions: true})
	must(t, err)
	return s, &taskBook{t: t, store: s, id: thread.Thread.ID}
}
func (b *taskBook) agentTask(text, agent string, waits *[]string) {
	b.t.Helper()
	b.try("alice", TaskChange{Do: TaskAdd, Text: &text, TaskAgent: &agent, WaitsFor: waits}, nil)
}
func (b *taskBook) claim(worker, agent, key string) AttemptClaim {
	b.t.Helper()
	c, err := b.store.(*PostgresStore).ClaimRemoteAttemptWithFolders(b.t.Context(), key, worker, "boot", []string{"widget"}, FolderEligibility{TicketTasks: true}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
	must(b.t, err)
	return c
}
func TestPostgresHandInTaskOrder(t *testing.T) {
	for _, name := range []string{"next", "middle", "stopped", "complete", "expired"} {
		t.Run(name, func(t *testing.T) {
			s, b := taskRunBook(t)
			b.agentTask("plan", "builder", nil)
			if name == "middle" {
				b.agentTask("existing", "tester", nil)
			}
			b.try("alice", TaskChange{Do: TaskStart}, nil)
			c := b.claim("worker", "builder", "one")
			if name == "expired" {
				s.expireLeaseForTest(c.Job.ID)
				if _, err := s.BeginHandIn(c.Attempt, 1); err == nil {
					t.Fatal("accepted stale hand-in")
				}
				b.want("plan ready")
				return
			}
			state, err := s.BeginHandIn(c.Attempt, 1)
			must(t, err)
			// Model the ticket state at finish, without canceling the run under test.
			switch name {
			case "stopped":
				_, err = s.db.Exec("UPDATE factory_threads SET tasks_stopped=true WHERE id=$1", b.id)
			case "complete":
				_, err = s.db.Exec("UPDATE factory_threads SET completed_at=clock_timestamp() WHERE id=$1", b.id)
			}
			must(t, err)
			plan := HandInPlan{Results: state.Results, Tasks: &HandInTaskFile{ThreadID: b.id, Actor: "alice", Agent: "builder", Lines: []HandInTask{{Text: "new", Title: "new", Agent: "writer"}}}, AddList: func(e *VerificationEvidence, results []string) { e.Reply = results[0] }}
			must(t, s.FinishHandInAttempt(c.Attempt, VerificationEvidence{}, nil, plan))
			snap, err := s.GetThread(b.id)
			must(t, err)
			switch name {
			case "next":
				if len(snap.Jobs) != 2 || snap.Jobs[1].Request.Agent != "writer" {
					t.Fatal("next task did not start")
				}
			case "middle":
				if len(snap.Jobs) != 2 || snap.Jobs[1].Request.Agent != "tester" || len(b.task("new").WaitsFor) != 2 {
					t.Fatal("jumped the queue")
				}
			case "stopped":
				if len(snap.Jobs) != 1 || len(b.list()) != 2 {
					t.Fatal("resumed stopped list")
				}
			case "complete":
				if len(snap.Jobs) != 1 || len(b.list()) != 1 || !strings.Contains(snap.Jobs[0].Verification.Reply, "complete") {
					t.Fatal("added to completed ticket")
				}
			}
		})
	}
}

func TestPostgresTaskRunOrder(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("second", "tester", b.ids())
	start := TaskChange{Do: "start", Key: "begin"}
	b.try("alice", start, nil)
	if !b.try("alice", start, nil).Replayed {
		t.Fatal("start ran twice")
	}
	snap, err := s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) != 1 {
		t.Fatalf("started %d jobs", len(snap.Jobs))
	}
	c := b.claim("worker", "builder", "one")
	if !strings.Contains(c.Job.Request.Task, "whole ticket") || !strings.Contains(c.Job.Request.Task, "first") {
		t.Fatal(c.Job.Request.Task)
	}
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Built it"}))
	c = b.claim("worker", "tester", "two")
	if !strings.Contains(c.Job.Request.Task, "Built it") || !strings.Contains(c.Job.Request.Task, "second") {
		t.Fatal(c.Job.Request.Task)
	}
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Checked it"}))
	b.want("first done", "second done")
	if b.task("second").Result != "Checked it" {
		t.Fatal("lost reply")
	}
}
func TestPostgresTaskMoveKeepsStartedWaits(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("running", "builder", nil)
	b.add("mine", nil)
	b.agentTask("later", "builder", nil)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	b.do(TaskEdit, "later", TaskChange{Above: b.task("running").ID}, nil)
	b.wantWaits("later:", "running:", "mine: later running")
	// A failed run counts as started too.
	c := b.claim("worker", "builder", "one")
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusFailed, VerificationEvidence{}))
	b.do(TaskEdit, "running", TaskChange{Below: b.task("mine").ID}, nil)
	b.wantWaits("later:", "mine: later", "running:")
}

// The discussion shows nothing of a run's instructions, so a link in them is no mention in it.
func TestPostgresTaskInstructionsLinkNothing(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("read [x](#asset/A-42)", "builder", nil)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	rows, _, err := s.ThreadLinks(t.Context(), ThreadLinkQuery{Reader: "alice", Folders: []string{"widget"}, Open: OpenProjects{All: true}, Limit: 500, Target: 42})
	must(t, err)
	if len(rows) != 0 {
		t.Fatalf("mentioned through instructions: %+v", rows)
	}
}

func TestPostgresTaskMoveTellsAgain(t *testing.T) {
	s, b := taskRunBook(t)
	b.add("first", b.ids())
	b.agentTask("search", "builder", b.ids("first"))
	b.try("alice", TaskChange{Do: TaskAdd, Text: ptr("choose"), Person: ptr("carol")}, nil)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	told := func() (n int) {
		t.Helper()
		must(t, s.db.QueryRow(`SELECT COUNT(*) FROM factory_thread_notifications WHERE thread_id=$1 AND owner='carol'`, b.id).Scan(&n))
		return n
	}
	b.do(TaskEdit, "choose", TaskChange{Above: b.task("first").ID}, nil)
	if n := told(); n != 1 {
		t.Fatalf("told %d times when ready", n)
	}
	b.do(TaskEdit, "choose", TaskChange{Below: b.task("first").ID}, nil)
	if n := told(); n != 1 {
		t.Fatalf("told %d times while waiting", n)
	}
	b.do(TaskComplete, "first", TaskChange{}, nil)
	if n := told(); n != 2 {
		t.Fatalf("told %d times when ready again", n)
	}
}

// A skipped task passes on what it waited for, so a task moved below it waits for that as well.
func TestPostgresTaskMoveTellsAgainPastSkipped(t *testing.T) {
	s, b := taskRunBook(t)
	b.try("alice", TaskChange{Do: TaskAdd, Text: ptr("choose"), Person: ptr("carol")}, nil)
	b.add("skipped", b.ids())
	b.add("first", b.ids())
	b.agentTask("search", "builder", b.ids("first"))
	b.do(TaskEdit, "skipped", TaskChange{WaitsFor: b.ids("first")}, nil)
	b.do(TaskSkip, "skipped", TaskChange{}, nil)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	b.do(TaskEdit, "choose", TaskChange{Below: b.task("skipped").ID}, nil)
	b.do(TaskComplete, "first", TaskChange{}, nil)
	var n int
	must(t, s.db.QueryRow(`SELECT COUNT(*) FROM factory_thread_notifications WHERE thread_id=$1 AND owner='carol'`, b.id).Scan(&n))
	if n != 2 {
		t.Fatalf("told %d times", n)
	}
}

func TestPostgresTaskRunConcurrent(t *testing.T) {
	s, b := taskRunBook(t)
	b.add("a", nil)
	b.add("b", b.ids())
	b.agentTask("both", "builder", nil)
	b.try("alice", TaskChange{Do: "start"}, nil)
	finish := func(task TicketTask) func() error {
		return func() error {
			change := TaskChange{Do: TaskComplete, ID: task.ID, Revision: task.Revision, Key: task.ID}
			_, err := s.ChangeTicketTaskAs(b.id, "alice", false, change)
			if err != nil {
				return err
			}
			list, err := s.ChangeTicketTaskAs(b.id, "alice", false, change)
			if !list.Replayed {
				return ErrTaskConflict
			}
			return err
		}
	}
	x, y := raceBlockers(finish(b.task("a")), finish(b.task("b")))
	must(t, x)
	must(t, y)
	snap, err := s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) != 1 {
		t.Fatalf("queued %d jobs", len(snap.Jobs))
	}
}

func TestPostgresTaskRunRetry(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("dependent", "builder", nil)
	b.agentTask("independent", "builder", b.ids())
	b.try("alice", TaskChange{Do: "start"}, nil)
	c := b.claim("worker", "builder", "one")
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusFailed, VerificationEvidence{}))
	c = b.claim("worker", "builder", "two")
	if !strings.Contains(c.Job.Request.Task, "independent") {
		t.Fatal(c.Job.Request.Task)
	}
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "done"}))
	b.want("first ready", "dependent waiting: first", "independent done")
	retry := TaskChange{Do: "retry", ID: b.task("first").ID, Revision: 1, Key: "repeat"}
	b.try("alice", retry, nil)
	if !b.try("alice", retry, nil).Replayed {
		t.Fatal("retry repeated")
	}
	c = b.claim("worker", "builder", "three")
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "fixed"}))
	c = b.claim("worker", "builder", "four")
	b.do(TaskReopen, "first", TaskChange{}, nil)
	if b.task("first").Result != "fixed" {
		t.Fatal("lost result")
	}
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusCanceled, VerificationEvidence{}))
	b.want("first ready", "dependent waiting: first", "independent done")
}
func TestPostgresTaskRunFinishSteer(t *testing.T) {
	s, b := taskRunBook(t)
	for i := range 12 {
		b.agentTask(strconv.Itoa(i), "builder", nil)
	}
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	wait := func(n int) {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var count int
			must(t, s.db.QueryRow(`SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND NOT granted AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`).Scan(&count))
			if count >= n {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("missing admission waiter")
	}
	for i := range 12 {
		key := strconv.Itoa(i)
		c := b.claim("worker", "builder", key)
		// Queue finish first. A steer holding the job while it waits for
		// admission will deadlock when the gate opens.
		gate, err := s.db.Begin()
		must(t, err)
		defer gate.Rollback()
		_, err = gate.Exec(`SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1)
		must(t, err)
		finish, steer := make(chan error, 1), make(chan error, 1)
		go func() { finish <- s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "ok"}) }()
		wait(1)
		go func() {
			_, err := s.AddComment(t.Context(), Comment{Author: "alice", ThreadID: b.id, Key: key, Body: "note", SteerJobID: c.Job.ID})
			steer <- err
		}()
		wait(2)
		must(t, gate.Commit())
		a, z := <-finish, <-steer
		if a != nil || z != ErrInvalidTransition {
			t.Fatalf("finish: %v, steer: %v", a, z)
		}
	}
}

func TestPostgresTaskRunStop(t *testing.T) {
	for _, order := range []string{"before", "after"} {
		t.Run(order, func(t *testing.T) {
			s, b := taskRunBook(t)
			b.agentTask("first", "builder", nil)
			b.agentTask("next", "builder", nil)
			b.try("alice", TaskChange{Do: "start"}, nil)
			c := b.claim("worker", "builder", "one")
			if order == "after" {
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "ok"}))
			}
			b.try("alice", TaskChange{Do: "stop"}, nil)
			if order == "before" {
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusCanceled, VerificationEvidence{}))
			}
			snap, err := s.GetThread(b.id)
			must(t, err)
			if snap.Jobs[len(snap.Jobs)-1].Status != StatusCanceled {
				t.Fatal("still active")
			}
			b.try("alice", TaskChange{Do: "start"}, nil)
			b.claim("worker", "builder", "again")
		})
	}
}

// A task whose agent said everything in its report still has a result, which the next task hears.
func TestPostgresTaskRunReportResult(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("next", "builder", b.ids())
	b.try("alice", TaskChange{Do: "start"}, nil)
	c := b.claim("worker", "builder", "one")
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Report: &AgentReport{State: ReportPartial, Result: "The form works.", Left: "The address."}}))
	if got := b.task("first").Result; got != "The form works.\n\nThe address." {
		t.Errorf("result = %q", got)
	}
	if d := b.claim("worker", "builder", "two"); !strings.Contains(d.Job.Request.Task, "Completed: first\nResult: The form works.\n\nThe address.") {
		t.Errorf("the next task hears %q", d.Job.Request.Task)
	}
}

func TestPostgresTaskRunQuestion(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("next", "builder", b.ids())
	b.try("alice", TaskChange{Do: "start"}, nil)
	c := b.claim("worker", "builder", "one")
	e := VerificationEvidence{Reply: "Stuck", Report: &AgentReport{State: ReportNeedsYou, Blocker: "No name.", Tried: "Searched.", Need: "What?"}}
	e.SettleReport(StatusSucceeded)
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, e))
	d := b.claim("worker", "builder", "two")
	if !strings.Contains(d.Job.Request.Task, "Your task: next") || len(b.task("next").WaitsFor) != 0 {
		t.Fatal("second run did not take the independent task")
	}
	must(t, s.FinishRemoteAttempt(d.Attempt, StatusSucceeded, VerificationEvidence{Reply: "ok"}))
	snap, err := s.GetThread(b.id)
	must(t, err)
	if snap.Thread.Status != ThreadStatusNeedsAnswer {
		t.Fatalf("lost question: %s", snap.Thread.Status)
	}
}

func TestPostgresTaskQuestionsInOrder(t *testing.T) {
	for _, action := range []string{"answer", TaskSkip, TaskComplete, TaskEdit} {
		t.Run(action, func(t *testing.T) {
			s, b := taskRunBook(t)
			b.agentTask("first", "builder", nil)
			b.agentTask("next", "tester", b.ids())
			b.try("alice", TaskChange{Do: TaskStart}, nil)
			for _, agent := range []string{"builder", "tester"} {
				c := b.claim("worker", agent, agent)
				q := agent + "?"
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: q, AwaitingAnswer: &AwaitingAnswer{Question: q}}))
			}
			b.try("alice", TaskChange{Do: TaskStop}, nil)
			check := func(want string) {
				t.Helper()
				snap, err := s.GetThread(b.id)
				must(t, err)
				if got := SummarizeThread(snap).Question; got != want || (snap.Thread.Status == ThreadStatusNeedsAnswer) != (want != "") {
					t.Fatalf("status %s, question %q, want %q", snap.Thread.Status, got, want)
				}
				ref := AssetRef{Kind: "ticket", Ref: b.id}
				ids, err := s.AssetNumbers(t.Context(), []AssetRef{ref})
				must(t, err)
				found, err := s.AssetsByNumber(t.Context(), []int64{ids[ref]})
				must(t, err)
				if got := found[ids[ref]].Ticket.Thread.Status; (got == ThreadStatusNeedsAnswer) != (want != "") {
					t.Fatalf("a link to the ticket says %s, want question %q", got, want)
				}
			}
			comment := func(body string) {
				entry, err := s.AddComment(t.Context(), Comment{ThreadID: b.id, Author: "alice", Body: body, Key: body, CanStart: true})
				must(t, err)
				if entry.JobID != "" || entry.Body != body {
					t.Fatal("expected a saved comment without a run")
				}
			}
			check("builder?")
			switch action {
			case "answer":
				comment("blue")
			case TaskEdit:
				text := "changed"
				b.do(action, "first", TaskChange{Text: &text}, nil)
			default:
				b.do(action, "first", TaskChange{}, nil)
			}
			check("tester?")
			comment("green")
			check("")
			comment("ordinary")
			if b.task("next").Revision != 2 {
				t.Fatal("wrong revision after second answer")
			}
			if action == TaskEdit {
				return
			}
			b.try("alice", TaskChange{Do: TaskStart}, nil)
			resume := func(agent, answer string) {
				c := b.claim("worker", agent, answer)
				if !strings.Contains(c.Job.Request.Task, "Question: "+agent+"?\nAnswer: "+answer) {
					t.Fatalf("wrong prompt: %s", c.Job.Request.Task)
				}
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "ok"}))
			}
			if action == "answer" {
				resume("builder", "blue")
			}
			resume("tester", "green")
		})
	}
}

func TestPostgresTaskQuestionMention(t *testing.T) {
	for _, author := range []string{"alice", "carol"} {
		for _, agent := range []string{"tester", "builder"} {
			t.Run(author+"/"+agent, func(t *testing.T) {
				s, b := taskRunBook(t)
				b.agentTask("first", "builder", nil)
				b.try("alice", TaskChange{Do: TaskStart}, nil)
				c := b.claim("worker", "builder", "first")
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Which?", AwaitingAnswer: &AwaitingAnswer{Question: "Which?"}}))
				entry, err := s.AddComment(t.Context(), Comment{ThreadID: b.id, Author: author, Body: "@" + agent + " check this", Key: "ask", CanStart: author == "alice",
					Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: agent}}}, Reply: &ReplyPolicy{Repository: "widget", ReadyAgents: []string{agent}}})
				must(t, err)
				replies, err := s.ThreadReplies(t.Context(), b.id)
				must(t, err)
				snap, err := s.GetThread(b.id)
				must(t, err)
				if entry.JobID != "" || len(replies) != 1 || replies[0].Agent != agent || replies[0].RequestedBy != author || SummarizeThread(snap).Question != "Which?" || b.task("first").Revision != 1 {
					t.Fatal("mention did not request a reply and leave the question open")
				}
				answer, err := s.AddComment(t.Context(), Comment{ThreadID: b.id, Author: "alice", Body: "blue", Key: "answer", CanStart: true})
				must(t, err)
				if answer.JobID == "" || b.task("first").Revision != 2 {
					t.Fatal("plain answer did not resume the task")
				}
			})
		}
	}
}

func TestPostgresTaskRunAnswer(t *testing.T) {
	for _, mode := range []string{"two questions", "busy", "stopped", "reader"} {
		t.Run(mode, func(t *testing.T) {
			s, b := taskRunBook(t)
			b.agentTask("first", "builder", nil)
			b.agentTask("next", "tester", b.ids())
			b.try("alice", TaskChange{Do: TaskStart}, nil)
			ask := func(c AttemptClaim) {
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Which?", AwaitingAnswer: &AwaitingAnswer{Question: "Which?"}}))
			}
			first := b.claim("worker", "builder", "first")
			ask(first)
			next := b.claim("worker", "tester", "next")
			if mode != "busy" {
				ask(next)
			}
			if mode == "stopped" {
				b.try("alice", TaskChange{Do: TaskStop}, nil)
			}
			comment := Comment{ThreadID: b.id, Author: "bob", Body: "Use blue", Key: "answer", CanStart: true}
			if mode == "reader" {
				comment.Author = "carol"
				comment.CanStart = false
			}
			entry, err := s.AddComment(t.Context(), comment)
			must(t, err)
			replay, err := s.AddComment(t.Context(), comment)
			must(t, err)
			if replay.ID != entry.ID || replay.JobID != entry.JobID || (entry.JobID != "") != (mode == "two questions") {
				t.Fatalf("wrong answer admission: %q, replay %q", entry.JobID, replay.JobID)
			}
			if mode == "reader" {
				var wait string
				must(t, s.db.QueryRow("SELECT tasks_wait FROM factory_threads WHERE id=$1", b.id).Scan(&wait))
				if wait == "" {
					t.Fatal("missing wait reason")
				}
			}
			if mode == "reader" || mode == "stopped" {
				b.try("alice", TaskChange{Do: TaskStart}, nil)
			}
			if mode == "busy" {
				must(t, s.FinishRemoteAttempt(next.Attempt, StatusSucceeded, VerificationEvidence{Reply: "ok"}))
			}
			snap, err := s.GetThread(b.id)
			must(t, err)
			if len(snap.Jobs) != 3 || snap.Jobs[2].Line != snap.Jobs[0].Line || snap.Jobs[2].Line != b.task("first").ID || b.task("first").Revision != 2 {
				t.Fatal("did not continue oldest question once")
			}
			resumed := b.claim("worker", "builder", "answer")
			if !resumed.PriorWork || resumed.ThreadID != first.ThreadID || !strings.Contains(resumed.Job.Request.Task, comment.Body) {
				t.Fatal("missing conversation or answer")
			}
			must(t, s.FinishRemoteAttempt(resumed.Attempt, StatusSucceeded, VerificationEvidence{Reply: "blue"}))
			if b.task("first").Result != "blue" || b.task("first").State != TaskDone {
				t.Fatal("answer did not finish the task")
			}
		})
	}
}

func TestPostgresTaskRunRights(t *testing.T) {
	s, b := taskRunBook(t)
	person := "carol"
	text := "choose"
	b.try("alice", TaskChange{Do: TaskAdd, Text: &text, Person: &person}, nil)
	b.agentTask("build", "builder", nil)
	b.try("alice", TaskChange{Do: "start"}, nil)
	b.try("alice", TaskChange{Do: "start"}, nil)
	page, err := s.ListNotificationsForPrincipal(t.Context(), person, OpenProjects{All: true}, 0, 10)
	must(t, err)
	if len(page.Notifications) != 1 {
		t.Errorf("got %d notices", len(page.Notifications))
	}
	b.try(person, TaskChange{Do: TaskComplete, ID: b.task(text).ID, Revision: 1, Own: true}, nil)
	snap, err := s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) > 0 {
		t.Fatal("started for a reader")
	}
	var wait string
	must(t, s.db.QueryRow("SELECT tasks_wait FROM factory_threads WHERE id=$1", b.id).Scan(&wait))
	if wait == "" {
		t.Fatal("no explanation")
	}
	b.try("bob", TaskChange{Do: "start"}, nil)
	c := b.claim("worker", "builder", "take")
	if c.Job.Submitter != "bob" {
		t.Fatal("wrong submitter")
	}
}
func TestPostgresTaskRunLostAccess(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("build", "builder", nil)
	b.try("alice", TaskChange{Do: "start"}, nil)
	s.SetProjectPeople(ProjectPeople{IsEnabled: func(id string) bool { return id != "alice" }, IsAdmin: func(string) bool { return false }})
	_, err := s.ClaimRemoteAttemptWithFolders(t.Context(), "take", "worker", "boot", []string{"widget"}, FolderEligibility{TicketTasks: true}, true, []string{"builder"}, []HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
	if err != ErrNoQueuedJobs {
		t.Fatalf("access lost: %v", err)
	}
}

func TestPostgresTaskRunWorkers(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("build", "builder", nil)
	b.agentTask("extend", "builder", nil)
	b.try("alice", TaskChange{Do: "start"}, nil)
	policy := RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	folders := FolderEligibility{TicketSteps: true, MovedAgents: []string{"builder"}, TicketStart: true, ReviewDestinations: map[string]RemotePublicationPolicy{"widget": policy}}
	take := func(worker string) (AttemptClaim, error) {
		return s.ClaimRemoteAttemptWithFolders(t.Context(), worker, worker, "boot", []string{"widget"}, folders, true, []string{"builder"}, []HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
	}
	if _, err := take("old"); err != ErrNoQueuedJobs {
		t.Fatalf("old worker took task: %v", err)
	}
	folders.TicketTasks = true
	c, err := take("first")
	must(t, err)
	out := testDelivery(c.Job.ID)
	for i := range 2 {
		bound, err := s.BindRemotePublicationPolicy(c.Attempt, policy)
		must(t, err)
		if i == 1 {
			if bound.Branch != out.Branch || bound.PullNumber != out.Number || bound.PreviousCommit != out.Commit {
				t.Fatal("lost published branch")
			}
			out.Commit = strings.Repeat("b", 40)
		}
		must(t, s.RecordRemotePublicationCommit(c.Attempt, out.Commit))
		must(t, s.FinishRemotePublicationAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "built"}, RemotePublicationResult{Outcome: &out}))
		if i == 0 {
			c, err = take("second")
			must(t, err)
		}
	}
	b.want("build done", "extend done")
}

func TestPostgresTaskRunDeliveryBusy(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("second", "builder", nil)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	c := b.claim("worker", "builder", "one")
	_, err := s.db.Exec(`INSERT INTO factory_deliveries(job_id,worker_id,generation,commit_id,description,state) VALUES($1,'worker',1,'abc','sending','sending')`, c.Job.ID)
	must(t, err)
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "kept"}))
	snap, err := s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) != 1 || snap.Jobs[0].Status != StatusSucceeded || b.task("first").Result != "kept" {
		t.Fatal("lost the finish or admitted during delivery")
	}
	_, err = s.db.Exec(`UPDATE factory_deliveries SET state='held' WHERE job_id=$1`, c.Job.ID)
	must(t, err)
	must(t, s.RecoverTasks(t.Context()))
	if !strings.Contains(b.claim("worker", "builder", "two").Job.Request.Task, "Your task: second") {
		t.Fatal("recovery did not admit the next task")
	}
}

func TestPostgresTaskRunRecovery(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("second", "builder", nil)
	b.try("alice", TaskChange{Do: "start"}, nil)
	c := b.claim("worker", "builder", "one")
	recover := func() { must(t, s.RecoverTasks(t.Context())) }
	recover()
	snap, err := s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) != 1 {
		t.Fatal("duplicated running task")
	}
	s.config.QueueCapacity = -s.config.MaxConcurrentJobs
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "ok"}))
	s.config.QueueCapacity = 8
	recover()
	recover()
	snap, err = s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) != 2 || snap.Jobs[1].Status != StatusQueued {
		t.Fatal("expected one recovered run")
	}
}

func TestPostgresTaskRunFollowup(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("second", "builder", nil)
	req := Request{Repository: "widget", Task: "Check this"}
	follow := func(want error) {
		t.Helper()
		_, _, _, err := s.AdmitThreadJobAs(b.id, "follow", "alice", req)
		if err != want {
			t.Fatalf("follow-up: got %v, want %v", err, want)
		}
	}
	follow(ErrTasksOpen)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	c := b.claim("worker", "builder", "one")
	out := testDelivery(c.Job.ID)
	_, err := s.BindRemotePublicationPolicy(c.Attempt, RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
	must(t, err)
	must(t, s.RecordRemotePublicationCommit(c.Attempt, out.Commit))
	must(t, s.FinishRemotePublicationAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "built"}, RemotePublicationResult{Outcome: &out}))
	req.UpdateOf = c.Job.ID
	follow(ErrTasksOpen)
	b.try("alice", TaskChange{Do: TaskStop}, nil)
	follow(nil)
	follow(nil)
}

func TestPostgresTaskRunGuards(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("build", "builder", nil)
	if _, err := s.AssignThreadAgentAs(b.id, "bypass", "alice", false, "builder", true); err != ErrTasksOpen {
		t.Fatalf("agent assignment: %v", err)
	}
	if _, err := s.CompleteThreadAs(b.id, "alice", false); err != ErrTasksOpen {
		t.Fatalf("completion: %v", err)
	}
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	c := b.claim("worker", "builder", "take")
	must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Which?", AwaitingAnswer: &AwaitingAnswer{Question: "Which?"}}))
	if _, err := s.CompleteMergedThread(b.id, c.Job.ID); err != ErrNotFound {
		t.Fatalf("merged: %v", err)
	}
	page, err := s.ListNotificationsForPrincipal(t.Context(), "alice", OpenProjects{All: true}, 0, 10)
	must(t, err)
	if len(page.Notifications) == 0 {
		t.Fatal("question hidden")
	}
}

func TestPostgresTaskRunStoppedComment(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	b.try("alice", TaskChange{Do: TaskStop}, nil)
	entry, err := s.AddComment(t.Context(), Comment{ThreadID: b.id, Author: "alice", Body: "Try this", Key: "note", CanStart: true})
	must(t, err)
	if entry.JobID != "" {
		t.Fatal("comment bypassed stop")
	}
}
func TestPostgresTaskRunCommitBoundary(t *testing.T) {
	s, b := taskRunBook(t)
	b.agentTask("first", "builder", nil)
	b.agentTask("second", "builder", nil)
	b.try("alice", TaskChange{Do: TaskStart}, nil)
	c := b.claim("worker", "builder", "take")
	// Abort at commit, after inserting the successor but before either change is durable.
	_, err := s.db.Exec(`CREATE FUNCTION fail_finish() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'abort';END$$;CREATE CONSTRAINT TRIGGER fail_finish AFTER INSERT ON factory_ticket_task_runs DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_finish()`)
	must(t, err)
	finish := func() error {
		return s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "ok"})
	}
	if finish() == nil {
		t.Fatal("commit succeeded")
	}
	must(t, s.RecoverTasks(t.Context()))
	snap, err := s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) != 1 || snap.Jobs[0].Status != StatusRunning || b.task("first").State != TaskOpen {
		t.Fatal("partial finish")
	}
	_, err = s.db.Exec("DROP TRIGGER fail_finish ON factory_ticket_task_runs")
	must(t, err)
	must(t, finish())
	must(t, finish())
	must(t, s.RecoverTasks(t.Context()))
	snap, err = s.GetThread(b.id)
	must(t, err)
	if len(snap.Jobs) != 2 || snap.Jobs[1].Status != StatusQueued {
		t.Fatal("duplicate after commit")
	}
}
