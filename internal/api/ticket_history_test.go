package restapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestPostgresTicketHistoryAndFiles(t *testing.T) {
	for _, repo := range []string{"widget", "notes"} {
		for _, before := range []string{"question", "send-back", "skipped", "moved"} {
			for _, kind := range []string{"build", "check", "standalone", "followup", "mention", "answer"} {
				t.Run(repo+"/"+before+"/"+kind, func(t *testing.T) { ticketHistoryClaim(t, repo, before, kind) })
			}
		}
	}
}

func ticketHistoryClaim(t *testing.T, repo, before, kind string) {
	s, h := newPostgresRemoteWorkerHTTPFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ticket, _, err := s.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: repo, Task: "Draft", Sessions: true, Criteria: []string{"Works"}})
	must(err)
	id := ticket.Thread.ID
	worker := "one"
	seq := 0
	var previous string
	finish := func(agent string, e restjobs.VerificationEvidence) {
		t.Helper()
		seq++
		c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), fmt.Sprintf("run-%d", seq), worker, "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true, Names: []string{"notes"}, Notebooks: []string{"notes"}}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
		must(err)
		must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusSucceeded, e))
		if len(e.Changes) > 0 {
			previous = c.Job.ID
		}
	}
	pair := func(key, feedback string, skip bool) {
		t.Helper()
		start, err := s.StartTicketStepsWithFeedback(id, key, "alice", false, "builder", "tester", feedback, nil)
		must(err)
		if skip {
			_, err = s.ChangeTicketStep(t.Context(), id, "alice", false, start.Job.ID, "build", "builder", restjobs.SkipStep)
			must(err)
		}
	}
	const question, answer = "Which colour?", "Choose blue"
	ask := restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: question}}
	follow := func(key, task string) {
		t.Helper()
		_, _, _, err = s.AdmitThreadJobAs(id, key, "alice", restjobs.Request{Repository: repo, Task: task, Agent: "builder"})
		must(err)
	}
	lines, err := s.ThreadCriteria(t.Context(), id)
	must(err)
	pass := restjobs.VerificationEvidence{Reply: fmt.Sprintf(`{"answer":"good","results":[{"id":%q,"passed":true,"proof":"yes"}]}`, lines[0].ID)}
	if before == "skipped" || kind == "standalone" && before == "question" {
		pair("skip", "", true)
		finish("tester", ask)
		follow("answer", answer)
		if kind != "answer" && kind != "standalone" {
			finish("tester", pass)
			if kind == "build" || kind == "check" {
				_, err = s.AssignThreadAgentAs(id, "ordinary", "alice", false, "builder", true)
				must(err)
				finish("builder", changed("title"))
			}
		}
	} else {
		follow("first", "Start")
		finish("builder", ask)
		follow("answer", answer)
		if kind != "answer" || before == "send-back" {
			finish("builder", changed("title"))
		}
	}
	if before == "send-back" {
		pair("first-pair", "", false)
		finish("builder", changed("title"))
		finish("tester", pass)
		pair("back", "Fix the title", kind == "standalone")
		if kind != "build" && kind != "standalone" {
			finish("builder", changed("title"))
			if kind != "check" {
				finish("tester", pass)
			}
		}
		if kind == "answer" {
			_, err = s.AssignThreadAgentAs(id, "ask", "alice", false, "builder", true)
			must(err)
			finish("builder", ask)
			follow("again", answer)
		}
	} else if kind == "build" || kind == "check" || kind == "standalone" && before == "moved" {
		pair("start", "", kind == "standalone")
		if kind == "check" {
			finish("builder", changed("title"))
		}
	}
	if kind == "followup" {
		_, err = s.AssignThreadAgentAs(id, "next", "alice", false, "builder", true)
		must(err)
	}
	if kind == "mention" {
		_, err = s.AddComment(t.Context(), restjobs.Comment{ThreadID: id, Key: "mention", RecordOnly: true, Author: "alice", Body: "@writer advise", Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "writer"}}}, Reply: &restjobs.ReplyPolicy{Repository: repo, ReadyAgents: []string{"writer"}}})
		must(err)
	}
	h.folders.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", Projects: []FolderProject{{Name: "notes", State: "ready", Kind: "notebook", Versioned: true}}})
	h.applyHarnessReport(harnessReport{moveAgents: true, WorkerID: worker, BootID: "boot", Agents: []harnessAgentReport{{Name: "builder", Adapter: "pi", Result: "idle"}, {Name: "tester", Adapter: "pi", Result: "idle"}, {Name: "writer", Adapter: "pi", Result: "idle"}}})
	if before == "moved" {
		for name, a := range h.harness.agents {
			a.created = createdAgent{worker: worker, harness: name}
			a.moved = 2
		}
	}
	req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(`{"claim_id":"final","worker_id":"one","boot_id":"boot","repositories":["widget"],"thread_sessions":true,"folder_projects":true,"execution_ready":true,"ready_agents":["builder","tester","writer"],"project_replies":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	for _, key := range []string{"Ticket-Steps", "Ticket-Start", "Agent-Sessions", "Ticket-Files"} {
		req.Header.Set("Factory-"+key, "1")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var c remoteClaimResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil {
		t.Fatalf("claim: %d", w.Code)
	}
	prompt := c.Job.Request.Task + c.TicketHistory + c.AgentPrompt
	if !strings.Contains(prompt, question) || !strings.Contains(prompt, answer) {
		t.Errorf("question=%t answer=%t", strings.Contains(prompt, question), strings.Contains(prompt, answer))
	}
	if (c.FolderProject != nil) != (repo == "notes") || c.Job.Request.Repository != repo {
		t.Fatal("wrong project")
	}
	if kind == "mention" {
		if c.ProjectReply == nil || c.ProjectReply.ThreadID != id {
			t.Error("missing project reply")
		}
		return
	}
	if c.Job.ThreadPosition != seq+1 || c.PriorWork == nil || *c.PriorWork != (previous != "" || kind == "answer" && before != "skipped") {
		t.Errorf("history position %d want %d; prior work %v", c.Job.ThreadPosition, seq+1, c.PriorWork)
	}
	check := kind == "check" || kind == "standalone" || kind == "answer" && before == "skipped"
	if (c.Review != nil) != check || check && c.Review.Files != (kind == "check") {
		t.Error("wrong check files")
	}
	if repo == "notes" && previous != "" && (!check || kind == "check") {
		if c.NotebookFollowup == nil || c.NotebookFollowup.Previous != previous {
			t.Error("missing saved notes")
		}
	} else if c.NotebookFollowup != nil {
		t.Error("unexpected saved notes")
	}
}
