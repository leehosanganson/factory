package restapi

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// limitedTo runs the calls as the callers' connected agent with these limits.
func (w *leakWorld) limitedTo(agent ActingAgent, calls func()) {
	w.t.Helper()
	agent.ID, agent.Name = testAgent.ID, testAgent.Name
	w.agent = &agent
	defer func() { w.agent = nil }()
	calls()
}

// What a limited agent gets is written out, so a route that opens to agents stays closed to limited ones until someone
// decides about it here.
func TestLimitedAgentsHaveADecisionForEveryRoute(t *testing.T) {
	outsideOneProject := []string{
		"GET /v1/notifications", "GET /v1/digest", "POST /v1/project-groups", "PUT /v1/project-groups/{id}", "PUT /v1/project-folders/{alias}",
		"GET /v1/calendar", "POST /v1/events", "GET /v1/events/{id}", "PUT /v1/events/{id}", "DELETE /v1/events/{id}",
		"PUT /v1/events/{id}/occurrences/{date}", "DELETE /v1/events/{id}/occurrences/{date}", "GET /v1/schedules", "POST /v1/schedules",
		"GET /v1/schedules/{id}", "PATCH /v1/schedules/{id}", "DELETE /v1/schedules/{id}", "GET /v1/schedules/{id}/runs",
		"POST /v1/schedules/{id}/run", "POST /v1/folder/notebooks",
	}
	member := restserver.Principal{ID: "alice", Role: "submitter"}
	var closed []string
	open := map[string]bool{}
	for _, route := range routes {
		if route.agents == "" {
			continue
		}
		for _, method := range strings.Split(route.agents, ", ") {
			name := method + " " + route.path
			open[name] = true
			if (ActingAgent{MemoryOnly: true}).refusal(route.path, method, restserver.Principal{ID: "admin", Role: "operator"}) == "" {
				t.Errorf("an admin memory key can use %s", name)
			}
			if reads := (ActingAgent{ReadOnly: true}).refusal(route.path, method, member) == ""; reads != (method == http.MethodGet) {
				t.Errorf("an agent that may only read can use %s: %v", name, reads)
			}
			if (ActingAgent{Project: "p"}).refusal(route.path, method, member) != "" {
				closed = append(closed, name)
			}
			both := ActingAgent{ReadOnly: true, Project: "p"}
			if allowed := both.refusal(route.path, method, member) == ""; allowed != (method == http.MethodGet && !slices.Contains(outsideOneProject, name)) {
				t.Errorf("an agent that may only read one project can use %s: %v", name, allowed)
			}
			if (ActingAgent{}).refusal(route.path, method, member) != "" {
				t.Errorf("an agent without limits cannot use %s", name)
			}
			// An admin's reads look at no project access.
			if (ActingAgent{Project: "p"}).refusal(route.path, method, restserver.Principal{ID: "admin", Role: "operator"}) == "" {
				t.Errorf("an agent of one project uses %s as an admin", name)
			}
		}
	}
	slices.Sort(closed)
	slices.Sort(outsideOneProject)
	if !slices.Equal(closed, outsideOneProject) {
		t.Errorf("closed to an agent of one project:\n%q\nwant\n%q", closed, outsideOneProject)
	}
	for _, list := range []map[string]string{agentReadRoutes, agentProjectRoutes} {
		for path, methods := range list {
			for _, method := range strings.Split(methods, ", ") {
				if !open[method+" "+path] {
					t.Errorf("%s %s is not open to any agent", method, path)
				}
			}
		}
	}
}

// oneProject is a world with the project Plan, which holds widget and the open notebook, and with work in other
// projects. Everyone may open all of it, so only the limit of an agent keeps the rest from it.
func oneProject(t *testing.T) (w *leakWorld, plan string) {
	w = newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedNotebook()
	w.addLimitedWork()
	w.open["admin"], w.open["alice"] = w.open["bob"], w.open["bob"]
	w.must(bobHere, "PUT", "/v1/project-folders/widget", moveBody("", w.holdings[0].group))
	plan = w.group(adminHere, "Plan", "widget", openNotebook)
	return w, plan
}

func TestReadOnlyAgentChangesNothing(t *testing.T) {
	w, _ := oneProject(t)
	stored := w.stored()
	w.limitedTo(ActingAgent{ReadOnly: true}, func() {
		eachLeakCall(t, func(route route, method string, call leakCall) {
			if method == http.MethodGet || !route.agentTakes(method) {
				return
			}
			for _, caller := range []leakCaller{adminHere, bobHere} {
				for _, target := range w.targetsOf(route) {
					// The call names real things, so only the limit refuses it.
					answer := w.answer(caller, method, call.path, call.body, target.filled(), "widget", openNotebook)
					if caller == bobHere && strings.HasPrefix(route.path, "/v1/schedules") {
						// Only an admin's agent hears of schedules at all.
						if !strings.HasPrefix(answer, "404 ") {
							t.Errorf("%s: %s %s answers %s", caller, method, call.path, answer)
						}
						continue
					}
					if !strings.HasPrefix(answer, "403 ") || !strings.Contains(answer, "agent_not_allowed") {
						t.Errorf("%s: %s %s answers %s", caller, method, call.path, answer)
					}
				}
			}
		})
		if now := w.stored(); !reflect.DeepEqual(now, stored) {
			t.Errorf("an agent that may only read changed\n  %+v\n  to %+v", stored, now)
		}
		// It reads what its person may open, an admin's also what only an admin does.
		for _, path := range []string{"/v1/threads", "/v1/digest", "/v1/goals", groupsPath, "/v1/notifications", "/v1/people", "/v1/threads/" + w.targets[0].thread} {
			w.must(bobHere, "GET", path, "")
			w.must(adminHere, "GET", path, "")
		}
		w.must(adminHere, "GET", "/v1/schedules", "")
		assertError(t, w.ask(bobHere, "GET", "/v1/schedules", ""), http.StatusNotFound, "not_found")
	})
	bob := restserver.Principal{ID: "bob", Role: "submitter"}
	if _, err := w.handler.AgentTicket(t.Context(), bob, ActingAgent{ReadOnly: true}, w.targets[0].asset); !errors.Is(err, restjobs.ErrNotFound) {
		t.Errorf("it can put a result on a ticket: %v", err)
	}
}

// Everything outside the project of an agent answers exactly like what does not exist, though its person may open it.
func TestAgentOfOneProjectFindsNothingElse(t *testing.T) {
	w, plan := oneProject(t)
	// Even the holder's last editor is private outside the scope of this key.
	w.must(bobHere, "POST", "/v1/threads/"+w.targets[0].thread+"/comments", `{"body":"Checking the finish"}`)
	// A ticket of the project that points outside it.
	open := w.open["bob"].thread
	w.must(bobHere, "PUT", "/v1/threads/"+open+"/assets/"+w.targets[0].asset, "")
	if body := w.must(bobHere, "GET", "/v1/threads/"+open, "").Body.String(); !strings.Contains(body, leakMarker) {
		t.Fatalf("the ticket shows nothing of the other project, so this test shows nothing: %s", body)
	}
	var stored []any
	callers := []leakCaller{bobHere, aliceHere, adminHere}
	w.limitedTo(ActingAgent{Project: plan}, func() {
		for _, caller := range callers {
			hidden := w.ask(caller, "GET", "/v1/threads/"+w.targets[0].thread, "")
			if hidden.Code != http.StatusNotFound || strings.Contains(hidden.Body.String(), "updated_by") {
				t.Fatal("agent learned about an update outside its project")
			}
			for path, inside := range map[string]string{
				groupsPath: `"Plan"`, "/v1/threads": "", "/v1/threads?scope=project": "Open work", "/v1/threads?scope=project&limit=1": "Open work",
				"/v1/goals": "Open goal", "/v1/goals?project=widget": "Open goal", "/v1/people": `"bob"`, "/v1/folder/notebooks": openNotebook,
				"/v1/folder/notebooks/search?q=paint": "Open paint", "/v1/threads/" + open: "Open work", "/v1/threads/" + open + "/entries": "",
				"/v1/goals/" + w.open["bob"].goal: "Open goal", "/v1/folder/notebooks/" + openNotebook + "/pages/open.md": "# Open",
			} {
				if body := w.must(caller, "GET", path, "").Body.String(); strings.Contains(body, leakMarker) || strings.Contains(body, limitedNotebook) || !strings.Contains(body, inside) {
					t.Errorf("%s: GET %s answers %s, want %q and nothing of another project", caller, path, body, inside)
				}
			}
			// The Worker is asked only for the project's notebooks, so it cannot say that it left something out.
			if calls := w.worker.asked(""); calls[len(calls)-1] != `search_pages {"notebooks":["`+openNotebook+`","widget"],"q":"paint"}` {
				t.Errorf("%s: the search asks %s", caller, calls[len(calls)-1])
			}
		}
		stored = w.stored() // After the reads above, which ask the Worker.
		eachLeakCall(t, func(route route, method string, call leakCall) {
			if !listsMethod(agentProjectRoutes[route.path], method) {
				if route.agentTakes(method) {
					for _, caller := range callers {
						// It asks as an ordinary user, also for an admin, and such a user's agent hears of no schedules.
						want := "agent_not_allowed"
						if strings.HasPrefix(route.path, "/v1/schedules") {
							want = "not_found"
						}
						for _, target := range w.targetsOf(route) {
							if answer := w.answer(caller, method, call.path, call.body, target.filled(), "widget", openNotebook); !strings.Contains(answer, `"`+want+`"`) {
								t.Errorf("%s: %s %s on %s answers %s, want %s", caller, method, call.path, target.name, answer, want)
							}
						}
					}
				}
				return
			}
			for _, caller := range callers {
				for _, target := range w.targetsOf(route) {
					limited, missing := w.both(caller, method, call, target)
					if limited != missing || strings.Contains(limited, leakMarker) {
						t.Errorf("%s: %s %s %s on %s\n  answers  %s\n  not like %s", caller, method, call.path, call.body, target.name, limited, missing)
					}
					if strings.HasPrefix(limited, "2") && method != http.MethodGet {
						t.Errorf("%s: %s %s on %s answers %s", caller, method, call.path, target.name, limited)
					}
				}
			}
		})
		for _, caller := range callers {
			person := map[bool]restserver.Principal{true: {ID: "admin", Role: "operator"}, false: {ID: caller.id, Role: "submitter"}}[caller == adminHere]
			for _, id := range []string{w.targets[0].asset, "A-999999"} {
				if _, err := w.handler.AgentTicket(t.Context(), person, *w.agent, id); !errors.Is(err, restjobs.ErrNotFound) {
					t.Errorf("%s: a result can go on ticket %s: %v", caller, id, err)
				}
			}
			folders, err := w.handler.AgentFolders(person, *w.agent)
			if slices.Sort(folders); err != nil || !slices.Equal(folders, []string{openNotebook, "widget"}) && !slices.Equal(folders, []string{"widget"}) {
				t.Errorf("%s: folders %q, %v", caller, folders, err)
			}
		}
	})
	for i, now := range w.stored() {
		if !reflect.DeepEqual(now, stored[i]) {
			t.Errorf("a refused call changed\n  %+v\n  to %+v", stored[i], now)
		}
	}
}

// Within its project the agent works as any other, and what it makes there stays there.
func TestAgentOfOneProjectWorksInIt(t *testing.T) {
	w, plan := oneProject(t)
	w.limitedTo(ActingAgent{Project: plan}, func() {
		for _, caller := range []leakCaller{bobHere, adminHere} {
			goal := w.created(caller, "/v1/goals", `{"project":"widget","name":"Ship"}`)
			tooLong := strings.Repeat("x", 1001)
			refused := w.ask(caller, "PUT", "/v1/goals/"+goal, `{"description":"`+tooLong+`"}`)
			assertError(t, refused, http.StatusBadRequest, "invalid_request")
			if !strings.Contains(refused.Body.String(), "1,000 characters") || strings.Contains(w.must(caller, "GET", "/v1/goals/"+goal, "").Body.String(), "xxx") {
				t.Fatal("a connected agent must see the limit without saving shortened text")
			}
			ticket := w.created(caller, "/v1/threads", `{"repository":"widget","task":"Paint","start":false}`)
			path := "/v1/threads/" + ticket
			w.must(caller, "PUT", path+"/goal", `{"goal_id":"`+goal+`"}`)
			w.must(caller, "PUT", path+"/priority", `{"priority":"high"}`)
			w.must(caller, "POST", path+"/comments", `{"body":"Done"}`)
			assertError(t, w.ask(caller, "PUT", path+"/goal", `{"goal_id":"`+w.holdings[0].goal+`"}`), http.StatusNotFound, "not_found")
			if body := w.must(caller, "GET", path, "").Body.String(); !strings.Contains(body, goal) || !strings.Contains(body, `"via":"Claude"`) {
				t.Errorf("%s: the ticket is %s", caller, body)
			}
			w.must(caller, "POST", path+"/complete", "")
		}
		// It changes no more than its person would as a member, so an admin's agent leaves the tickets of others alone.
		assertError(t, w.ask(adminHere, "PUT", "/v1/threads/"+w.open["bob"].thread+"/priority", `{"priority":"low"}`), http.StatusNotFound, "not_found")
	})
	w.limitedTo(ActingAgent{Project: plan, ReadOnly: true}, func() {
		w.must(bobHere, "GET", "/v1/threads/"+w.open["bob"].thread, "")
		assertError(t, w.ask(bobHere, "PUT", "/v1/threads/"+w.open["bob"].thread+"/priority", `{"priority":"low"}`), http.StatusForbidden, "agent_not_allowed")
	})
}

// The limit follows the project: its name does not matter, a folder that leaves it is gone at once, and when the project
// goes nothing takes its place.
func TestAgentOfOneProjectFollowsTheProject(t *testing.T) {
	gone := func(t *testing.T, w *leakWorld, callers ...leakCaller) {
		t.Helper()
		for _, caller := range callers {
			for _, path := range []string{groupsPath, "/v1/threads", "/v1/goals", "/v1/people", "/v1/folder/notebooks", "/v1/threads/" + w.open["bob"].thread, "/v1/threads/" + unknownID} {
				answer := w.ask(caller, "GET", path, "")
				assertError(t, answer, http.StatusForbidden, "project_unavailable")
				if strings.Contains(answer.Body.String(), "Plan") {
					t.Errorf("%s: %s names the project: %s", caller, path, answer.Body)
				}
			}
			assertError(t, w.ask(caller, "POST", "/v1/threads", `{"repository":"widget","task":"Paint","start":false}`), http.StatusForbidden, "project_unavailable")
			if titles, err := w.handler.ProjectGroupTitles(t.Context(), restserver.Principal{ID: caller.id, Role: "submitter"}); caller != adminHere && (err != nil || slices.Contains(slices.Collect(maps.Values(titles)), "Plan")) {
				t.Errorf("%s: titles %v, %v", caller, titles, err)
			}
		}
	}
	setup := func(t *testing.T) (*leakWorld, string) {
		w := newLeakWorld(t)
		w.addOpenWork()
		w.open["admin"] = w.open["bob"]
		return w, w.group(adminHere, "Plan", limitedProject, "widget")
	}
	t.Run("renamed", func(t *testing.T) {
		w, plan := setup(t)
		w.must(adminHere, "PUT", groupsPath+"/"+plan, `{"name":"Spring","revision":1}`)
		w.limitedTo(ActingAgent{Project: plan}, func() {
			if body := w.must(bobHere, "GET", groupsPath, "").Body.String(); !strings.Contains(body, `"Spring"`) {
				t.Errorf("projects %s", body)
			}
			w.must(bobHere, "GET", "/v1/threads/"+w.open["bob"].thread, "")
		})
	})
	t.Run("a folder leaves", func(t *testing.T) {
		w, plan := setup(t)
		w.must(adminHere, "PUT", "/v1/project-folders/widget", moveBody("", plan))
		w.limitedTo(ActingAgent{Project: plan}, func() {
			for _, caller := range []leakCaller{bobHere, adminHere} {
				assertError(t, w.ask(caller, "GET", "/v1/threads/"+w.open["bob"].thread, ""), http.StatusNotFound, "not_found")
				if body := w.must(caller, "GET", "/v1/threads?scope=project", "").Body.String(); strings.Contains(body, "Open work") {
					t.Errorf("%s still sees the folder: %s", caller, body)
				}
			}
		})
	})
	t.Run("deleted", func(t *testing.T) {
		w, plan := setup(t)
		w.must(adminHere, "DELETE", groupsPath+"/"+plan, "")
		w.limitedTo(ActingAgent{Project: plan}, func() { gone(t, w, bobHere, adminHere) })
	})
	t.Run("the person loses it", func(t *testing.T) {
		w, plan := setup(t)
		w.addNotebooks()
		w.limit("alice")
		w.limitedTo(ActingAgent{Project: plan}, func() {
			gone(t, w, bobHere)
			for _, caller := range []leakCaller{aliceHere, adminHere} {
				w.must(caller, "GET", "/v1/threads/"+w.open["bob"].thread, "")
				// Only who may open a folder of the project is named. widget is open to everyone.
				if body := w.must(caller, "GET", "/v1/people", "").Body.String(); !strings.Contains(body, `"dana"`) {
					t.Errorf("people %s", body)
				}
			}
		})
		w.must(adminHere, "PUT", "/v1/project-folders/widget", moveBody("", plan))
		w.limitedTo(ActingAgent{Project: plan}, func() {
			for _, caller := range []leakCaller{aliceHere, adminHere} {
				if body := w.must(caller, "GET", "/v1/people", "").Body.String(); strings.Contains(body, `"dana"`) || !strings.Contains(body, `"alice"`) || !strings.Contains(body, `"admin"`) {
					t.Errorf("people of a limited project: %s", body)
				}
			}
		})
	})
	t.Run("the projects cannot be read", func(t *testing.T) {
		w, plan := setup(t)
		w.store.failGroups.Store(true)
		w.limitedTo(ActingAgent{Project: plan}, func() {
			for _, caller := range []leakCaller{bobHere, adminHere} {
				for _, path := range []string{groupsPath, "/v1/threads", "/v1/goals", "/v1/people", "/v1/folder/notebooks"} {
					if answer := w.ask(caller, "GET", path, ""); answer.Code != http.StatusServiceUnavailable {
						t.Errorf("%s: %s answers %d %s", caller, path, answer.Code, answer.Body)
					}
				}
			}
			if _, err := w.handler.AgentFolders(restserver.Principal{ID: "bob", Role: "submitter"}, *w.agent); err == nil {
				t.Error("the folders are listed without the projects")
			}
		})
	})
	t.Run("a project without folders", func(t *testing.T) {
		w := newLeakWorld(t)
		w.addOpenWork()
		empty := w.group(bobHere, "Later")
		w.limitedTo(ActingAgent{Project: empty}, func() {
			var page struct{ Threads []json.RawMessage }
			w.check(json.Unmarshal(w.must(bobHere, "GET", "/v1/threads?scope=project", "").Body.Bytes(), &page))
			if len(page.Threads) != 0 {
				t.Errorf("tickets %s", page.Threads)
			}
			assertError(t, w.ask(bobHere, "GET", "/v1/threads/"+w.open["bob"].thread, ""), http.StatusNotFound, "not_found")
		})
	})
}

func TestPostgresLimitedAgents(t *testing.T) {
	for name, test := range map[string]func(*testing.T){
		"read only": TestReadOnlyAgentChangesNothing, "one project": TestAgentOfOneProjectFindsNothingElse,
		"work": TestAgentOfOneProjectWorksInIt, "changes": TestAgentOfOneProjectFollowsTheProject,
	} {
		t.Run(name, test)
	}
}
