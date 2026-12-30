package restapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Replay each path on a fresh ticket. The table models the choices independently
// of the server, including changing the future check before touching Build.
func TestPostgresTicketStepOrders(t *testing.T) {
	s, _ := newPostgresRemoteWorkerHTTPFixture(t)
	alice := restserver.Principal{ID: "alice", Role: "submitter"}
	type state struct {
		turn, check string
		stopped     bool
	}
	initial := state{"builder", "tester", false}
	next := func(v state) map[string]state {
		moves := map[string]state{}
		if v.stopped {
			v.stopped = false
			moves["restart"] = v
			return moves
		}
		switch v.turn {
		case "builder", "tester":
			moves["stop"] = state{v.turn, v.check, true}
			if v.turn == "builder" {
				moves["take-build"] = state{"person", v.check, false}
				switch v.check {
				case "tester":
					moves["skip-build"] = state{"tester", "todo", false}
					moves["finish"] = state{"tester", "review", false}
				case "todo":
					moves["skip-build"] = state{turn: "todo"}
					moves["finish"] = state{turn: "review"}
				case "person":
					moves["skip-build"] = state{turn: "person"}
					moves["finish"] = state{turn: "person"}
				}
			} else {
				moves["skip-check"] = state{turn: v.check}
				moves["take-check"] = state{turn: "person"}
				moves["finish"] = state{turn: "review"}
			}
		}
		if v.turn == "builder" || v.turn == "person" && v.check != "" {
			if v.check != "todo" {
				moves["skip-check"] = state{v.turn, "todo", false}
			}
			if v.check != "person" {
				moves["take-check"] = state{v.turn, "person", false}
			}
		}
		return moves
	}
	var walk func(state, []string)
	walk = func(v state, path []string) {
		if len(path) < 4 {
			for action, after := range next(v) {
				walk(after, append(path, action))
			}
		}
		if len(path) == 0 {
			return
		}
		name := strings.Join(path, "_")
		t.Run(name, func(t *testing.T) {
			h := newPostgresRemoteWorkerHandler(t, s)
			h.config.People = []Person{{ID: alice.ID, Role: alice.Role, Enabled: true}}
			testChoosableAgents(h, "builder", "tester")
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
				case "restart":
					call(http.MethodPost, "jobs", `{"repository":"widget","task":"Build"}`, key)
				case "finish":
					c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{step.Agent}, []restjobs.HarnessSelection{{Agent: step.Agent, Revision: 1, Provider: "local", Model: "test"}})
					must(err)
					reply := "Built"
					if step.Kind == "check" {
						lines, err := s.ThreadCriteria(t.Context(), id)
						must(err)
						reply = fmt.Sprintf(`{"answer":"good","results":[{"id":%q,"passed":true,"proof":"Saw title"}]}`, lines[0].ID)
					}
					must(s.FinishRemoteAttempt(c.Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: reply}))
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
			comment("-comment")
			for _, job := range snap.Jobs {
				if !job.Status.Terminal() && (!queued || job.ID != row.ActiveStep || job.Request.Agent != v.turn) {
					t.Fatal("unexpected live job")
				}
			}
			if queued || v.stopped {
				if row.Agent != v.turn || row.StepTurn != restjobs.AgentTurn {
					t.Fatalf("expected %s, got %s", v.turn, row.Agent)
				}
				return
			}
			if row.Agent != "" || row.AssignedAgent != "" || snap.Thread.Owner != "alice" {
				t.Errorf("not personal: %q %q %q", row.Agent, row.AssignedAgent, snap.Thread.Owner)
			}
			if v.turn == "review" {
				offer := false
				for _, job := range h.projectThreadJobs(t.Context(), snap, alice) {
					if job.(submitterThreadJobResponse).CanAccept {
						offer = true
					}
				}
				if !offer {
					t.Error("missing approval")
				}
				call(http.MethodPost, "merge", "", "")
			} else {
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
	walk(initial, nil)
}
