package restapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestTicketStepAssignment(t *testing.T) {
	h, m := ticketHandler(t)
	created := createTicket(t, h, "pair-ticket", `{"repository":"widget","task":"Make the page","start":false,"owner":"bob"}`)
	path := "/v1/threads/" + created.Thread.ID + "/agent"
	res := keyedRequest(h, http.MethodPut, path, `{"agent":"codex","checker":"claude"}`, namedPrincipalToken("bob"), "")
	if res.Code != 400 || !strings.Contains(res.Body.String(), "Idempotency-Key") {
		t.Errorf("keyless assignment: %d %s", res.Code, res.Body.String())
	}
	for _, body := range []string{`{"agent":"codex","checker":"codex"}`, `{"agent":"codex","checker":"missing"}`, `{"agent":"codex","checker":null}`, `{"agent":"automatic","checker":"claude"}`, `{"agent":"codex","checker":"claude","start":false}`} {
		res := keyedRequest(h, http.MethodPut, path, body, namedPrincipalToken("bob"), "assign")
		if res.Code != 400 {
			t.Fatalf("%s: %d", body, res.Code)
		}
	}
	if n, err := jobCount(m); n != 0 || err != nil {
		t.Fatalf("unexpected runs: %d %v", n, err)
	}
}

func TestTicketStepWait(t *testing.T) {
	h, _ := ticketHandler(t)
	snap := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "check", Request: restjobs.Request{Repository: "widget"}, Status: restjobs.StatusQueued}}, Steps: []restjobs.TicketStep{{JobID: "check", Agent: "tester", Kind: "check", State: restjobs.StatusQueued}}}
	worker := workerIsolation{seen: h.now(), ticketSteps: true, offer: &workerOffer{agents: []string{"tester"}, projects: []string{"other"}}}
	h.harness.isolation = map[string]workerIsolation{"second": worker}
	if got := h.projectDashboardThread(snap, "alice").Steps[0].WaitReason; got == "" {
		t.Error("wrong project counted as eligible")
	}
	worker.offer.projects = []string{"widget"}
	if got := h.projectDashboardThread(snap, "alice").Steps[0].WaitReason; got != "" {
		t.Errorf("unexpected wait: %s", got)
	}
	// A Worker excludes agents with no quota from its ready list.
	worker.offer.agents = nil
	snap.Steps[0].Kind, snap.Steps[0].Round = "build", 3
	if got := h.projectDashboardThread(snap, "alice").Steps[0]; got.WaitReason != "agent_unavailable" || got.Round != 3 || got.State != restjobs.StatusQueued {
		t.Fatalf("lost waiting correction: %+v", got)
	}
}

func shownAssignment(s restjobs.ThreadSnapshot) string {
	step := ""
	if n := len(s.Steps); s.StepTurn() == restjobs.AgentTurn && !s.Steps[n-1].State.Terminal() {
		step = s.Steps[n-1].JobID
	}
	return fmt.Sprintf(`"shown":{"agent":%q,"owner":%q,"step":%q,"revision":%d}`, s.Thread.Agent, s.Thread.Owner, step, s.Thread.OwnerRevision())
}

func TestPostgresTicketStepAssignmentGuard(t *testing.T) {
	for _, action := range []string{"person", "clear", "undoPair", "undoOwner", "agentUndo", "race", "legacy", "owner", "runningOwner", "take", "connectedOwner", "replay", "staleOwner", "staleStep"} {
		t.Run(action, func(t *testing.T) {
			s, h := newPostgresRemoteWorkerHTTPFixture(t)
			setup := func() {
				testChoosableAgents(h, "builder", "tester", "other")
				h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}, {ID: "bob", Role: "submitter", Enabled: true}}
			}
			setup()
			initial, _, err := s.CreateTicketAs("new", "alice", restjobs.Ticket{Repository: "widget", Task: "Build", Sessions: true, Criteria: []string{"Works"}})
			if err != nil {
				t.Fatal(err)
			}
			id := initial.Thread.ID
			url := "/v1/threads/" + id + "/"
			read := func() restjobs.ThreadSnapshot {
				v, e := s.GetThread(id)
				if e != nil {
					t.Fatal(e)
				}
				return v
			}
			put := func(route, body, key string, want int) string {
				t.Helper()
				r := keyedRequest(h, http.MethodPut, url+route, body, namedPrincipalToken("alice"), key)
				if r.Code != want {
					t.Fatalf("%s: got %d want %d: %s", body, r.Code, want, r.Body.String())
				}
				return r.Body.String()
			}
			put("agent", `{"agent":"builder","start":false}`, "pin", 200)
			old := shownAssignment(read())
			person := `{"agent":"","owner":"bob",` + old + "}"
			undo := ""
			switch action {
			case "staleOwner":
				put("agent", `{"agent":"other","start":false}`, "move", 200)
				put("owner", `{"owner":"bob",`+old+"}", "", 409)
				put("working", `{"working":true,`+old+"}", "", 409)
				if v := read(); v.Thread.Owner != "" || v.Thread.StartedAt != nil || v.Thread.Agent != "other" {
					t.Fatal("stale owner or move was applied")
				}
				return
			case "agentUndo":
				put("agent", `{"agent":"other","start":false,`+old+"}", "move", 200)
				shown := shownAssignment(read())
				put("owner", `{"owner":"bob"}`, "", 200)
				put("agent", `{"agent":"builder","start":false,`+shown+"}", "undo", 409)
				if v := read(); v.Thread.Owner != "bob" || v.Thread.Agent != "other" {
					t.Fatal("stale agent undo was applied")
				}
				return
			case "race":
				results := make(chan int, 2)
				for actor, agent := range map[string]string{"alice": "other", "admin": "tester"} {
					go func() {
						results <- keyedRequest(h, http.MethodPut, url+"agent", fmt.Sprintf(`{"agent":%q,"start":false,%s}`, agent, old), namedPrincipalToken(actor), actor).Code
					}()
				}
				a, b := <-results, <-results
				if !(a == 200 && b == 409 || a == 409 && b == 200) {
					t.Fatalf("concurrent assignments: %d %d", a, b)
				}
				return
			case "undoPair", "undoOwner", "replay":
				put("agent", person, "person", 200)
				saved := read()
				if saved.Thread.Owner != "bob" || saved.Thread.Agent != "" {
					t.Fatal("split assignment")
				}
				undo = `{"agent":"builder","owner":"","chosen":false,"start":false,` + shownAssignment(saved) + "}"
				if action == "replay" {
					h = newPostgresRemoteWorkerHandler(t, s)
					setup()
					if !strings.Contains(put("agent", person, "person", 200), `"replayed":true`) {
						t.Fatal("not replayed")
					}
					put("agent", undo, "undo", 200)
					back := read()
					if back.Thread.OwnerRevision() != 0 || back.Thread.Agent != "builder" || len(back.Jobs) != 0 {
						t.Fatal("undo did not restore unchosen owner and pin")
					}
					return
				}
				if action == "undoOwner" {
					put("owner", `{"owner":""}`, "", 200)
					put("agent", undo, "undo", 409)
					if v := read(); v.Thread.Owner != "" || v.Thread.Agent != "" || v.Thread.OwnerRevision() == 0 {
						t.Fatal("undo overwrote owner change")
					}
					return
				}
			}
			response := put("agent", `{"agent":"builder","checker":"tester"}`, "pair", 200)
			before := read()
			if !strings.Contains(response, fmt.Sprintf(`"active_step":%q`, before.Steps[0].JobID)) || !strings.Contains(response, fmt.Sprintf(`"owner_revision":%d`, before.Thread.OwnerRevision())) {
				t.Fatal("missing assignment state")
			}
			switch action {
			case "owner", "runningOwner":
				if action == "runningOwner" {
					_, err := s.ClaimRemoteAttemptWithFolders(t.Context(), "claim", "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{"builder"}, []restjobs.HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
					if err != nil {
						t.Fatal(err)
					}
					before = read()
				}
				put("owner", `{"owner":"bob"}`, "", 409)
				put("owner", `{"owner":"",`+old+"}", "", 409)
				put("working", `{"working":true}`, "", 409)
				put("agent", `{"agent":"","owner":"bob"}`, "move", 409)
				put("owner", `{"owner":"bob",`+shownAssignment(before)+"}", "", 200)
				if after := read(); after.Thread.Owner != "bob" || after.Steps[0] != before.Steps[0] || after.Jobs[0].Status != before.Jobs[0].Status {
					t.Fatal("reviewer change disturbed the step")
				}
				return
			case "connectedOwner":
				r := httptest.NewRequest(http.MethodPut, url+"owner", strings.NewReader(`{"owner":""}`))
				r.Header.Set("Content-Type", "application/json")
				res := httptest.NewRecorder()
				h.ServeAgent(res, r, restserver.Principal{ID: "alice", Role: "submitter"}, testAgent)
				if res.Code != 409 {
					t.Fatalf("connected agent clearing reviewer: %d", res.Code)
				}
			case "take":
				put("owner", `{"owner":"bob",`+shownAssignment(before)+"}", "", 200)
				before = read()
				put("agent", fmt.Sprintf(`{"agent":"","step":{"job_id":%q,"kind":"build","previous":"builder","action":"take"}}`, before.Jobs[0].ID), "", 409)
			case "staleStep":
				wrongJob := strings.Replace(shownAssignment(before), before.Steps[0].JobID, "old", 1)
				put("agent", `{"agent":"other",`+wrongJob+"}", "stale", 409)
			case "legacy":
				put("agent", `{"agent":""}`, "clear", 409)
				put("agent", `{"agent":"other"}`, "replace", 409)
			case "undoPair":
				put("agent", undo, "undo", 409)
			case "clear":
				put("agent", `{"agent":"","owner":"",`+old+"}", "clear", 409)
			default:
				put("agent", person, "move", 409)
			}
			after := read()
			if after.Thread.Owner != before.Thread.Owner || after.Thread.Agent != "builder" || after.Steps[0] != before.Steps[0] || after.Jobs[0].Status != restjobs.StatusQueued {
				t.Fatal("refusal changed assignment")
			}
		})
	}
}

func TestPostgresTicketStepBoard(t *testing.T) {
	for _, action := range []string{"assign", "skip", "take", "partner", "running", "person", "clear", "automatic", "build", "connected", "undo"} {
		t.Run(action, func(t *testing.T) {
			s, h := newPostgresRemoteWorkerHTTPFixture(t)
			const other = "another-checker-offline"
			testChoosableAgents(h, "builder", "tester", other)
			h.config.People = []Person{{ID: "bob", Role: "submitter", Enabled: true}}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			create := func(key string) string {
				snap, _, err := s.CreateTicketAs(key, "alice", restjobs.Ticket{Repository: "widget", Task: "Build", Sessions: true, Criteria: []string{"Show title"}})
				must(err)
				return snap.Thread.ID
			}
			id := create("pair")
			put := func(actor, body, key string, want int) string {
				t.Helper()
				res := keyedRequest(h, http.MethodPut, "/v1/threads/"+id+"/agent", body, namedPrincipalToken(actor), key)
				if res.Code != want {
					t.Fatalf("%s: %d %s", body, res.Code, res.Body.String())
				}
				return res.Body.String()
			}
			read := func() restjobs.ThreadSnapshot {
				v, err := s.GetThread(id)
				must(err)
				return v
			}
			claims := 0
			claim := func(agent string) restjobs.AttemptHandle {
				claims++
				c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), fmt.Sprintf("claim-%d", claims), "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
				must(err)
				return c.Attempt
			}
			put("alice", `{"agent":"builder","checker":"tester"}`, "start", 200)
			if action == "undo" {
				put("alice", fmt.Sprintf(`{"agent":"another-checker-offline","step":{"job_id":%q,"kind":"build","previous":"builder","action":"assign"}}`, read().Jobs[0].ID), "", 200)
				must(s.FinishRemoteAttempt(claim(other), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built"}))
			} else if action != "build" {
				must(s.FinishRemoteAttempt(claim("builder"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built"}))
			}
			if action == "running" {
				claim("tester")
			}
			before := read()
			i := len(before.Jobs) - 1
			body := `{"agent":"another-checker-offline"}`
			guard := func(body string) string { return strings.TrimSuffix(body, "}") + "," + shownAssignment(before) + "}" }
			put("bob", guard(body), "denied", 404)
			switch action {
			case "connected", "undo":
				if action == "connected" {
					assign := func(body string) *httptest.ResponseRecorder {
						r := httptest.NewRequest(http.MethodPut, "/v1/threads/"+id+"/agent", strings.NewReader(body))
						r.Header.Set("Content-Type", "application/json")
						res := httptest.NewRecorder()
						h.ServeAgent(res, r, restserver.Principal{ID: "alice", Role: "submitter"}, testAgent)
						return res
					}
					explicit := fmt.Sprintf(`{"agent":"","step":{"job_id":%q,"kind":"check","previous":"tester","action":"skip"}}`, before.Jobs[i].ID)
					for _, choice := range []string{explicit, `{"agent":"","owner":"bob"}`, guard(body), body, `{"agent":""}`} {
						res := assign(choice)
						if res.Code != 403 || !strings.Contains(res.Body.String(), "agent_not_allowed") || !strings.Contains(res.Body.String(), "Only a person can change ticket steps.") {
							t.Errorf("connected agent: %s got %d", choice, res.Code)
						}
					}
					pair := id
					id = create("ordinary-agent")
					if res := assign(body); res.Code != 200 || read().Thread.Agent != other {
						t.Errorf("ordinary assignment got %d", res.Code)
					}
					id = pair
				} else if !strings.Contains(put("alice", `{"agent":"builder","start":false}`, "undo", 409), "step_changed") {
					t.Fatal("missing stale undo reason")
				}
				after := read()
				if after.Thread.Agent != "tester" || after.Thread.Owner != before.Thread.Owner || after.Steps[i] != before.Steps[i] || len(after.Jobs) != i+1 || after.Jobs[i].Status != restjobs.StatusQueued || after.Jobs[i].Request.Agent != "tester" {
					t.Fatal("refusal changed the queued check")
				}
			case "running":
				if !strings.Contains(put("alice", guard(body), "board", 409), "step_running") {
					t.Fatal("missing reason")
				}
				after := read()
				if after.Thread.Agent != "tester" || after.Steps[i] != before.Steps[i] || after.Jobs[i].Request.Agent != "tester" || len(after.Jobs) != i+1 {
					t.Fatal("refusal changed ticket")
				}
			case "person", "clear":
				body, role, owner := `{"agent":""}`, restjobs.SkipStep, before.Thread.Owner
				if action == "person" {
					put("alice", `{"agent":"","owner":null}`, "invalid", 400)
					put("alice", `{"agent":"","owner":"missing"}`, "missing", 400)
					body, role, owner = `{"agent":"","owner":"bob"}`, restjobs.OwnerStep, "bob"
				}
				put("alice", guard(body), "board", 200)
				after := read()
				if after.Thread.Agent != "" || after.Thread.Owner != owner || len(after.Jobs) != i || after.Steps[i].Checker != role || (after.Thread.StartedAt != nil) != (role == restjobs.OwnerStep) {
					t.Fatal("queued check not handed off")
				}
				if action == "person" {
					if row := h.projectDashboardThread(after, owner); row.StepTurn != restjobs.PersonTurn || row.State != restjobs.ThreadStateWorking || row.Outcome != "" {
						t.Fatal("dashboard did not offer personal work")
					}
					for _, working := range []bool{false, true} {
						res := keyedRequest(h, http.MethodPut, "/v1/threads/"+id+"/working", fmt.Sprintf(`{"working":%t}`, working), namedPrincipalToken(owner), "")
						if res.Code != 200 || (read().Thread.StartedAt != nil) != working {
							t.Fatalf("working=%t: %d %s", working, res.Code, res.Body)
						}
					}
					_, err := s.CompleteLatestThreadAs(id, owner, false, "")
					must(err)
				}
			case "build", "partner", "automatic":
				chosen := other
				if action == "partner" {
					chosen = "builder"
				} else if action == "automatic" {
					chosen = restjobs.AgentAutomatic
				}
				body = guard(fmt.Sprintf(`{"agent":%q}`, chosen))
				put("alice", body, "board", 200)
				if !strings.Contains(put("alice", body, "board", 200), `"replayed":true`) {
					t.Fatal("assignment not replayed")
				}
				after := read()
				requested, workerAgent := chosen, chosen
				if action == "automatic" {
					requested, workerAgent = "", "builder"
				}
				if len(after.Jobs) != i+1 || len(after.Steps) != 0 || after.Thread.Agent != chosen || after.Jobs[i].Request.Agent != requested {
					t.Fatal("assignment did not replace the queued pair with ordinary work")
				}
				must(s.FinishRemoteAttempt(claim(workerAgent), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Done"}))
				if len(read().Jobs) != i+1 {
					t.Fatal("unexpected automatic handoff")
				}
			default:
				next := ""
				if action == "assign" {
					next = other
				}
				put("alice", fmt.Sprintf(`{"agent":%q,"step":{"job_id":%q,"kind":"check","previous":"tester","action":%q},%s}`, next, before.Jobs[i].ID, action, shownAssignment(before)), "", 200)
				end := read()
				if end.Thread.Agent != next || (action == "assign" && end.Jobs[i].Request.Agent != next) || (action != "assign" && len(end.Jobs) != i) || (action == "take" && end.Thread.Owner != "alice") {
					t.Fatal("step edit not saved")
				}
			}
			if action == "running" {
				id = create("single")
				put("alice", `{"agent":"builder"}`, "first", 200)
				put("alice", body, "second", 200)
				if single := read(); single.Thread.Agent != other || len(single.Jobs) != 1 || single.Jobs[0].Request.Agent != "builder" {
					t.Fatal("ordinary assignment changed its job")
				}
			}
		})
	}
}

func TestPostgresTicketStepResume(t *testing.T) {
	for _, waiting := range []string{"builder", "tester"} {
		for _, route := range []string{"jobs", "comments", "override", "explicit", "race"} {
			t.Run(waiting+"/"+route, func(t *testing.T) {
				s, h := newPostgresRemoteWorkerHTTPFixture(t)
				testChoosableAgents(h, "builder", "tester", "other")
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				snap, _, err := s.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "widget", Task: "Build", Sessions: true, Criteria: []string{"Show title"}})
				must(err)
				id := snap.Thread.ID
				_, err = s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
				must(err)
				claim := func(agent, key string) restjobs.AttemptHandle {
					c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
					must(err)
					return c.Attempt
				}
				if waiting == "tester" {
					must(s.FinishRemoteAttempt(claim("builder", "first"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built"}))
				}
				asked := claim(waiting, "ask")
				if res := remoteRequest(h, "/v1/worker/attempts/"+asked.JobID+"/finish", reportBody(asked, "succeeded", "", askingReport), remoteTestSecret); res.Code != http.StatusOK {
					t.Fatalf("ask: %d %s", res.Code, res.Body)
				}
				post := func(path, body, key string) *httptest.ResponseRecorder {
					return keyedRequest(h, http.MethodPost, "/v1/threads/"+id+"/"+path, body, namedPrincipalToken("alice"), key)
				}
				answer := func(key string) *httptest.ResponseRecorder {
					return post("jobs", `{"repository":"widget","task":"Main title"}`, key)
				}
				switch route {
				case "race":
					start := make(chan struct{})
					results := make(chan *httptest.ResponseRecorder, 2)
					for _, key := range []string{"one", "two"} {
						go func() { <-start; results <- answer(key) }()
					}
					close(start)
					a, b := <-results, <-results
					if a.Code == 409 {
						a, b = b, a
					}
					if a.Code != 202 || b.Code != 409 || !strings.Contains(b.Body.String(), "step_active") {
						t.Fatalf("answers: %d and %d: %s", a.Code, b.Code, b.Body.String())
					}
				case "comments":
					if res := post("comments", `{"body":"Main title"}`, "comment"); res.Code != 200 {
						t.Fatalf("comment: %d %s", res.Code, res.Body.String())
					}
				case "explicit":
					body := fmt.Sprintf(`{"repository":"widget","task":"Main title","agent":%q}`, waiting)
					if res := post("jobs", body, "answer"); res.Code != 202 {
						t.Fatalf("answer: %d %s", res.Code, res.Body.String())
					}
					if res := answer("answer"); res.Code != 409 {
						t.Fatal("omission replayed an explicit choice")
					}
				case "override":
					if res := post("jobs", `{"repository":"widget","task":"Main title","agent":"other"}`, "answer"); res.Code != 202 {
						t.Fatalf("answer: %d %s", res.Code, res.Body.String())
					}
				default:
					for range 2 {
						if res := answer("answer"); res.Code != 202 {
							t.Fatalf("answer: %d %s", res.Code, res.Body.String())
						}
					}
				}
				snap, err = s.GetThread(id)
				must(err)
				last := snap.Jobs[len(snap.Jobs)-1]
				if last.Status != restjobs.StatusQueued || last.Request.Agent != waiting || snap.Thread.Agent != waiting {
					t.Fatalf("queued %s for %s, want %s", last.Status, last.Request.Agent, waiting)
				}
				// A fresh Controller must see the queued step without in-process state.
				h = newPostgresRemoteWorkerHandler(t, s)
				testChoosableAgents(h, "builder", "tester", "other")
				if res := answer("after-restart"); res.Code != 409 || !strings.Contains(res.Body.String(), "step_active") {
					t.Fatalf("after restart: %d", res.Code)
				}
				resumed := claim(waiting, "resume")
				if waiting == "builder" && route == "jobs" {
					must(s.FinishRemoteAttempt(resumed, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built"}))
					h = newPostgresRemoteWorkerHandler(t, s)
					testChoosableAgents(h, "builder", "tester", "other")
					if res := answer("answer"); res.Code != 202 || !strings.Contains(res.Body.String(), `"replayed":true`) || !strings.Contains(res.Body.String(), `"job":{"id":"`+last.ID+`"`) {
						t.Fatalf("after handover: %d %s", res.Code, res.Body.String())
					}
					if res := post("jobs", `{"repository":"widget","task":"Main title","agent":"builder"}`, "answer"); res.Code != 409 {
						t.Fatal("changed input replayed")
					}
					claim("tester", "handover")
				}
				if res := answer("late"); res.Code != 409 || !strings.Contains(res.Body.String(), "step_active") {
					t.Fatalf("running: %d", res.Code)
				}
				if res := post("comments", `{"body":"One more detail"}`, "detail"); res.Code != 200 || strings.Contains(res.Body.String(), "started_job_id") || !strings.Contains(res.Body.String(), "One more detail") {
					t.Fatalf("detail: %d", res.Code)
				}
			})
		}
	}
}

func TestPostgresTicketStepApproval(t *testing.T) {
	for _, scenario := range []string{"github wait", "github failure", "github permission", "github moved", "github stop", "github take", "github back", "edited", "added", "new commit", "missing head", "merged with new commit", "refused", "valid", "checker question", "automatic update"} {
		t.Run(scenario, func(t *testing.T) {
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
			_, err = s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
			must(err)
			claimNumber := 0
			claim := func(agent string) restjobs.AttemptHandle {
				claimNumber++
				c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), fmt.Sprintf("%s-%d", agent, claimNumber), "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketSteps: true, ContinuePR: true}, true, []string{agent}, []restjobs.HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
				must(err)
				if c.Review != nil {
					must(s.PinCheck(t.Context(), &c, h.checkHead))
				}
				return c.Attempt
			}
			build := claim("builder")
			out := githubOutcome(strings.Repeat("a", 40))
			out.Branch = "factory/job/" + build.JobID
			_, err = s.BindRemotePublicationPolicy(build, restjobs.RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
			must(err)
			must(s.RecordRemotePublicationCommit(build, out.Commit))
			must(s.FinishRemotePublicationAttempt(build, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Built"}, restjobs.RemotePublicationResult{Outcome: &out}))
			lines, err := s.ThreadCriteria(t.Context(), id)
			must(err)
			reply := fmt.Sprintf(`{"answer":"good","results":[{"id":%q,"passed":true,"proof":"Saw title"}]}`, lines[0].ID)
			github := &fakeGitHub{head: out.Commit, branch: out.Branch, base: "main", checks: "success"}
			server := httptest.NewServer(github)
			defer server.Close()
			h.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, mergeToken, server.Client(), nil)
			if scenario == "checker question" {
				must(s.FinishRemoteAttempt(claim("tester"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which title?"}}))
				_, _, _, err = s.AdmitThreadJobAs(id, "answer", "alice", restjobs.Request{Repository: "widget", Task: "The main title"})
				must(err)
			}
			must(s.FinishRemoteAttempt(claim("tester"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: reply}))

			if strings.HasPrefix(scenario, "github ") {
				snapshot, err := s.GetThread(id)
				must(err)
				if snapshot.Thread.Status != restjobs.ThreadStatusInProgress || snapshot.ReviewDecision().Result != nil {
					t.Fatal("offered review before GitHub answered")
				}
				ctx := t.Context()
				job := snapshot.Steps[1].JobID
				assertState := func(state string, want restjobs.ThreadState) {
					t.Helper()
					snap, err := s.GetThread(id)
					must(err)
					row := h.projectDashboardThread(snap, alice.ID)
					if row.State != want || row.GitHubCheckState != state || len(snap.Jobs) != 2 {
						t.Fatalf("want %s/%s, got %s/%s (%d jobs)", state, want, row.State, row.GitHubCheckState, len(snap.Jobs))
					}
				}
				assertState("waiting", restjobs.ThreadStateWorking)
				second := newPostgresRemoteWorkerHandler(t, s)
				second.config.GitHubReviewer = h.config.GitHubReviewer
				switch scenario {
				case "github wait":
					github.checks = "missing"
					h.pollGitHubChecks(ctx)
					assertState("waiting", restjobs.ThreadStateWorking)
					due := func() { _, err := db.Exec(`UPDATE factory_github_check_waits SET due=now()`); must(err) }
					github.checks = "offline"
					for i := 1; i <= 2; i++ {
						due()
						h.pollGitHubChecks(ctx)
						assertState("offline", restjobs.ThreadStateWorking)
						var seconds float64
						must(db.QueryRow(`SELECT extract(epoch from due-now()) FROM factory_github_check_waits`).Scan(&seconds))
						if seconds < float64(i*30-5) {
							t.Fatal(seconds)
						}
					}
					due()
					github.checks = "success"
					second.pollGitHubChecks(ctx)
					assertState("passed", restjobs.ThreadStateReview)
				case "github permission":
					github.checks = "permission"
					h.pollGitHubChecks(ctx)
					assertState("", restjobs.ThreadStateReview)
					if _, seen := h.checkWarnings.Load(restprovider.MissingCheckPermission("Checks")); !seen {
						t.Fatal("missing permission not reported")
					}
				case "github failure":
					github.checks = "failure"
					h.pollGitHubChecks(ctx)
					// The details are in TestPostgresGitHubCorrection.
					after, err := s.GetThread(id)
					must(err)
					if len(after.Jobs) != 3 || after.Steps[2].Kind != "build" {
						t.Fatal("a red check did not go back to the builder")
					}
				case "github moved":
					github.head = strings.Repeat("b", 40)
					h.pollGitHubChecks(ctx)
					assertState("stale", restjobs.ThreadStateNeedsYou)
				default:
					w, err := s.ClaimGitHubWait(ctx)
					must(err)
					second.pollGitHubChecks(ctx)
					if w == nil || github.checkReads != 0 {
						t.Fatal("double claim")
					}
					if scenario == "github back" {
						_, err = s.StartTicketStepsWithFeedback(id, "back", alice.ID, false, "builder", "tester", "Change the title", nil)
						must(err)
					} else {
						action := "skip"
						if scenario == "github take" {
							action = "take"
						}
						body := fmt.Sprintf(`{"agent":"",%s,"step":{"kind":"github","job_id":%q,"previous":"waiting","action":%q}}`, shownAssignment(snapshot), job, action)
						res := keyedRequest(h, http.MethodPut, "/v1/threads/"+id+"/agent", body, namedPrincipalToken(alice.ID), "")
						if res.Code != 200 {
							t.Fatalf("%d: %s", res.Code, res.Body.String())
						}
					}
					must(s.FinishGitHubWait(ctx, *w, &restjobs.GitHubChecks{State: "passed"}))
					if scenario == "github back" {
						after, err := s.GetThread(id)
						must(err)
						if len(after.Jobs) != 3 || after.ReviewDecision().Result != nil {
							t.Fatal("late result replaced send back")
						}
					} else {
						assertState("stopped", restjobs.ThreadStateStopped)
					}
				}
				return
			}
			h.pollGitHubChecks(t.Context())
			switch scenario {
			case "automatic update":
				h.recordSandboxedLocked("worker", true, false, nil)
				h.recordOfferLocked("worker", []restjobs.HarnessSelection{{Agent: "builder"}, {Agent: "tester"}}, []string{"widget"})
				h.keepWorkerLocked("worker", func(w *workerIsolation) { w.updatePR = true })
				github.base, github.baseSHA, github.comparison = "main", strings.Repeat("b", 40), `{"behind_by":1,"files":[{"status":"modified","filename":"map.ts"}]}`
				f := mergeFixture{handler: h, threadID: id}
				if res := teammateGet(t, h, "/v1/threads/"+id, alice); !strings.Contains(res.Body.String(), `"update":true`) || strings.Contains(res.Body.String(), `"can_merge":true`) {
					t.Fatal("the paired ticket must offer Update instead of Approve")
				}
				if res := f.merge(t, alice, false); res.Code != 409 || !strings.Contains(res.Body.String(), `"behind"`) {
					t.Fatalf("expected Update: %d %s", res.Code, res.Body.String())
				}
				_, _, _, err = s.AdmitThreadJobAs(id, "update", "alice", restjobs.Request{Repository: "widget", Agent: "builder", Task: "Update", UpdateOf: build.JobID})
				must(err)
				update := claim("builder")
				out.Commit = strings.Repeat("c", 40)
				_, err = s.BindRemotePublicationPolicy(update, restjobs.RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
				must(err)
				must(s.RecordRemotePublicationCommit(update, out.Commit))
				must(s.FinishRemotePublicationAttempt(update, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Updated"}, restjobs.RemotePublicationResult{Outcome: &out}))
				github.head, github.comparison = out.Commit, `{"behind_by":0}`
				updated, err := s.GetThread(id)
				must(err)
				if len(updated.Jobs) != 3 || len(updated.Steps) != 2 || !updated.Steps[1].Report.Stale || !updated.ReviewDecision().Restart {
					t.Fatal("Update must not start a step or reuse the old Check")
				}
				if res := f.merge(t, alice, false); res.Code != 409 || !strings.Contains(res.Body.String(), `"stale_check"`) {
					t.Fatalf("approved old Check: %d", res.Code)
				}
				_, _, _, err = s.AdmitThreadJobAs(id, "repeat", "alice", restjobs.Request{Repository: "widget", Task: "Check again"})
				must(err)
				must(s.FinishRemoteAttempt(claim("tester"), restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: reply}))
				h.pollGitHubChecks(t.Context())
			case "edited", "added":
				text := "Show subtitle"
				change := restjobs.CriterionChange{Text: &text}
				if scenario == "edited" {
					change.ID, change.Revision = lines[0].ID, lines[0].Revision
				}
				_, err := s.ChangeCriterionAs(id, "alice", false, change)
				must(err)
			case "refused":
				github.refuse = 405
			case "new commit", "merged with new commit":
				github.head = strings.Repeat("b", 40)
				github.merged = scenario == "merged with new commit"
			case "missing head":
				github.head = ""
			}
			f := mergeFixture{handler: h, threadID: id}
			res := f.merge(t, alice, false)
			snap, err := s.GetThread(id)
			must(err)
			if scenario == "refused" {
				if res.Code < 400 || snap.Thread.CompletedAt != nil || github.puts.Load() != 1 || res.Body.Len() == 0 {
					t.Fatalf("refusal: %d %s", res.Code, res.Body.String())
				}
				return
			}
			if scenario == "valid" || scenario == "checker question" || scenario == "automatic update" {
				if res.Code != 200 || snap.Thread.CompletedAt == nil || github.puts.Load() != 1 || github.shas[0] != out.Commit {
					t.Fatalf("expected one merge of the checked commit and completion: %d %s", res.Code, res.Body.String())
				}
				if retry := f.merge(t, alice, false); retry.Code != 200 || github.puts.Load() != 1 {
					t.Fatalf("retry: %d %s", retry.Code, retry.Body.String())
				}
				return
			}
			if snap.Thread.CompletedAt != nil || github.puts.Load() != 0 {
				t.Fatalf("stale check closed or merged the ticket: %d", res.Code)
			}
			wantMergeError(t, res, http.StatusConflict, "stale_check")
			_, err = s.StartTicketStepsWithFeedback(id, "retry", "alice", false, "builder", "tester", "Update the title", nil)
			must(err)
		})
	}
}

func TestTicketStepAnswerOnly(t *testing.T) {
	h := &Handler{}
	answer := &restjobs.VerificationEvidence{Reply: "No files needed"}
	snap := restjobs.ThreadSnapshot{
		Thread: restjobs.Thread{Submitter: "alice", Status: restjobs.ThreadStatusDone}, Jobs: []restjobs.Snapshot{{ID: "build", Status: restjobs.StatusSucceeded, Verification: answer}, {ID: "check", Status: restjobs.StatusSucceeded}},
		Steps: []restjobs.TicketStep{{JobID: "build", Kind: "build"}, {JobID: "check", Kind: "check", Report: &restjobs.CheckReport{Answer: "good"}}},
	}
	if !h.ticketReview(snap, alice).stale {
		t.Fatal("accepted an empty check")
	}
	snap.Steps[1].Report.Results = []restjobs.CriterionProof{{ID: "line", Proof: "Read the note", Passed: new(true)}}
	if !h.ticketReview(snap, alice).accept {
		t.Fatal("answer only")
	}
	answer.ChangesTruncated = true
	if !h.ticketReview(snap, alice).stale {
		t.Fatal("accepted a missing change as a plain answer")
	}
}

func TestTicketStepApproval(t *testing.T) {
	h, _ := ticketHandler(t)
	outcome := githubOutcome(strings.Repeat("a", 40))
	report := &restjobs.CheckReport{Answer: "good", Commit: outcome.Commit, Results: []restjobs.CriterionProof{{ID: "line", Proof: "Ran tests", Passed: new(true)}}}
	thread := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "build", Status: restjobs.StatusSucceeded, Provider: &outcome}, {ID: "check", Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{Reply: "Looks good"}}}, Steps: []restjobs.TicketStep{{JobID: "build", Kind: "build"}, {JobID: "check", Kind: "check", Report: report}}}
	if pr := h.ticketReview(thread, alice).pr; pr == nil || pr.ID != "build" {
		t.Fatal("check hid the original pull request")
	}
	if len(h.projectDashboardThread(thread, "alice").Steps) != 2 || len(h.projectDashboardThread(thread, "bob").Steps) != 0 {
		t.Fatal("report visibility")
	}
	report.Stale = true
	if !h.ticketReview(thread, alice).stale {
		t.Fatal("stale report offered for merge")
	}
}
