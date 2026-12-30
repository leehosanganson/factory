package restapi

import (
	"errors"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestPostgresMovedTicketCheck(t *testing.T) {
	s, h := newPostgresRemoteWorkerHTTPFixture(t)
	testChoosableAgents(h, "builder", "tester")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ticket, _, err := s.CreateTicketAs("moved-check", "alice", restjobs.Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
	must(err)
	id := ticket.Thread.ID
	_, err = s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
	must(err)
	claim := func(worker, agent string) (restjobs.AttemptClaim, error) {
		return s.ClaimRemoteAttemptWithFolders(t.Context(), worker+agent, worker, "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true, TicketStart: true, MovedAgents: []string{"tester"}}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
	}
	build, err := claim("one", "builder")
	must(err)
	must(s.FinishRemoteAttempt(build.Attempt, restjobs.StatusSucceeded, changed("title")))
	ticket, err = s.GetThread(id)
	must(err)
	h.harness.compute = map[string]computeRecord{"one": {name: "Birch"}}
	h.harness.isolation = map[string]workerIsolation{}
	h.harness.compute["two"] = computeRecord{name: "Alder"}
	a := h.harness.agents["tester"]
	a.created = createdAgent{worker: "two", harness: "tester"}
	a.moved = 2
	h.harness.isolation["two"] = workerIsolation{ticketSteps: true, ticketStart: true, moveAgents: true, seen: h.now(), offer: &workerOffer{agents: []string{"tester"}, projects: []string{"widget"}}}
	jobs := h.projectThreadJobs(t.Context(), ticket, restserver.Principal{ID: "alice", Role: "submitter"})
	job := jobs[1].(submitterThreadJobResponse)
	if job.Fresh != nil || job.Waiting != "Waiting for files on Birch" {
		t.Errorf("waiting %q, fresh %v", job.Waiting, job.Fresh != nil)
	}
	if ok, err := s.FreshCopy(t.Context(), id, ticket.Jobs[1].ID, "alice", "two", "tester", 2, true); err != nil || ok {
		t.Errorf("confirmed fresh Check: %t %v", ok, err)
	}
	if _, err = claim("two", "tester"); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
		t.Fatalf("checker took unsent work: %v", err)
	}
	check, err := claim("one", "tester")
	must(err)
	if check.Review == nil || !check.Review.Files || check.ThreadPosition != 2 {
		t.Fatal("missing builder files")
	}
}
