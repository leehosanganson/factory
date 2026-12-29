package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const agentPlan = `{"assignee_kind":"agent","assignee":"pi"}`

func planPost(t *testing.T, h http.Handler, path, body, key string, want int) string {
	t.Helper()
	res := keyedRequest(h, "POST", path, body, namedPrincipalToken("alice"), key)
	if res.Code != want {
		t.Fatalf("%s: %d %s", path, res.Code, res.Body)
	}
	return res.Body.String()
}

// Memory has no persistent project restrictions. Give it the same restricted follow-up as SQL.
type planAccessMemory struct{ *restjobs.LocalManager }

func (planAccessMemory) ProjectAccess(context.Context) (restjobs.ProjectAccessState, error) {
	return restjobs.ProjectAccessState{Projects: map[string]restjobs.ProjectAccess{"widget": {}, "private": {Limited: true, Members: []string{"alice"}}}}, nil
}

func TestGoalPlanAccess(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		testGoalPlanAccess(t, planAccessMemory{newTestManager(t, managerConfig(8, 16, 8))})
	})
	t.Run("sqlite", func(t *testing.T) {
		s, _ := newSQLiteWebhookHandler(t, 2048, 1024)
		defer s.CloseStore()
		testGoalPlanAccess(t, s)
	})
}

func TestPostgresGoalPlanAccess(t *testing.T) {
	s, _ := newPostgresRemoteWorkerHTTPFixture(t)
	testGoalPlanAccess(t, s)
}

func testGoalPlanAccess(t *testing.T, store approvalStore) {
	h := newPrincipalTestHandlerWithPeople(t, store, ownerTestPeople, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "reader", Role: "submitter", Enabled: true})
	goal := createGoalForTest(t, h, namedPrincipalToken("alice"), `{"project":"widget","name":"Menu"}`)
	goals := store.(restjobs.GoalStore)
	for _, task := range []string{"Shared\nDetails", "Owner only", "Restricted\nDetails"} {
		s, _, err := store.CreateTicketAs(strings.Fields(task)[0], "alice", restjobs.Ticket{Repository: "widget", Task: task})
		if err != nil {
			t.Fatal(err)
		}
		if err := goals.SetThreadGoal("alice", s.Thread.ID, goal.ID, "widget", false); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(task, "Restricted") {
			addPrivateFollowup(t, store, s.Thread.ID, task)
		}
	}
	path := "/v1/goals/" + goal.ID
	planPost(t, h, path+"/plan", `{"assignee_kind":"person","assignee":"bob"}`, "person", 200)
	id, err := goals.OpenPlan(goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	if task := plan.Thread.Task; !strings.Contains(task, "- Shared") || strings.Contains(task, "Owner only") || strings.Contains(task, "Restricted") {
		t.Errorf("plan task: %q", task)
	}
	checkHidden := func(reader string) {
		t.Helper()
		for url, want := range map[string]string{path: `"plan":null`, "/v1/goals": `"plan_state":"none"`} {
			r := principalRequest(h, "GET", url, "", namedPrincipalToken(reader))
			if r.Code != 200 || !strings.Contains(r.Body.String(), want) || !strings.Contains(r.Body.String(), goal.ID) || strings.Contains(r.Body.String(), id) {
				t.Errorf("%s: %d %s", url, r.Code, r.Body)
			}
		}
	}
	checkHidden("reader")
	addPrivateFollowup(t, store, id, "Plan")
	if _, memory := store.(planAccessMemory); !memory {
		if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "private", Limited: true, Members: []string{"alice"}, ChangedBy: "admin"}); err != nil {
			t.Fatal(err)
		}
	}
	checkHidden("bob")
}

func addPrivateFollowup(t *testing.T, store restjobs.ThreadStore, id, task string) {
	t.Helper()
	for _, project := range []string{"widget", "private"} {
		if _, _, _, err := store.AdmitThreadJobAs(id, project, "alice", restjobs.Request{Repository: project, Task: task}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGoalListFollowsPlanningTicket(t *testing.T) {
	h, manager := goalTestHandler(t)
	h.config.People = ownerTestPeople
	alice := namedPrincipalToken("alice")
	goal := createGoalForTest(t, h, alice, goalTestBody)
	path := "/v1/goals/" + goal.ID
	planPost(t, h, path+"/plan", `{"assignee_kind":"person","assignee":"bob"}`, "person", 200)
	id, err := manager.OpenPlan(goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	check := func(state string) {
		t.Helper()
		list := principalRequest(h, "GET", "/v1/goals", "", alice)
		if !strings.Contains(list.Body.String(), `"plan_state":"`+state+`"`) {
			t.Fatalf("want %s, got %s", state, list.Body)
		}
	}
	check("todo")
	if _, _, _, err := manager.AdmitThreadJobAs(id, "start", "alice", restjobs.Request{Repository: "widget", Task: "Plan"}); err != nil {
		t.Fatal(err)
	}
	checkReader := func() {
		t.Helper()
		for url, want := range map[string]string{path: `"state":"assigned"`, "/v1/goals": `"plan_state":"assigned"`} {
			r := principalRequest(h, "GET", url, "", namedPrincipalToken("admin"))
			if r.Code != 200 || !strings.Contains(r.Body.String(), want) || strings.Contains(r.Body.String(), "queued") {
				t.Errorf("%s: %d %s", url, r.Code, r.Body)
			}
		}
	}
	check("queued")
	checkReader()
	claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	check("working")
	checkReader()
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusFailed); err != nil {
		t.Fatal(err)
	}
	check("failed")
}

func TestGoalPlanPerson(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, m := goalTestHandler(t)
			var store restjobs.ThreadStore = m
			if backend == "sqlite" {
				s, _ := newSQLiteWebhookHandler(t, 2048, 1024)
				defer s.CloseStore()
				store = s
				h = newPrincipalTestHandler(t, s, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
			}
			h.config.People = ownerTestPeople
			goal := createGoalForTest(t, h, namedPrincipalToken("alice"), `{"project":"widget","name":"Menu","description":"Lunch","due_date":"2028-01-02"}`)
			path := "/v1/goals/" + goal.ID
			if !strings.Contains(planPost(t, h, path+"/plan", agentPlan, "agent", 409), "agent_unavailable") {
				t.Fatal("no worker")
			}
			const person = `{"assignee_kind":"person","assignee":"bob"}`
			planPost(t, h, path+"/plan", person, "", 400)
			planPost(t, h, path+"/plan", person, "person", 200)
			planPost(t, h, path+"/plan", person, "person", 200)
			if !strings.Contains(planPost(t, h, path+"/plan", person, "other", 409), "plan_running") {
				t.Fatal("second plan")
			}
			r := principalRequest(h, "GET", path, "", namedPrincipalToken("alice"))
			var out struct {
				Plan struct {
					ID string `json:"thread_id"`
				}
				Progress goalProgress
			}
			if json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Progress.Total != 0 || !strings.Contains(r.Body.String(), `"can_plan_with_agents":false`) {
				t.Fatal(r.Body)
			}
			if r := principalRequest(h, "PUT", "/v1/threads/"+out.Plan.ID+"/goal", `{"goal_id":null}`, namedPrincipalToken("alice")); r.Code != 409 {
				t.Fatal(r.Code, r.Body)
			}
			s, err := store.GetThread(out.Plan.ID)
			if err != nil || s.Thread.Owner != "bob" || !strings.HasPrefix(s.Thread.Task, "Plan: Menu") || !strings.Contains(s.Thread.Task, "Lunch") || !strings.Contains(s.Thread.Task, "2028-01-02") || len(s.Jobs) != 0 {
				t.Fatal(s, err)
			}
		})
	}
}

func (test *handInTest) startPlan() (string, postgresHTTPWorkerClaim, string) {
	test.Helper()
	test.h.key = newPrincipalTestHandler(test.T, test.store, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true}).key
	goal := createGoalForTest(test.T, test.h, namedPrincipalToken("alice"), `{"project":"widget","name":"Launch","owner":"bob"}`)
	path := "/v1/goals/" + goal.ID
	planPost(test.T, test.h, path+"/plan", agentPlan, "offline", 409)
	r := remoteRequest(test.h, "/v1/worker/claims", `{"claim_id":"ready","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true`+handInWorker+"}", remoteTestSecret)
	if r.Code != 204 {
		test.Fatal(r.Code)
	}
	planPost(test.T, test.h, path+"/plan", agentPlan, "first", 200)
	planPost(test.T, test.h, path+"/plan", agentPlan, "first", 200)
	claim, body := test.claim(handInWorker)
	if !strings.Contains(body, "suggestions") {
		test.Fatal("agent was not told about suggestions")
	}
	id, err := test.store.JobThreadID(test.Context(), claim.Job.ID)
	if err != nil || id == "" {
		test.Fatal(err)
	}
	return path, claim, id
}

// A project made a moment ago has not reached the Worker yet, so its plan waits like any other ticket.
func TestPostgresGoalPlanWaitsForProjectToReachWorker(t *testing.T) {
	test := newHandInTest(t)
	goal := createGoalForTest(t, test.h, namedPrincipalToken("alice"), `{"project":"widget","name":"Menu"}`)
	test.h.config.RepositoryAliases["other"] = struct{}{}
	r := remoteRequest(test.h, "/v1/worker/claims", `{"claim_id":"elsewhere","worker_id":"http-worker","boot_id":"http-boot","repositories":["other"],"ready_agents":["pi"],"thread_sessions":true`+handInWorker+"}", remoteTestSecret)
	if r.Code != 204 {
		t.Fatal(r.Code)
	}
	planPost(t, test.h, "/v1/goals/"+goal.ID+"/plan", agentPlan, "agent", 200)
}

func TestPostgresGoalPlanRequiresHandIn(t *testing.T) {
	test := newHandInTest(t)
	path, claim, id := test.startPlan()
	test.finished(claim, ticket("idea.md", "Publish"))
	planPost(t, test.h, path+"/plan/send-back", sendBackBody(id), "again", 200)
	r := remoteRequest(test.h, "/v1/worker/claims", `{"claim_id":"older","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true}`, remoteTestSecret)
	if r.Code != 204 {
		t.Fatalf("worker without hand-in: %d", r.Code)
	}
	_, body := test.claimAs("capable", handInWorker)
	if !strings.Contains(body, `"hand_in":true`) {
		t.Fatal("missing hand-in")
	}
}

func sendBackBody(id string) string {
	return fmt.Sprintf(`{"plan_id":%q,"comment":"More"}`, id)
}

func TestPostgresGoalPlanSendBack(t *testing.T) {
	test := newHandInTest(t)
	path, claim, id := test.startPlan()
	send := path + "/plan/send-back"
	body := sendBackBody(id)
	planPost(t, test.h, send, `{"comment":"More"}`, "missing", 400)
	planPost(t, test.h, send, body, "busy", 409)
	test.finished(claim, ticket("first.md", "First"))
	planPost(t, test.h, send, body, "busy", 200)
	planPost(t, test.h, send, body, "busy", 200)
	planPost(t, test.h, send, body, "queued", 409)
	next, _ := test.claimAs("next", handInWorker)
	test.finished(next, ticket("second.md", "Second"))
	if _, err := test.store.CompleteThreadAs(id, "alice", false); err != nil {
		t.Fatal(err)
	}
	planPost(t, test.h, send, body, "busy", 409)
	planPost(t, test.h, path+"/plan", agentPlan, "replacement", 200)
	replacement, _ := test.claimAs("replacement", handInWorker)
	test.finished(replacement, ticket("third.md", "Third"))
	if !strings.Contains(planPost(t, test.h, send, body, "busy", 409), "plan_changed") {
		t.Fatal("retry did not report the replacement plan")
	}
	other, err := test.store.JobThreadID(t.Context(), replacement.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := test.store.GetThread(other); err != nil || len(s.Jobs) != 1 {
		t.Fatal("retry started work", err)
	}
}

func TestPostgresGoalPlanMentionOnlyAnswers(t *testing.T) {
	test := newHandInTest(t)
	_, claim, id := test.startPlan()
	test.finished(claim, ticket("idea.md", "First"))
	entry, err := test.store.AddComment(t.Context(), restjobs.Comment{
		ThreadID: id, Key: "mention", Author: "bob", Body: "@pi why?",
		Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi", Name: "Product"}}},
		Reply:     &restjobs.ReplyPolicy{Repository: "widget", ReadyAgents: []string{"pi"}},
	})
	if err != nil || len(entry.SkippedReplies) != 0 {
		t.Fatal(err, entry.SkippedReplies)
	}
	reply, body := test.claimAs("reply", handInWorker)
	if !strings.Contains(body, `"reply":true`) || strings.Contains(body, `"hand_in":true`) || strings.Contains(body, "your hand-in folder") {
		t.Fatal("expected an answer without a hand-in folder")
	}
	if code, _ := test.finish(reply, "succeeded", ticket("extra.md", "Extra")); code != 400 {
		t.Fatalf("unexpected hand-in: %d", code)
	}
}

func TestPostgresGoalPlanQueueFull(t *testing.T) {
	test := newHandInTest(t)
	goal := createGoalForTest(t, test.h, namedPrincipalToken("alice"), `{"project":"widget","name":"Launch"}`)
	path := "/v1/goals/" + goal.ID + "/plan"
	r := remoteRequest(test.h, "/v1/worker/claims", `{"claim_id":"ready","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true`+handInWorker+"}", remoteTestSecret)
	if r.Code != 204 {
		t.Fatal(r.Code)
	}
	for i := range 6 { // Four queued plus two worker slots.
		if _, _, err := test.store.AdmitAs(fmt.Sprintf("fill-%d", i), "alice", restjobs.Request{Repository: "widget", Task: "Fill queue"}); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(planPost(t, test.h, path, agentPlan, "full", 503), "queue_full") || len(test.tickets("")) != 0 {
		t.Fatal("failed plan left a ticket")
	}
	planPost(t, test.h, path, `{"assignee_kind":"person","assignee":"bob"}`, "replacement", 200)
}

func TestPostgresGoalPlan(t *testing.T) {
	test := newHandInTest(t)
	path, claim, id := test.startPlan()
	test.finished(claim, give("", "Product", "# Publish\n\nPrivate draft"), give(test.h.ticketAssetID(id), "Product", "Do it now"), ticket("Secret.md", "Bad\x01title"), ticket("large.md", strings.Repeat("A", 1022)+"\nX"), handedIn()[0])
	if len(test.tickets(id)) != 0 || len(test.notes.pages) != 1 {
		t.Fatal("proposal created a ticket or lost note")
	}
	s, _ := test.store.GetThread(id)
	if len(s.Jobs) != 1 {
		t.Fatal("assignment started work")
	}
	get := func(who, path string) string {
		return principalRequest(test.h, "GET", path, "", namedPrincipalToken(who)).Body.String()
	}
	var detail struct {
		Proposals []struct {
			ID, Title, Body string
			Suggested       string `json:"suggested_assignee"`
		}
	}
	entries := get("bob", "/v1/threads/"+id+"/entries")
	if !strings.Contains(entries, "Suggested 1 ticket.") || !strings.Contains(entries, "Not made:") || strings.Contains(entries, "Publish") || strings.Contains(entries, "Secret") {
		t.Fatal(entries)
	}
	data := get("alice", path)
	if json.Unmarshal([]byte(data), &detail) != nil || len(detail.Proposals) != 1 || detail.Proposals[0].Title != "Publish" || detail.Proposals[0].Body != "Private draft" || detail.Proposals[0].Suggested != "pi" {
		t.Fatal(data)
	}
	if strings.Contains(get("bob", path), "Private draft") || !strings.Contains(get("bob", "/v1/goals"), `"proposals":0`) || !strings.Contains(get("alice", "/v1/goals"), `"plan_state":"review"`) {
		t.Fatal("wrong visibility or plan state")
	}
	body := fmt.Sprintf(`{"ids":[%q]}`, detail.Proposals[0].ID)
	planPost(t, test.h, path+"/proposals/dismiss", body, "", 200)
	if strings.Contains(get("alice", path), "Private draft") {
		t.Fatal("not dismissed")
	}
	planPost(t, test.h, path+"/proposals/restore", body, "", 200)
	if !strings.Contains(get("alice", path), `"can_send_back":true`) || !strings.Contains(get("admin", path), `"can_send_back":false`) {
		t.Fatal("wrong people can send the plan back")
	}
	planPost(t, test.h, path+"/plan/send-back", sendBackBody(id), "", 400)
	planPost(t, test.h, path+"/plan/send-back", sendBackBody(id), "more", 200)
	next, _ := test.claimAs("again", handInWorker)
	test.finished(next, ticket("more.md", "More work"))
	planPost(t, test.h, path+"/plan/send-back", sendBackBody(id), "more", 200)
	if s, err := test.store.GetThread(id); err != nil || len(s.Jobs) != 2 {
		t.Fatal("retry started another job", err)
	}
	if !strings.Contains(get("alice", "/v1/goals"), `"proposals":2`) {
		t.Fatal(get("alice", path))
	}
	answers := make(chan string, 2)
	for _, who := range []string{"alice", "admin"} {
		go func() {
			r := keyedRequest(test.h, "POST", path+"/proposals/accept", body, namedPrincipalToken(who), who)
			answers <- r.Body.String()
		}()
	}
	a, b := <-answers, <-answers
	test.restart()
	duplicate := fmt.Sprintf(`{"ids":[%[1]q,%[1]q]}`, detail.Proposals[0].ID)
	retry := planPost(t, test.h, path+"/proposals/accept", duplicate, "alice", 200)
	if strings.Count(retry, `"proposal_id"`) != 1 {
		t.Fatal(retry)
	}
	planPost(t, test.h, path+"/proposals/accept", `{"ids":["different"]}`, "alice", 409)
	made := test.tickets(id)
	if a != b || a != retry || len(made) != 1 || !strings.Contains(a, made[0].Thread.ID) || !strings.Contains(a, `"asset_id":"A-`) || !strings.Contains(a, test.h.ticketAssetID(made[0].Thread.ID)) || made[0].Thread.Via != "Product" || made[0].Thread.Owner != made[0].Thread.Submitter || made[0].Thread.Agent != "" || len(made[0].Jobs) != 0 {
		t.Fatal(a, b, retry, made)
	}
	// After restart Alice can only see the new ticket if she won the race.
	want := `"todo":0`
	if made[0].Thread.Submitter == "alice" {
		want = `"todo":1`
	}
	if got := get("alice", path); !strings.Contains(got, want) {
		t.Fatalf("want %s, got %s", want, got)
	}
}

func TestPostgresGoalPlanFixedGoal(t *testing.T) {
	test := newHandInTest(t)
	path, claim, id := test.startPlan()
	alice := namedPrincipalToken("alice")
	other := createGoalForTest(t, test.h, alice, `{"project":"widget","name":"Other"}`)
	for _, body := range []string{`{"goal_id":null}`, fmt.Sprintf(`{"goal_id":%q}`, other.ID)} {
		r := principalRequest(test.h, "PUT", "/v1/threads/"+id+"/goal", body, alice)
		if r.Code != 409 || !strings.Contains(r.Body.String(), "A planning ticket must stay with its goal.") {
			t.Fatal(r.Code, r.Body)
		}
	}
	planPost(t, test.h, path+"/plan", agentPlan, "second", 409)
	test.finished(claim, ticket("idea.md", "Publish"))
	if r := principalRequest(test.h, "GET", path, "", alice); !strings.Contains(r.Body.String(), "Publish") {
		t.Fatal(r.Body)
	}
}

func TestPostgresGoalPlanCompletedProposals(t *testing.T) {
	test := newHandInTest(t)
	path, claim, id := test.startPlan()
	test.finished(claim, ticket("idea.md", "Publish"))
	if _, err := test.store.CompleteThreadAs(id, "alice", false); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"ids":["%s:0"]}`, claim.Job.ID)
	dismiss := path + "/proposals/dismiss"
	if r := keyedRequest(test.h, "POST", dismiss, body, namedPrincipalToken("bob"), ""); r.Code != 404 {
		t.Fatal(r.Code, r.Body)
	}
	planPost(t, test.h, dismiss, body, "", 200)
	planPost(t, test.h, dismiss, body, "", 404)
	planPost(t, test.h, path+"/plan", agentPlan, "replacement", 200)
	planPost(t, test.h, path+"/proposals/restore", body, "", 200)
	if r := principalRequest(test.h, "GET", path, "", namedPrincipalToken("alice")); !strings.Contains(r.Body.String(), "Publish") {
		t.Fatal(r.Body)
	}
}

func TestPostgresGoalPlanLostAccess(t *testing.T) {
	for _, change := range []string{"close", "delete", "revoke"} {
		t.Run(change, func(t *testing.T) {
			test := newHandInTest(t)
			path, claim, id := test.startPlan()
			alice := namedPrincipalToken("alice")
			test.finished(claim, ticket("first.md", "Publish"))
			var detail struct{ Proposals []restjobs.GoalProposal }
			response := principalRequest(test.h, "GET", path, "", alice)
			if json.Unmarshal(response.Body.Bytes(), &detail) != nil || len(detail.Proposals) != 1 {
				t.Fatal(response.Body)
			}
			planPost(t, test.h, path+"/plan/send-back", sendBackBody(id), "another", 200)
			claim, _ = test.claimAs("second", handInWorker)
			switch change {
			case "close":
				if r := principalRequest(test.h, "PUT", path, `{"closed":true}`, alice); r.Code != 200 {
					t.Fatal(r.Body)
				}
			case "delete":
				if r := principalRequest(test.h, "DELETE", path, "", alice); r.Code != 204 {
					t.Fatal(r.Body)
				}
			case "revoke":
				if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}); err != nil {
					t.Fatal(err)
				}
			}
			answer := test.finished(claim, give("", "Product", "Publish"))
			if len(test.tickets(id)) != 0 || !strings.Contains(answer, "Not made") {
				t.Fatal(answer)
			}
			status := 404
			if change == "close" {
				status = 409
			}
			planPost(t, test.h, path+"/proposals/accept", fmt.Sprintf(`{"ids":[%q]}`, detail.Proposals[0].ID), "accept", status)
			if len(test.tickets(id)) != 0 {
				t.Fatal("accepted a proposal after access was lost")
			}
		})
	}
}
