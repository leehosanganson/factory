package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/webresearch"
)

func give(id, name, text string) restjobs.HandInFile {
	head := "---\nassign: " + name + "\n"
	if id != "" {
		head += "ticket: " + id + "\n"
	}
	return ticket("give.md", head+"---\n"+text)
}

func (test *handInTest) notices(person, thread string) int {
	page, err := test.store.ListNotificationsForPrincipal(test.Context(), person, restjobs.OpenProjects{All: true}, 0, 50)
	if err != nil {
		test.Fatal(err)
	}
	n := 0
	for _, item := range page.Notifications {
		if item.ThreadID == thread && item.Status == restjobs.NotificationAssigned {
			n++
		}
	}
	return n
}

func (test *handInTest) claimWithAgentPrompt() remoteClaimResponse {
	test.Helper()
	handler := test.h
	req := remoteRequest(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Factory-Agent-Prompt", "1")
		r.Header.Set("Factory-Hand-In-Tasks", "1")
		handler.ServeHTTP(w, r)
	}), "/v1/worker/claims", `{"claim_id":"claim-1","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true,"reply_jobs":true`+handInWorker+"}", remoteTestSecret)
	if req.Code != http.StatusOK {
		test.Fatal(req.Code)
	}
	var claim remoteClaimResponse
	if err := json.Unmarshal(req.Body.Bytes(), &claim); err != nil {
		test.Fatal(err)
	}
	return claim
}

func TestPostgresHandInAssignPrompt(t *testing.T) {
	test := newHandInTest(t)
	test.h.harness.names["pi"] = agentName{Name: "Product", Role: "Plan releases", Instructions: "Private instruction"}
	test.h.config.People[1].Name = "Not a member"
	test.h.config.People[1].Enabled = false
	thread, _, err := test.store.AdmitSessionThreadAs("run", "alice", restjobs.Request{Repository: "widget", Task: "Decide", Agent: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	_, legacy := test.claim(handInWorker)
	if strings.Contains(legacy, "hand_in_tasks") || strings.Contains(legacy, "assign:") || strings.Contains(legacy, "Writer") {
		t.Error("old Worker received names")
	}
	claim := test.claimWithAgentPrompt()
	if !claim.HandInTasks {
		t.Fatal("missing tasks permission")
	}
	body := claim.AgentPrompt
	task := claim.Job.Request.Task
	if task != "Decide" || webresearch.RequestQuery(task) != "Decide" || (restprovider.Change{Task: task}).Summary() != (restprovider.Change{Task: "Decide"}).Summary() {
		t.Error("Factory text leaked into task, search or pull request")
	}
	for _, word := range []string{"assign:", "ticket: " + test.h.ticketAssetID(thread.Thread.ID), "Product", "Plan releases", "Writer"} {
		if !strings.Contains(body, word) {
			t.Errorf("missing %s", word)
		}
	}
	if strings.Contains(body, "Not a member") {
		t.Fatal("prompt included someone outside the project")
	}
}

func TestPostgresHandInAssignRename(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	files := []restjobs.HandInFile{give("", "bob", "Review"), give("", "Product", "Plan"), handedIn()[0]}
	test.notes.lose = 1
	if code, _ := test.finish(claim, "succeeded", files...); code != 503 || len(test.tickets(thread)) != 2 {
		t.Fatal(code)
	}
	test.restart()
	test.h.harness.names["pi"] = agentName{Name: "Planner"}
	answer := test.finished(claim, files...)
	if len(test.tickets(thread)) != 2 || !strings.Contains(answer, "), bob") || !strings.Contains(answer, "not assigned") {
		t.Fatal(answer)
	}
}

func TestPostgresFirstClaimAfterCancel(t *testing.T) {
	test := newHandInTest(t)
	thread, _, err := test.store.CreateTicketAs("new", "alice", restjobs.Ticket{Repository: "widget", Task: "Work", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	id := thread.Thread.ID
	first := assignAgent(t, test.h, id, "pi", namedPrincipalToken("alice"), "one", 200)
	if _, err := test.store.Cancel(first.Job.ID); err != nil {
		t.Fatal(err)
	}
	assignAgent(t, test.h, id, "pi", namedPrincipalToken("alice"), "two", 200)
	claim, _ := test.claim(handInWorker)
	if claim.Job.ThreadID != id || claim.Job.ThreadPosition != 1 {
		t.Fatal("Worker did not get a fresh session")
	}
}

func TestPostgresHandInAssignNew(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	if _, err := test.store.AssignThreadOwnerAs(thread, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	files := []restjobs.HandInFile{give("", "Product", "Draw"), give("", "bob", "Review"), give("", "Nobody", "Plan")}
	answer := test.finished(claim, files...)
	test.restart()
	if again := test.finished(claim, files...); again != answer {
		t.Fatal(again)
	}
	if !strings.Contains(answer, "), Product") || !strings.Contains(answer, "), bob") || !strings.Contains(answer, "not assigned") {
		t.Error(answer)
	}
	made := test.tickets(thread)
	if len(made) != 3 {
		t.Fatalf("made %d", len(made))
	}
	for _, s := range made {
		switch s.Thread.Task {
		case "Draw":
			if s.Thread.Owner != "bob" || s.Thread.OwnerChangedBy != "bob" || s.Thread.OwnerChangedAt == nil || test.notices("bob", s.Thread.ID) != 0 || len(s.Jobs) != 1 || s.Jobs[0].Submitter != "alice" || s.Jobs[0].Request.Agent != "pi" {
				t.Errorf("run: %+v", s.Thread)
			}
		case "Review":
			if s.Thread.Owner != "bob" || test.notices("bob", s.Thread.ID) != 1 {
				t.Errorf("owner: %+v", s.Thread)
			}
		case "Plan":
			if s.Thread.Agent != "" || s.Thread.Owner != "" || len(s.Jobs) != 0 {
				t.Fatal(s.Thread)
			}
		default:
			t.Fatal(s.Thread.Task)
		}
	}
}

func TestPostgresGitHubIssueHandInLink(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.run()
	report := restjobs.GitHubIssue{Repository: "octo/widget", Number: 42, Title: "Unseen", State: "open", Version: "v1"}
	ticket, _, err := test.store.CreateTicketAs("import", "alice", restjobs.Ticket{Repository: "widget", Task: "Unseen", GitHub: &report})
	if err != nil {
		t.Fatal(err)
	}
	id := test.h.ticketAssetID(ticket.Thread.ID)
	answer := test.finished(claim, give(id, "bob", "Review"))
	if !strings.Contains(answer, id) || strings.Contains(answer, "Unseen") {
		t.Fatalf("expected only a ticket reference: %s", answer)
	}
}

func TestPostgresHandInReviewer(t *testing.T) {
	for _, name := range []string{"disabled", "excluded", "source cleared", "destination cleared", "destination owned"} {
		t.Run(name, func(t *testing.T) {
			test := newHandInTest(t)
			claim, source := test.run()
			owner := "bob"
			if name == "source cleared" {
				owner = ""
			}
			if _, err := test.store.AssignThreadOwnerAs(source, "alice", false, owner); err != nil {
				t.Fatal(err)
			}
			target, _, err := test.store.CreateTicketAs("target", "alice", restjobs.Ticket{Task: "Draw", Repository: "widget"})
			if err != nil {
				t.Fatal(err)
			}
			id := target.Thread.ID
			switch name {
			case "disabled":
				for i, person := range test.h.config.People {
					if person.ID == "bob" {
						test.h.config.People[i].Enabled = false
					}
				}
			case "excluded":
				_, err = test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice"}, ChangedBy: "admin"})
			case "destination owned", "destination cleared":
				target, err = test.store.AssignThreadOwnerAs(id, "alice", false, "admin")
				if err == nil && name == "destination cleared" {
					target, err = test.store.AssignThreadOwnerAs(id, "alice", false, "")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			before := test.notices("admin", id)
			test.finished(claim, give(test.h.ticketAssetID(id), "Product", "Please draw"))
			test.restart()
			got, err := test.store.GetThread(id)
			if err != nil || len(got.Jobs) != 1 || got.Jobs[0].Submitter != "alice" || got.Jobs[0].Request.Agent != "pi" {
				t.Fatalf("job: %v, %v", got.Thread.JobIDs, err)
			}
			want, have := target.Thread, got.Thread
			if have.Owner != want.Owner || have.OwnerChangedBy != want.OwnerChangedBy || !reflect.DeepEqual(have.OwnerChangedAt, want.OwnerChangedAt) {
				t.Errorf("owner %q by %q at %v, want %q by %q at %v", have.Owner, have.OwnerChangedBy, have.OwnerChangedAt, want.Owner, want.OwnerChangedBy, want.OwnerChangedAt)
			}
			if test.notices("bob", id) != 0 || test.notices("alice", id) != 0 || test.notices("admin", id) != before {
				t.Error("unexpected assignment notice")
			}
		})
	}
}

func TestPostgresHandInAssignBranches(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.run()
	for step := 1; step <= 4; step++ {
		test.finished(claim, give("", "Product", fmt.Sprintf("Step %d", step)))
		claim, _ = test.claimAs(fmt.Sprintf("step-%d", step), handInWorker)
	}
	test.finished(claim, give("", "Product", "One"), give("", "Product", "Two"), give("", "Product", "Three"))
	first, _ := test.claimAs("first", handInWorker)
	second, _ := test.claimAs("second", handInWorker)
	// The fixture permits two running jobs. The third must wait for a slot.
	r := remoteRequest(test.h, "/v1/worker/claims", `{"claim_id":"full","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true}`, remoteTestSecret)
	if r.Code != http.StatusNoContent {
		t.Fatal(r.Code)
	}
	finish := func(c postgresHTTPWorkerClaim) {
		test.finished(c, give(test.h.ticketAssetID(c.Job.ThreadID), "Product", "Continue"))
		entries, err := test.store.ThreadComments(t.Context(), c.Job.ThreadID)
		if err != nil || len(entries) != 2 || !strings.Contains(entries[1].Body, "waits for a person") {
			t.Fatal(entries, err)
		}
	}
	finish(first)
	third, _ := test.claimAs("third", handInWorker)
	finish(second)
	finish(third)
}

func TestPostgresHandInAssignLoop(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	id := test.h.ticketAssetID(thread)
	addBuilder := func() {
		test.h.harness.agents["build"] = &agentHarness{present: true, settings: test.h.harness.agents["pi"].settings}
		test.h.harness.names["build"] = agentName{Name: "Builder"}
		passOnTestWorker(test.h, "http-worker")
	}
	addBuilder()
	for i := 1; i <= 6; i++ {
		target, agent := "Product", "pi"
		if i%2 == 1 {
			target, agent = "Builder", "build"
		}
		file := give(id, target, "Continue")
		answer := test.finished(claim, file)
		if i == 1 {
			test.restart()
			addBuilder()
			test.finished(claim, file)
		}
		s, err := test.store.GetThreadForPrincipal(thread, "alice")
		if err != nil || len(s.Jobs) != min(6, i+1) || s.Thread.Agent != agent {
			t.Fatalf("step %d: %v, %d runs: %s", i, err, len(s.Jobs), answer)
		}
		entries, err := test.store.ThreadComments(t.Context(), thread)
		if err != nil || len(entries) != i+i/6 || entries[0].Body != "Continue" || entries[0].Via != "Product" || entries[0].Author != "alice" {
			t.Fatalf("comments %+v %v", entries, err)
		}
		if i == 6 {
			if !strings.Contains(entries[len(entries)-1].Body, "waits for a person") || test.notices("alice", thread) != 1 {
				t.Fatal(entries)
			}
			break
		}
		var raw string
		claim, raw = test.claimAs(fmt.Sprintf("next-%d", i), handInWorker)
		if i == 1 && (!strings.Contains(raw, "Product (agent, for Writer)") || !strings.Contains(raw, `"role":"agent"`)) {
			t.Error("missing hand-off author or wrong role")
		}
		if claim.Job.ThreadID != thread || claim.Job.ThreadPosition != i+1 || claim.Job.ID != s.Jobs[i].ID || s.Jobs[i].Request.Agent != agent {
			t.Fatalf("wrong follow-up at step %d", i)
		}
	}
	result, err := test.store.AssignThreadAgentAs(thread, "restart", "alice", false, "pi", true)
	if err != nil || result.Job == nil {
		t.Fatal(err)
	}
	claim, _ = test.claimAs("human", handInWorker)
	test.finished(claim, give(id, "Product", "Again"))
	s, _ := test.store.GetThread(thread)
	if len(s.Jobs) != 8 {
		t.Fatal("person did not reset the limit")
	}
}

func ownerReply(t *testing.T, h *Handler, store restjobs.ThreadStore, agent string) string {
	t.Helper()
	ticket, _, err := store.CreateTicketAs("source", "bob", restjobs.Ticket{Owner: "alice", Repository: "widget", Task: "Review", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	id := ticket.Thread.ID
	res := keyedRequest(h, "POST", "/v1/threads/"+id+"/comments", `{"body":"@`+agent+` make tickets","reply_only":true}`, namedPrincipalToken("alice"), "ask")
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "started_job_id") {
		t.Fatalf("comment: %d %s", res.Code, res.Body)
	}
	return id
}

func TestSQLiteReplyOnlyAssignment(t *testing.T) {
	store := sqliteLiveStore(t, filepath.Join(webhookPrivateDir(t), "reply.db"))
	h := ownerControlHandler(t, store)
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{{Name: "helper", Adapter: "pi", Result: "idle"}}})
	id := ownerReply(t, h, store, "helper")
	replies, err := store.ThreadReplies(t.Context(), id)
	if err != nil || len(replies) != 1 {
		t.Fatalf("replies: %+v %v", replies, err)
	}
	// SQLite has no remote finish. Check the assignment before it enters the finish plan.
	run, err := h.handInRun(replies[0].JobID)
	if err != nil {
		t.Fatal(err)
	}
	run.plan = &restjobs.HandInPlan{}
	_, err = run.give(t.Context(), 0, give(h.ticketAssetID(id), "Pi", "Start"))
	if err != handInRefused("a reply cannot assign this ticket") || len(run.plan.Assignments) != 0 {
		t.Fatalf("source assignment: %+v %v", run.plan.Assignments, err)
	}
}

func TestPostgresReplyOnlyAssignment(t *testing.T) {
	test := newHandInTest(t)
	test.h.applyHarnessReport(harnessReport{WorkerID: "http-worker", BootID: "http-boot", Agents: []harnessAgentReport{{Name: "pi", Adapter: "pi", Result: "idle"}}})
	id := ownerReply(t, test.h, test.store, "pi")
	other, _, err := test.store.CreateTicketAs("other", "bob", restjobs.Ticket{Owner: "alice", Repository: "widget", Task: "Build", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	claim, _ := test.claim(handInWorker)
	prompt := test.claimWithAgentPrompt()
	if !strings.Contains(prompt.Job.Request.Task, "Do not assign the ticket you are replying to") || strings.Contains(prompt.AgentPrompt, "ticket: "+test.h.ticketAssetID(id)) || !strings.Contains(prompt.AgentPrompt, "assign another open ticket") {
		t.Error("reply instructions do not exclude the source ticket")
	}
	answer := test.finished(claim, give(test.h.ticketAssetID(id), "Product", "Start"), give(test.h.ticketAssetID(other.Thread.ID), "Product", "Build"), give("", "Product", "Test"))
	source, err := test.store.GetThread(id)
	if err != nil || len(source.Jobs) != 0 || source.Thread.Agent != "" || source.Thread.Owner != "alice" || !strings.Contains(answer, "a reply cannot assign this ticket") {
		t.Fatalf("source jobs: %d, agent: %q, owner: %q, reply: %s, error: %v", len(source.Jobs), source.Thread.Agent, source.Thread.Owner, answer, err)
	}
	tickets := test.tickets(id)
	if len(tickets) != 2 {
		t.Fatalf("got %d other tickets", len(tickets))
	}
	for _, ticket := range tickets {
		if len(ticket.Jobs) != 1 || ticket.Thread.Agent != "pi" {
			t.Errorf("ticket %s: %d jobs, agent %q", ticket.Thread.ID, len(ticket.Jobs), ticket.Thread.Agent)
		}
	}
}

func TestPostgresHandInAssignMention(t *testing.T) {
	test := newHandInTest(t)
	claim, thread, _ := test.mention("alice")
	target, _, err := test.store.CreateTicketAs("mine", "bob", restjobs.Ticket{Owner: "alice", Repository: "widget", Task: "Build", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	id := target.Thread.ID
	file := give(test.h.ticketAssetID(id), "Product", "Go")
	answer := test.finished(claim, give(test.h.ticketAssetID(thread), "Product", "No"), file, file, give("A-999999", "Product", "No"))
	if !strings.Contains(answer, "Not made:") || len(test.tickets(thread)) != 1 {
		t.Fatal(answer)
	}
	other, _ := test.store.GetThread(thread)
	if len(other.Jobs) != 0 || other.Thread.Agent != "" {
		t.Fatal("member started work")
	}
	s, err := test.store.GetThread(id)
	if err != nil || len(s.Jobs) != 1 || s.Jobs[0].Submitter != "alice" || s.Thread.Owner != "alice" {
		t.Fatalf("target: %+v %v", s.Thread, err)
	}
	if _, err := test.store.GetForPrincipal(s.Jobs[0].ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if res := keyedRequest(test.h, "POST", "/v1/jobs/"+s.Jobs[0].ID+"/cancel", "", namedPrincipalToken("alice"), ""); res.Code != 200 {
		t.Fatalf("cancel: %d", res.Code)
	}
	if _, err := test.store.CompleteLatestThreadAs(id, "alice", false, s.Jobs[0].ID); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresHandInAssignTicketStep(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.run()
	target, _, err := test.store.CreateTicketAs("pair", "alice", restjobs.Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
	if err != nil {
		t.Fatal(err)
	}
	id := target.Thread.ID
	pair, err := test.store.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
	if err != nil {
		t.Fatal(err)
	}
	answer := test.finished(claim, give(test.h.ticketAssetID(id), "Product", "Use the new title"))
	after, err := test.store.GetThread(id)
	if err != nil || len(after.Jobs) != 1 || after.Jobs[0].ID != pair.Job.ID || after.Thread.Agent != "builder" || after.Steps[0].Builder != "builder" || after.Jobs[0].Request.Agent != "builder" || !strings.Contains(answer, "only a person") {
		t.Fatalf("unconfirmed hand-in changed the queued build: %s (%v)", answer, err)
	}
}

func TestPostgresHandInAssignRefused(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	files := []restjobs.HandInFile{give(thread, "Product", "Forged"), ticket("twice.md", "---\nticket: A-1\nticket: A-2\nassign: Product\n---\nTwice")}
	for _, name := range []string{"other", "hidden", "finished", "busy", "blocked"} {
		alias, who := "widget", "alice"
		if name == "other" {
			alias = "elsewhere"
		}
		if name == "hidden" {
			who = "bob"
			alias = "private"
		}
		target, _, err := test.store.CreateTicketAs(name, who, restjobs.Ticket{Task: name, Repository: alias})
		if err != nil {
			t.Fatal(err)
		}
		id := target.Thread.ID
		switch name {
		case "blocked":
			err = test.store.SetBlockerAs(id, thread, who, false, true)
		case "finished":
			_, err = test.store.CompleteThreadAs(id, who, false)
		case "busy":
			_, err = test.store.AssignThreadAgentAs(id, "busy", who, false, "pi", true)
		}
		if err != nil {
			t.Fatal(err)
		}
		recipient := "Writer"
		if name == "blocked" {
			recipient = "Product"
		}
		files = append(files, give(test.h.ticketAssetID(id), recipient, "No"))
	}
	answer := test.finished(claim, files...)
	if strings.Count(answer, "- ") != len(files) || !strings.Contains(answer, "Not made:") || strings.Contains(answer, "#asset/") || len(test.tickets(thread)) != 5 {
		t.Fatal(answer)
	}
	for _, s := range test.tickets(thread) {
		want := ""
		if s.Thread.Task == "busy" {
			want = "alice"
		}
		if s.Thread.Owner != want {
			t.Fatalf("%s: owner %q, want %q", s.Thread.Task, s.Thread.Owner, want)
		}
	}
}

func TestPostgresHandInAssignQuestion(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	left, err := json.Marshal(restjobs.HandIn{Files: []restjobs.HandInFile{give(test.h.ticketAssetID(thread), "Product", "Try again")}})
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(postgresHTTPFinishBody(claim), `"checks":[]`, `"awaiting_answer":{"question":"Which file?"},"checks":[]`, 1)
	body = strings.Replace(body, `"status":"succeeded"`, `"status":"succeeded","hand_in":`+string(left), 1)
	r := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", body, remoteTestSecret)
	if r.Code != 200 {
		t.Fatalf("finish %d: %s", r.Code, r.Body)
	}
	s, err := test.store.GetThread(thread)
	if err != nil || len(s.Jobs) != 1 || s.Thread.Status != restjobs.ThreadStatusNeedsAnswer || !strings.Contains(s.Jobs[0].Verification.Reply, "waits for an answer") {
		t.Fatalf("question %v %v", s.Thread, err)
	}
}

func TestPostgresHandInAssignUnavailable(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	test.h.config.People = append(test.h.config.People, Person{ID: "extra", Name: "Product", Role: "submitter", Enabled: true}, Person{ID: "gone", Name: "Gone", Role: "submitter"})
	if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice", "extra"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	test.h.harness.removed = map[string]removedAgent{"removed": {label: "Old"}}
	answer := test.finished(claim, give("", "Product", "Ambiguous"), give("", "bob", "Closed"), give("", "Gone", "Disabled"), give("", "Old", "Removed"))
	if strings.Count(answer, "not assigned") != 4 {
		t.Fatal(answer)
	}
	for _, s := range test.tickets(thread) {
		if s.Thread.Agent != "" || s.Thread.Owner != "" || len(s.Jobs) != 0 {
			t.Fatal(s.Thread)
		}
	}
}
