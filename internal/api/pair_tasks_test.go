package restapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestPostgresPairTasks(t *testing.T) {
	s, db := newPostgresAPIDatabase(t, 2, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	h := newPostgresRemoteWorkerHandler(t, s)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ticket, _, err := s.CreateTicketAs("ticket", "alice", restjobs.Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Show title"}})
	must(err)
	id := ticket.Thread.ID
	path := "/v1/threads/" + id + "/tasks"
	type task struct {
		ID, Text, State, Agent string
		Open                   []string `json:"open_waits"`
		Runs                   []restjobs.TicketStep
	}
	read := func() []task {
		t.Helper()
		res := teammateGet(t, h, path, alice)
		var list struct{ Tasks []task }
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &list) != nil {
			t.Fatal(res.Code, res.Body)
		}
		return list.Tasks
	}
	if got := read(); len(got) != 0 {
		t.Fatal(got)
	}
	start, err := s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
	must(err)
	// Model a builder with its own line, rather than the default ticket line.
	_, err = db.Exec(`UPDATE factory_thread_jobs SET line='writer' WHERE job_id=$1`, start.Job.ID)
	must(err)
	first := read()
	if len(first) != 2 || first[0].Text != "Build" || first[0].Agent != "builder" || first[0].State != "queued" || first[1].Text != "Check" || first[1].Agent != "tester" || first[1].State != "waiting" || len(first[1].Open) != 1 || first[1].Open[0] != first[0].ID {
		t.Errorf("queued pair: %+v", first)
	}
	lines, err := s.ThreadCriteria(t.Context(), id)
	must(err)
	claim := func(agent string, round int) restjobs.AttemptHandle {
		t.Helper()
		c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), fmt.Sprintf("%s-%d", agent, round), "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
		must(err)
		return c.Attempt
	}
	proof := strings.Repeat("Title", 50)
	for i, answer := range []string{"needs_changes", "good"} {
		build := claim("builder", i)
		must(s.FinishRemoteAttempt(build, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built", Changes: []restjobs.ChangedFile{{Path: "title", Added: 1}}}))
		check := claim("tester", i)
		_, err = db.Exec(`UPDATE factory_thread_jobs SET line='review' WHERE job_id=$1`, check.JobID)
		must(err)
		if got := read(); len(got) != 2 || got[0].State != "done" || got[1].State != "running" || len(got[1].Open) != 0 {
			t.Errorf("checking: %+v", got)
		}
		reply := fmt.Sprintf(`{"answer":%q,"results":[{"id":%q,"passed":%t,"proof":%q}]}`, answer, lines[0].ID, i == 1, proof)
		must(s.FinishRemoteAttempt(check, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: reply}))
		if i == 0 {
			snap, err := s.GetThread(id)
			must(err)
			if len(snap.Jobs) != 3 || snap.Jobs[2].Line != "writer" || snap.Jobs[2].Request.Agent != "builder" {
				t.Error("correction did not follow the builder's line")
			}
			if got := read(); len(got) != 2 || got[0].State != "queued" || got[1].State != "waiting" {
				t.Errorf("correction: %+v", got)
			}
		}
	}
	got := read()
	if len(first) != 2 || len(got) != 2 || got[0].ID != first[0].ID || got[1].ID != first[1].ID || got[0].State != "done" || got[1].State != "done" || len(got[0].Runs) != 2 || len(got[1].Runs) != 2 {
		t.Fatalf("finished pair: %+v", got)
	}
	snap, err := s.GetThread(id)
	must(err)
	for i, step := range snap.Steps {
		run := got[i%2].Runs[i/2]
		if run.JobID != step.JobID || run.Round != step.Round || run.State != step.State || run.Kind != step.Kind {
			t.Errorf("step %d: %+v", i, run)
		}
		if step.Kind == "check" && (run.Report == nil || run.Report.Answer != step.Report.Answer || len(run.Report.Results) != 1 || run.Report.Results[0].Proof != proof) {
			t.Errorf("lost report: %+v", run.Report)
		}
	}
	other := alice
	other.ID = "bob"
	if res := teammateGet(t, h, path, other); res.Code != 200 || strings.TrimSpace(res.Body.String()) != `{"tasks":[]}` {
		t.Fatal("teammate saw private steps", res.Code, res.Body)
	}
}
