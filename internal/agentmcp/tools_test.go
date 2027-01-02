package agentmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type apiCall struct {
	query url.Values
	body  string
}

// fakeAPI answers the calls of the tools and writes them down.
type fakeAPI struct {
	t       *testing.T
	answers map[string]func(apiCall) (int, string)
	calls   []string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	api := &fakeAPI{t: t, answers: map[string]func(apiCall) (int, string){}}
	api.on("GET /v1/people", 200, `{"people":[{"id":"p1","name":"Dana"},{"id":"p2","name":"Sam"},{"id":"p3","name":"sam"}]}`)
	api.on("GET /v1/project-groups", 200, `{"projects":[{"id":"g1","name":"Shop","picture":"shop","main":"till","folders":["till","web"],"revision":4},{"id":"g2","name":"Home","main":null,"folders":[],"revision":1}]}`)
	return api
}

func (f *fakeAPI) on(call string, status int, answer string) {
	f.answers[call] = func(apiCall) (int, string) { return status, answer }
}

func (f *fakeAPI) factory() Factory {
	return Factory{
		Person: "p1", Address: "https://factory.example/ui",
		Agents:  []Agent{{Name: "pi", Label: "Pi", Ready: true}},
		Folders: func() ([]string, error) { return []string{"till", "web", "shed"}, nil },
		Call: func(_ context.Context, method, path string, query url.Values, body any, revision int64) (int, []byte) {
			sent := ""
			if body != nil {
				sent = string(encode(body))
			}
			call := strings.TrimSpace(method + " " + path + " " + sent)
			if revision > 0 {
				call += fmt.Sprintf(" at %d", revision)
			}
			f.calls = append(f.calls, call)
			answer, found := f.answers[method+" "+path]
			if !found {
				f.t.Errorf("unexpected call %s %s %s", method, path, sent)
				return 500, nil
			}
			status, text := answer(apiCall{query, sent})
			return status, []byte(text)
		},
	}
}

func (f *fakeAPI) use(factory Factory, name, arguments string) (string, bool) {
	f.t.Helper()
	f.calls = nil
	return toolsByName[name].call(context.Background(), factory, json.RawMessage(arguments))
}

func (f *fakeAPI) want(name, arguments, want string) {
	f.t.Helper()
	if text, failed := f.use(f.factory(), name, arguments); failed || text != want {
		f.t.Errorf("%s %s\n got %v %s\nwant %s", name, arguments, failed, text, want)
	}
}

func (f *fakeAPI) refused(name, arguments, part string) {
	f.t.Helper()
	if text, failed := f.use(f.factory(), name, arguments); !failed || !strings.Contains(text, part) {
		f.t.Errorf("%s %s = %v %s, want a refusal with %q", name, arguments, failed, text, part)
	}
}

func (f *fakeAPI) called(want ...string) {
	f.t.Helper()
	if !slices.Equal(f.calls, want) {
		f.t.Errorf("calls\n got %s\nwant %s", strings.Join(f.calls, "\n     "), strings.Join(want, "\n     "))
	}
}

func TestArguments(t *testing.T) {
	api := newFakeAPI(t)
	api.refused("create_ticket", `{"folder":"till"}`, `"text" is needed`)
	api.refused("create_ticket", `{"folder":"till","text":"x","approve":true}`, "approve")
	api.refused("list_tickets", `{"limit":"ten"}`, `"limit" has the wrong type`)
	api.refused("list_tickets", `{"limit":101}`, "1 to 100")
	api.refused("list_tickets", `{"state":"open"}`, "needs_you")
	api.refused("get_ticket", `{"id":"../people"}`, "is not a ticket id")
	api.refused("get_ticket", `{"id":".."}`, "is not a ticket id")
	api.refused("complete_ticket", `{"id":"a/b"}`, "is not a ticket id")
	api.refused("comment_on_ticket", `{"id":"a?b","text":"x"}`, "is not a ticket id")
	api.refused("stop_run", `{"id":"a b"}`, "is not a ticket id")
	api.refused("read_page", `{"notebook":"..","page":"a.md"}`, "is not a notebook")
	api.refused("read_page", `{"notebook":"notes","page":"pages/../../x.md"}`, "is not a page")
	api.refused("move_folder", `{"folder":"a/b","project_id":""}`, "is not a folder")
	api.refused("update_goal", `{"id":"a/b","name":"x"}`, "is not a goal id")
	api.refused("update_ticket", `{"id":"t1"}`, "Say what to change")
	api.refused("update_goal", `{"id":"o1"}`, "Say what to change")
	api.called()
}

func TestProjects(t *testing.T) {
	api := newFakeAPI(t)
	api.want("list_projects", `{}`, `{"projects":[{"id":"g1","name":"Shop","picture":"shop","main_folder":"till","folders":["till","web"],"link":"https://factory.example/ui#project/g1"},{"id":"g2","name":"Home","folders":[],"link":"https://factory.example/ui#project/g2"}],"folders_without_project":["shed"],"agents":[{"name":"pi","label":"Pi","ready":true}]}`)

	// A server without a durable store has folders and agents, but no projects.
	api.on("GET /v1/project-groups", 503, `{"error":{"code":"durable_store_required","message":"x"}}`)
	api.want("list_projects", ``, `{"projects":[],"folders_without_project":["till","web","shed"],"agents":[{"name":"pi","label":"Pi","ready":true}]}`)

	api = newFakeAPI(t)
	api.on("PUT /v1/project-groups/g1", 200, `{"id":"g1","name":"Shop","picture":"bread","main":"till","folders":["till"],"revision":5}`)
	api.want("update_project", `{"project_id":"g1","picture":"bread"}`, `{"id":"g1","name":"Shop","picture":"bread","main_folder":"till","folders":["till"],"link":"https://factory.example/ui#project/g1"}`)
	api.called("GET /v1/project-groups", `PUT /v1/project-groups/g1 {"name":"Shop","picture":"bread","revision":4}`)
	api.refused("update_project", `{"project_id":"g9","name":"x"}`, "no project with the id")

	api.on("PUT /v1/project-folders/web", 200, `{}`)
	api.want("move_folder", `{"folder":"web","project_id":""}`, `{"folder":"web","project_id":null}`)
	api.called("GET /v1/project-groups", `PUT /v1/project-folders/web {"from":"g1","project":null}`)
	api.on("PUT /v1/project-folders/shed", 200, `{}`)
	api.want("move_folder", `{"folder":"shed","project_id":"g2"}`, `{"folder":"shed","project_id":"g2"}`)
	api.called("GET /v1/project-groups", `PUT /v1/project-folders/shed {"from":null,"project":"g2"}`)
}

func ticketJSON(id int, state, folder, owner string) string {
	return fmt.Sprintf(`{"id":"t%d","title":"T%d","state":%q,"project":%q,"owner":%q,"updated_at":"2026-12-24T10:00:00Z"}`, id, id, state, folder, owner)
}

func listedIDs(t *testing.T, text string) (ids []string, next string) {
	t.Helper()
	var page struct {
		Tickets []ticketView `json:"tickets"`
		Next    string       `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	for _, ticket := range page.Tickets {
		ids = append(ids, ticket.ID)
	}
	return ids, page.Next
}

func TestListTicketsReadsOnUntilItHasEnough(t *testing.T) {
	first := `{"threads":[` + ticketJSON(1, "todo", "till", "p1") + `,` + ticketJSON(2, "done", "web", "p2") + `,` + ticketJSON(3, "todo", "shed", "p1") + `],"has_more":true,`
	second := `{"threads":[` + ticketJSON(4, "todo", "web", "p1") + `,` + ticketJSON(5, "todo", "till", "") + `],"has_more":false}`
	for name, tc := range map[string]struct {
		admin bool
		next  string
		reads func(url.Values) string
	}{
		"a person": {false, `"next_cursor":"c2"}`, func(query url.Values) string {
			if query.Get("scope") != "project" || query.Has("before_sequence") {
				t.Errorf("query %v", query)
			}
			return query.Get("cursor")
		}},
		"an admin": {true, `"next_sequence":9,"snapshot_sequence":20}`, func(query url.Values) string {
			if query.Has("scope") || query.Has("cursor") || query.Has("before_sequence") != query.Has("snapshot_sequence") {
				t.Errorf("query %v", query)
			}
			return query.Get("before_sequence")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			api := newFakeAPI(t)
			api.answers["GET /v1/threads"] = func(call apiCall) (int, string) {
				if tc.reads(call.query) == "" {
					return 200, first + tc.next
				}
				return 200, second
			}
			factory := api.factory()
			factory.Admin = tc.admin
			for arguments, want := range map[string]string{
				`{}`:                                 "t1 t2 t3 t4 t5",
				`{"state":"todo"}`:                   "t1 t3 t4 t5",
				`{"folder":"web"}`:                   "t2 t4",
				`{"project_id":"g1"}`:                "t1 t2 t4 t5",
				`{"assignee":"me"}`:                  "t1 t3 t4",
				`{"assignee":"dana","state":"todo"}`: "t1 t3 t4",
			} {
				text, failed := api.use(factory, "list_tickets", arguments)
				if ids, next := listedIDs(t, text); failed || strings.Join(ids, " ") != want || next != "" {
					t.Errorf("%s: %v %v %q", arguments, failed, ids, next)
				}
			}
			// Going on from a cursor in the middle of a page neither repeats nor skips a ticket.
			var all []string
			for cursor, rounds := "", 0; rounds == 0 || cursor != ""; rounds++ {
				text, failed := api.use(factory, "list_tickets", `{"state":"todo","limit":1,"cursor":"`+cursor+`"}`)
				if failed || rounds > 5 {
					t.Fatalf("round %d: %s", rounds, text)
				}
				var ids []string
				ids, cursor = listedIDs(t, text)
				all = append(all, ids...)
			}
			if strings.Join(all, " ") != "t1 t3 t4 t5" {
				t.Errorf("one at a time: %v", all)
			}
		})
	}
	newFakeAPI(t).refused("list_tickets", `{"cursor":"??"}`, "cursor")
}

func TestGetWaitingTicket(t *testing.T) {
	api := newFakeAPI(t)
	api.on("GET /v1/threads/t1", 200, `{"thread":{"id":"t1","title":"Publish","state":"todo","blocked_count":1,"start_pending":true,"updated_at":"x"}}`)
	api.on("GET /v1/threads/t1/entries", 200, `{"entries":[]}`)
	api.want("get_ticket", `{"id":"t1"}`, `{"blocked_count":1,"start_pending":true,"id":"t1","title":"Publish","state":"todo","updated_at":"x","link":"https://factory.example/ui#request/t1","runs":0,"comments":[]}`)
}

func TestGetTicket(t *testing.T) {
	api := newFakeAPI(t)
	api.on("GET /v1/threads/t1", 200, `{"thread":{"id":"t1","title":"Fix it","state":"review","project":"web","owner":"p2","owner_name":"Sam","updated_at":"x","task":"Fix it\nnow"},
		"jobs":[{"id":"j1","status":"failed"},{"id":"j2","status":"succeeded","agent_name":"Pi","reply":"Done.","pull_request":{"url":"https://git.example/1"},"changes":[{"path":"a.go","added":2,"deleted":1}]}],"goal":{"id":"o1","name":"Open"}}`)
	api.answers["GET /v1/threads/t1/entries"] = func(call apiCall) (int, string) {
		if call.query.Get("after") == "" {
			return 200, `{"entries":[{"kind":"comment","author_name":"Sam","via":"Claude","body":"Please.","created_at":"1"}],"has_more":true,"next_cursor":"e1"}`
		}
		return 200, `{"entries":[{"kind":"agent_reply","author_name":"Pi","body":"Done.","created_at":"2"}],"has_more":false}`
	}
	api.want("get_ticket", `{"id":"t1"}`, `{"id":"t1","title":"Fix it","state":"review","folder":"web","assignee":"Sam","assignee_id":"p2","updated_at":"x","link":"https://factory.example/ui#request/t1","text":"Fix it\nnow","goal":{"id":"o1","name":"Open"},"runs":2,"last_run":{"status":"succeeded","agent":"Pi","reply":"Done.","pull_request":"https://git.example/1","changed_files":[{"path":"a.go","added":2,"deleted":1}]},"comments":[{"kind":"comment","by":"Claude, for Sam","text":"Please.","at":"1"},{"kind":"agent_reply","by":"Pi","text":"Done.","at":"2"}]}`)

	// Of a very long discussion the newest part stays.
	var entries []string
	for i := range 40 {
		entries = append(entries, fmt.Sprintf(`{"kind":"comment","author_name":"Sam","body":"%d %s","created_at":"1"}`, i, strings.Repeat("ä", 3000)))
	}
	api.on("GET /v1/threads/t1/entries", 200, `{"entries":[`+strings.Join(entries, ",")+`]}`)
	text, _ := api.use(api.factory(), "get_ticket", `{"id":"t1"}`)
	if len(text) > 30000 || !strings.Contains(text, `"text":"39 `) || strings.Contains(text, `"text":"0 `) || !strings.Contains(text, `"earlier_comments_left_out":`) {
		t.Errorf("%d bytes: %.300s", len(text), text)
	}

	api.on("GET /v1/threads/t2", 404, `{"error":{"code":"not_found","message":"Thread was not found."}}`)
	api.refused("get_ticket", `{"id":"t2"}`, "Not found.")
}

func TestPairTasks(t *testing.T) {
	api := newFakeAPI(t)
	const pair = `{"tasks":[{"id":"build","text":"Build","agent":"builder","state":"done","waits_for":[],"open_waits":[],"runs":[{"job_id":"j1","round":1,"state":"succeeded"}]}]}`
	api.on("GET /v1/threads/t1/tasks", 200, pair)
	api.want("list_tasks", `{"id":"t1"}`, pair)
}

func TestTaskActions(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/threads/t1/tasks/start", 200, `{"tasks":[]}`)
	api.want("run_tasks", `{"id":"t1","action":"start"}`, `{"tasks":[]}`)
}
func TestTicketTasks(t *testing.T) {
	api := newFakeAPI(t)
	const sand = `{"id":"k1","text":"Sand","state":"ready","waits_for":[],"open_waits":[]}`
	const paint = `{"id":"k2","text":"Paint","person":{"id":"alice","name":"Alice"},"state":"waiting","waits_for":["k1"],"open_waits":["k1"]}`
	api.on("GET /v1/threads/t1/tasks", 200, `{"tasks":[`+sand+`,`+paint+`]}`)
	api.want("list_tasks", `{"id":"t1"}`, `{"tasks":[`+sand+`,`+paint+`]}`)
	api.on("POST /v1/threads/t1/tasks", 201, `{"tasks":[`+sand+`,`+paint+`],"task_id":"k2"}`)
	api.want("add_task", `{"id":"t1","text":"Paint","person":"me"}`, paint)
	api.called(`POST /v1/threads/t1/tasks {"person":"p1","text":"Paint"}`)
	api.want("add_task", `{"id":"t1","text":"Paint","waits_for":[]}`, paint)
	api.called(`POST /v1/threads/t1/tasks {"text":"Paint","waits_for":[]}`)
	api.on("POST /v1/threads/t1/tasks", 201, `{"tasks":[`+sand+`],"task_id":"k1"}`)
	api.want("add_task", `{"id":"t1","text":"Sand","person":"me"}`, sand[:len(sand)-1]+`,"notice":"After ten tasks from agents, a person must assign the rest."}`)
	api.on("POST /v1/threads/t1/tasks", 400, `{"error":{"code":"invalid_person","message":"An agent cannot do a task yet."}}`)
	api.refused("add_task", `{"id":"t1","text":"Paint"}`, "An agent cannot do a task yet.")
	api.on("POST /v1/threads/t1/tasks", 400, `{"error":{"code":"invalid_request","message":"Request is invalid."}}`)
	api.refused("add_task", `{"id":"t1","text":"Paint"}`, "1 to 500 characters")
	api.refused("list_tasks", `{"id":"../people"}`, "not a ticket id")
}

func TestTicketCriteria(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/threads", 202, `{"thread":{"id":"t1"}}`)
	api.want("create_ticket", `{"folder":"web","text":"Fix it","criteria":["Fits"]}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`POST /v1/threads {"criteria":["Fits"],"repository":"web","start":false,"task":"Fix it"}`)

	const open = `{"id":"c2","text":"Prints","checked":false,"revision":1}`
	const ticked = `{"id":"c2","text":"Prints","checked":true,"checked_by":{"id":"connected-1","name":"Claude","kind":"agent"},"revision":2}`
	api.on("POST /v1/threads/t1/criteria", 201, open)
	api.want("add_criterion", `{"id":"t1","text":"Prints"}`, open)
	api.called(`POST /v1/threads/t1/criteria {"text":"Prints"}`)
	api.on("POST /v1/threads/t1/criteria", 400, `{"error":{"code":"invalid_request","message":"Request is invalid."}}`)
	api.refused("add_criterion", `{"id":"t1","text":"One too many"}`, "up to 30 lines")
	api.called(`POST /v1/threads/t1/criteria {"text":"One too many"}`)
	const tick = `{"id":"t1","criterion_id":"c2","checked":true,"revision":1}`
	api.on("PUT /v1/threads/t1/criteria/c2", 200, ticked)
	api.want("set_criterion_checked", tick, ticked)
	api.called(`PUT /v1/threads/t1/criteria/c2 {"checked":true} at 1`)

	api.on("GET /v1/threads/t1", 200, `{"thread":{"id":"t1"},"criteria":[`+ticked+`]}`)
	api.on("GET /v1/threads/t1/entries", 200, `{}`)
	api.want("get_ticket", `{"id":"t1"}`, `{"id":"t1","title":"","state":"","updated_at":"","link":"https://factory.example/ui#request/t1","criteria":[`+ticked+`],"runs":0,"comments":[]}`)

	api.on("PUT /v1/threads/t1/criteria/c2", 409, `{"error":{"code":"revision_conflict","message":"This criterion changed. Read it again."}}`)
	api.refused("set_criterion_checked", tick, "This criterion changed.")
	api.called(`PUT /v1/threads/t1/criteria/c2 {"checked":true} at 1`)
	api.on("PUT /v1/threads/t1/criteria/c2", 200, strings.Replace(open, `"revision":1`, `"revision":3`, 1))
	api.want("set_criterion_checked", `{"id":"t1","criterion_id":"c2","checked":false,"revision":2}`, `{"id":"c2","text":"Prints","checked":false,"revision":3}`)
	api.called(`PUT /v1/threads/t1/criteria/c2 {"checked":false} at 2`)
	api.refused("set_criterion_checked", `{"id":"t1","criterion_id":"c2","revision":2}`, `"checked" is needed`)
	api.refused("set_criterion_checked", `{"id":"t1","criterion_id":"../owner","checked":true,"revision":2}`, "not a criterion id")
	api.called()
}

func TestTicketBacklog(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/threads", 201, `{"thread":{"id":"t1"}}`)
	api.on("PUT /v1/threads/t1/position", 200, `{}`)
	api.want("create_ticket", `{"folder":"web","text":"Later","backlog":true}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`POST /v1/threads {"backlog":true,"repository":"web","start":false,"task":"Later"}`)
	api.want("update_ticket", `{"id":"t1","backlog":false}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`PUT /v1/threads/t1/position {"backlog":false}`)
	api.on("PUT /v1/threads/t1/owner", 200, `{}`)
	api.want("update_ticket", `{"id":"t1","assignee":"Dana","backlog":true}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called("GET /v1/people", `PUT /v1/threads/t1/owner {"backlog":true,"owner":"p1"}`)
}

func TestNoPublishTools(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/threads", 201, `{"thread":{"id":"t1"},"job":null}`)
	api.on("PUT /v1/threads/t1/agent", 200, `{}`)
	api.want("create_ticket", `{"folder":"web","text":"Plan","start_agent":"pi","no_publish":true}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`POST /v1/threads {"repository":"web","start":false,"task":"Plan"}`, `PUT /v1/threads/t1/agent {"agent":"pi","no_publish":true}`)
	api.want("update_ticket", `{"id":"t1","agent":"pi","no_publish":true}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`PUT /v1/threads/t1/agent {"agent":"pi","no_publish":true}`)
	api.refused("update_ticket", `{"id":"t1","no_publish":true}`, "Set agent")
}

func TestCreateTicket(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/threads", 201, `{"thread":{"id":"t1"},"job":null}`)
	api.want("create_ticket", `{"folder":"web","text":"Fix it"}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`POST /v1/threads {"repository":"web","start":false,"task":"Fix it"}`)

	for _, setting := range []string{"due-date", "labels", "goal", "agent"} {
		api.on("PUT /v1/threads/t1/"+setting, 200, `{}`)
	}
	api.on("PUT /v1/threads/t1/priority", 400, `{"error":{"code":"invalid_request","message":"No such priority."}}`)
	api.want("create_ticket", `{"folder":"web","text":"Fix it","assignee":"me","start_agent":"pi","priority":"soon","due_date":"2027-01-02","labels":["ui"],"goal_id":"o1"}`,
		`{"id":"t1","link":"https://factory.example/ui#request/t1","not_saved":["priority: No such priority."]}`)
	// The agent comes last, so its work starts with everything else in place.
	api.called(`POST /v1/threads {"owner":"p1","repository":"web","start":false,"task":"Fix it"}`, `PUT /v1/threads/t1/priority {"priority":"soon"}`,
		`PUT /v1/threads/t1/due-date {"due_date":"2027-01-02"}`, `PUT /v1/threads/t1/labels {"labels":["ui"]}`, `PUT /v1/threads/t1/goal {"goal_id":"o1"}`, `PUT /v1/threads/t1/agent {"agent":"pi"}`)

	// Both days go in one request, so the start is checked against the new due date.
	api.want("create_ticket", `{"folder":"web","text":"Fix it","start_date":"2027-01-01","due_date":"2027-01-02"}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`POST /v1/threads {"repository":"web","start":false,"task":"Fix it"}`, `PUT /v1/threads/t1/due-date {"due_date":"2027-01-02","start_date":"2027-01-01"}`)

	// What is wrong from the start leaves no half-made ticket behind.
	api.refused("create_ticket", `{"folder":"web","text":"x","assignee":"Sam"}`, "More than one person")
	api.called("GET /v1/people")
	api.refused("create_ticket", `{"folder":"web","text":"x","assignee":"Kim"}`, "nobody called")
	api.refused("create_ticket", `{"folder":"web","text":"x","start_agent":"claude"}`, "Choose one of: automatic, pi.")
	api.called()
	api.on("POST /v1/threads", 400, `{"error":{"code":"invalid_request","message":"Request is invalid."}}`)
	api.refused("create_ticket", `{"folder":"shed","text":"x"}`, `list_projects names the folder "shed"`)
}

// A new page or ticket goes on the ticket it is for, and a ticket that the agent may not change is refused before
// anything is made.
func TestCreateForATicket(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/threads", 201, `{"thread":{"id":"t1","asset_id":"A-8"}}`)
	api.on("PUT /v1/folder/notebooks/notes/pages/Paint.md", 200, `{"page":{"file":"Paint.md","asset_id":"A-9"}}`)
	var linked []string
	var broken error
	status := http.StatusNotFound
	factory := api.factory()
	factory.Ticket = func(_ context.Context, id string) (func(context.Context, string) error, int) {
		if id != "A-24" {
			return nil, status
		}
		return func(_ context.Context, asset string) error {
			linked = append(linked, asset)
			return broken
		}, 0
	}
	arguments := map[string]string{"create_ticket": `"folder":"web","text":"Fix it"`, "create_page": `"notebook":"notes","title":"Paint"`}
	for tool, asset := range map[string]string{"create_ticket": "A-8", "create_page": "A-9"} {
		linked, broken = nil, nil
		if text, failed := api.use(factory, tool, `{`+arguments[tool]+`,"ticket":"A-24"}`); failed || strings.Contains(text, "not_saved") || !slices.Equal(linked, []string{asset}) {
			t.Errorf("%s: %v %s, linked %q", tool, failed, text, linked)
		}
		broken = context.DeadlineExceeded
		if text, failed := api.use(factory, tool, `{`+arguments[tool]+`,"ticket":"A-24"}`); failed || !strings.Contains(text, `"not_saved":["ticket: it was made`) {
			t.Errorf("%s with a lost link: %v %s", tool, failed, text)
		}
		for want, code := range map[string]int{"Not found.": 404, "Try again.": 503} {
			status = code
			if text, failed := api.use(factory, tool, `{`+arguments[tool]+`,"ticket":"A-25"}`); !failed || !strings.Contains(text, want) || len(api.calls) != 0 {
				t.Errorf("%s for a refused ticket: %v %s, calls %q", tool, failed, text, api.calls)
			}
		}
	}
}

func TestUpdateTicket(t *testing.T) {
	api := newFakeAPI(t)
	for _, setting := range []string{"owner", "priority", "due-date", "labels", "goal", "agent"} {
		api.on("PUT /v1/threads/t1/"+setting, 200, `{}`)
	}
	api.want("update_ticket", `{"id":"t1","assignee":"","priority":"","due_date":"","labels":[],"goal_id":"","agent":""}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`PUT /v1/threads/t1/owner {"owner":""}`, `PUT /v1/threads/t1/priority {"priority":""}`, `PUT /v1/threads/t1/due-date {"due_date":""}`,
		`PUT /v1/threads/t1/labels {"labels":[]}`, `PUT /v1/threads/t1/goal {"goal_id":null}`, `PUT /v1/threads/t1/agent {"agent":""}`)
	api.want("update_ticket", `{"id":"t1","assignee":"Dana"}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called("GET /v1/people", `PUT /v1/threads/t1/owner {"owner":"p1"}`)

	api.want("update_ticket", `{"id":"t1","due_date":"2027-01-02","start_date":""}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called(`PUT /v1/threads/t1/due-date {"due_date":"2027-01-02","start_date":""}`)
	api.on("GET /v1/threads/t1", 200, `{"thread":{"id":"t1","due_date":"2027-01-05"}}`)
	api.want("update_ticket", `{"id":"t1","start_date":"2027-01-03"}`, `{"id":"t1","link":"https://factory.example/ui#request/t1"}`)
	api.called("GET /v1/threads/t1", `PUT /v1/threads/t1/due-date {"due_date":"2027-01-05","start_date":"2027-01-03"}`)
	api.on("PUT /v1/threads/t1/due-date", 400, `{"error":{"code":"invalid_request","message":"The start date must not be after the due date."}}`)
	api.refused("update_ticket", `{"id":"t1","start_date":"2027-01-06"}`, "Nothing was saved. dates: The start date must not be after the due date.")

	api.on("PUT /v1/threads/t1/agent", 409, `{"error":{"code":"agent_not_ready","message":"Pi is not ready."}}`)
	api.refused("update_ticket", `{"id":"t1","agent":"pi"}`, "Nothing was saved. agent: Pi is not ready.")
}

func TestTicketActions(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/threads/t1/comments", 201, `{"entry":{"id":"e1"},"started_job_id":"j1"}`)
	api.want("comment_on_ticket", `{"id":"t1","text":"Yes"}`, `{"id":"e1","started_work":true}`)
	api.called(`POST /v1/threads/t1/comments {"body":"Yes","start":false}`)
	api.want("comment_on_ticket", `{"id":"t1","text":"Use blue","start_work":true}`, `{"id":"e1","started_work":true}`)
	api.called(`POST /v1/threads/t1/comments {"body":"Use blue","start":true}`)

	api.on("POST /v1/threads/t1/complete", 403, `{"error":{"code":"agent_not_allowed","message":"A person decides."}}`)
	api.refused("complete_ticket", `{"id":"t1"}`, "A person decides.")
	api.called("POST /v1/threads/t1/complete")

	api.on("GET /v1/threads/t1", 200, `{"thread":{"id":"t1"},"jobs":[{"id":"j1","status":"succeeded"},{"id":"j2","status":"running"}]}`)
	api.on("POST /v1/jobs/j2/cancel", 202, `{}`)
	api.want("stop_run", `{"id":"t1"}`, `{"id":"t1","run":"stopping"}`)
	api.on("GET /v1/threads/t1", 200, `{"thread":{"id":"t1"},"jobs":[{"id":"j1","status":"succeeded"}]}`)
	api.refused("stop_run", `{"id":"t1"}`, "No agent is working")
}

func TestGoals(t *testing.T) {
	api := newFakeAPI(t)
	goal := `{"id":"o1","project":"web","name":"Open","description":"","closed":false,"owner":"p1","owner_name":"Dana","due_date":"2027-01-02"`
	view := `{"id":"o1","name":"Open","folder":"web","owner":"Dana","due_date":"2027-01-02",`
	api.answers["GET /v1/goals"] = func(call apiCall) (int, string) {
		if call.query.Get("project") != "web" {
			t.Errorf("query %v", call.query)
		}
		return 200, `{"goals":[` + goal + `,"progress":{"total":2,"done":1}}]}`
	}
	api.want("list_goals", `{"folder":"web"}`, `{"goals":[`+view+`"tickets":{"done":1,"total":2},"link":"https://factory.example/ui#goal/o1"}]}`)
	api.on("GET /v1/goals/o1", 200, `{"goal":`+goal+`},"progress":{"total":1},"requests":[{"state":"todo","id":"t1","title":"T","can_open":true}]}`)
	api.want("get_goal", `{"id":"o1"}`, `{"goal":`+view+`"tickets":{"total":1},"link":"https://factory.example/ui#goal/o1"},"tickets":[{"id":"t1","title":"T","state":"todo"}]}`)

	api.on("POST /v1/goals", 201, `{"goal":`+goal+`}}`)
	api.want("create_goal", `{"folder":"web","name":"Open","owner":"me"}`, view+`"link":"https://factory.example/ui#goal/o1"}`)
	api.called(`POST /v1/goals {"description":"","name":"Open","owner":"p1","project":"web"}`)
	api.on("PUT /v1/goals/o1", 200, `{"goal":`+goal+`}}`)
	api.want("update_goal", `{"id":"o1","owner":"","due_date":"","closed":false}`, view+`"link":"https://factory.example/ui#goal/o1"}`)
	api.called(`PUT /v1/goals/o1 {"closed":false,"due_date":null,"owner":null}`)
}

func TestWeeklySummary(t *testing.T) {
	api := newFakeAPI(t)
	api.answers["GET /v1/digest"] = func(call apiCall) (int, string) {
		if call.query.Encode() != "tz=Europe%2FLondon&week_start=2026-12-21" {
			t.Errorf("query %v", call.query)
		}
		return 200, `{"week_start":"2026-12-21","week_end":"2026-12-28","counts":{"finished":1},"finished":[{"id":"t1","title":"T","state":"done","project":"web","created_at":"x"}],"next_week_start":"y"}`
	}
	text, failed := api.use(api.factory(), "weekly_summary", `{"week_start":"2026-12-21","timezone":"Europe/London"}`)
	if failed || !strings.Contains(text, `"finished":[{"id":"t1","title":"T","state":"done","project":"web"}]`) {
		t.Errorf("%v %s", failed, text)
	}
}

func TestNotebooks(t *testing.T) {
	api := newFakeAPI(t)
	api.on("GET /v1/folder/notebooks", 200, `{"notebooks":[{"name":"notes","title":"Notes","pages":3}]}`)
	api.want("list_notebooks", `{}`, `{"notebooks":[{"name":"notes","title":"Notes"}]}`)
	api.on("GET /v1/folder/notebooks/notes/pages", 200, `{"pages":[{"file":"plan.md","title":"Plan","type":"decision","hash":"h","size":3,"updated_at":"x"}],"pictures":[{"file":"Kitchen plan.png","size":9}]}`)
	api.want("list_pages", `{"notebook":"notes"}`, `{"pages":[{"page":"plan.md","title":"Plan","type":"decision","updated_at":"x"}],"pictures":["Kitchen plan.png"]}`)
	api.on("POST /v1/folder/notebooks", 201, `{"name":"shed-1","title":"Shed","placed":false}`)
	api.want("create_notebook", `{"title":"Shed","project_id":"g1"}`, `{"link":"https://factory.example/ui#notebook/shed-1","notebook":"shed-1","problem":"The notebook was made but is not in the project. Use move_folder.","title":"Shed"}`)
	api.on("GET /v1/folder/notebooks/search", 200, `{"results":[{"file":"plan.md","title":"Plan","snippet":"a","notebook":"notes","notebook_title":"Notes"}],"truncated":false}`)
	api.want("search_notebooks", `{"query":"a"}`, `{"results":[{"notebook":"notes","notebook_title":"Notes","file":"plan.md","title":"Plan","snippet":"a"}]}`)
}

func page(content, hash string) string {
	return string(encode(map[string]any{"page": map[string]string{"hash": hash}, "content": content}))
}

func TestReadPageInParts(t *testing.T) {
	api := newFakeAPI(t)
	long := strings.Repeat("ä", maxPageText) + "end"
	api.on("GET /v1/folder/notebooks/notes/pages/plan.md", 200, page(long, "h1"))
	text, _ := api.use(api.factory(), "read_page", `{"notebook":"notes","page":"pages/plan.md"}`)
	if !strings.Contains(text, `"read_on_from":30000`) || strings.Contains(text, "end") {
		t.Errorf("first part: %.80s", text)
	}
	api.want("read_page", `{"notebook":"notes","page":"plan.md","from_character":30000}`, `{"link":"https://factory.example/ui#notebook/notes/plan.md","text":"end"}`)
	api.refused("read_page", `{"notebook":"notes","page":"plan.md","from_character":30004}`, "30003 characters")
}

func TestCreatePage(t *testing.T) {
	api := newFakeAPI(t)
	const path = "PUT /v1/folder/notebooks/notes/pages/"
	api.on(path+"Shop plan 2027!.md", 409, `{"error":{"code":"page_exists","message":"x"}}`)
	api.on(path+"Shop plan 2027! 2.md", 200, `{}`)
	api.want("create_page", `{"notebook":"notes","title":"Shop plan: 2027!","text":"# Shop plan: 2027!\n\nBuy it.\n"}`, `{"link":"https://factory.example/ui#notebook/notes/Shop%20plan%202027%21%202.md","page":"Shop plan 2027! 2.md"}`)
	if len(api.calls) != 2 || !strings.HasSuffix(api.calls[1], `{"base_hash":"","content":"# Shop plan: 2027!\n\nBuy it.\n"}`) {
		t.Errorf("calls %v", api.calls)
	}
	for title, file := range map[string]string{"계획": "계획.md", ".env": "env.md", "???": "Untitled.md"} {
		api.on(path+file, 200, `{}`)
		if text, failed := api.use(api.factory(), "create_page", `{"notebook":"notes","title":"`+title+`"}`); failed || !strings.Contains(text, `"page":"`+file+`"`) {
			t.Errorf("a page called %q: %v %s", title, failed, text)
		}
	}
	api.refused("create_page", `{"notebook":"notes","title":"a\nb"}`, "one line")
	api.refused("create_page", `{"notebook":"notes","title":"a","type":"ticket"}`, "note, decision, research")
	api.on(path+"Paint.md", 200, `{}`)
	for arguments, content := range map[string]string{
		`"type":"decision","text":"Blue."`:                                      `---\ntype: decision\n---\n# Paint\n\nBlue.\n`,
		`"type":"note","text":"Blue."`:                                          `# Paint\n\nBlue.\n`,
		`"text":"---\ntype: research\nsource: shop\n---\n\n# Paint\n\nBlue."`:   `---\ntype: research\nsource: shop\n---\n# Paint\n\nBlue.\n`,
		`"type":"decision","text":"---\ntype: research\n---\n# Paint\n\nBlue."`: `---\ntype: decision\n---\n# Paint\n\nBlue.\n`,
		`"type":"note","text":"---\nsource: shop\ntype: research\n---\nBlue."`:  `---\nsource: shop\ntype: note\n---\n# Paint\n\nBlue.\n`,
		`"type":"decision","text":"---\nWarning: wet\n---\nBlue."`:              `---\ntype: decision\n---\n# Paint\n\n---\nWarning: wet\n---\nBlue.\n`,
	} {
		if text, failed := api.use(api.factory(), "create_page", `{"notebook":"notes","title":"Paint",`+arguments+`}`); failed || !strings.HasSuffix(api.calls[len(api.calls)-1], `{"base_hash":"","content":"`+content+`"}`) {
			t.Errorf("%s: %s, sent %s", arguments, text, api.calls[len(api.calls)-1])
		}
	}
}

// A page's name goes to the API as it is and into the link in a form that a link can hold.
func TestPagesWithHumanNames(t *testing.T) {
	api := newFakeAPI(t)
	for file, link := range map[string]string{
		"Opening hours.md": "Opening%20hours.md", "Café – Plan (2027).md": "Caf%C3%A9%20%E2%80%93%20Plan%20%282027%29.md",
		"100% [draft] #1.md": "100%25%20%5Bdraft%5D%20%231.md", "日本語.md": "%E6%97%A5%E6%9C%AC%E8%AA%9E.md",
	} {
		path := " /v1/folder/notebooks/notes/pages/" + file
		api.on("GET"+path, 200, page("Buy nails.", "h1"))
		api.on("PUT"+path, 200, `{"suggested":1}`)
		api.want("read_page", `{"notebook":"notes","page":"`+file+`"}`, `{"link":"https://factory.example/ui#notebook/notes/`+link+`","text":"Buy nails."}`)
		if text, failed := api.use(api.factory(), "edit_page", `{"notebook":"notes","page":"pages/`+file+`","old_text":"nails","new_text":"screws"}`); failed || !strings.Contains(text, `"suggested_changes":1`) || !strings.Contains(text, link) {
			t.Errorf("edit %s: %v %s", file, failed, text)
		}
	}
	for _, file := range []string{"-rf.md", "..md", "a/b.md", "../plan.md", "Café.md", "plan"} {
		if file == "Café.md" {
			file = "Cafe" + string(rune(0x301)) + ".md"
		}
		api.refused("read_page", `{"notebook":"notes","page":"`+file+`"}`, "is not a page")
	}
}

func TestEditPage(t *testing.T) {
	api := newFakeAPI(t)
	const path = " /v1/folder/notebooks/notes/pages/plan.md"
	texts := []string{page("Buy nails. Paint.", "h1"), page("Buy nails. Paint it.", "h2")}
	reads := 0
	api.answers["GET"+path] = func(apiCall) (int, string) { reads++; return 200, texts[min(reads, 2)-1] }
	api.answers["PUT"+path] = func(call apiCall) (int, string) {
		if strings.Contains(call.body, "h1") {
			return 409, `{"error":{"code":"page_changed","message":"The page changed."}}`
		}
		return 200, `{"suggested":1}`
	}
	edit := `{"notebook":"notes","page":"plan.md","old_text":"nails","new_text":"screws"}`
	text, failed := api.use(api.factory(), "edit_page", edit)
	if failed || !strings.Contains(text, `"suggested_changes":1`) || !strings.Contains(text, "not changed yet") || !strings.HasSuffix(api.calls[3], `{"base_hash":"h2","content":"Buy screws. Paint it."}`) {
		t.Errorf("%v %s after %v", failed, text, api.calls)
	}
	api.refused("edit_page", strings.Replace(edit, "nails", "hammer", 1), "not on the page")
	api.refused("edit_page", strings.Replace(edit, `"nails"`, `"i"`, 1), "more than once")
	api.refused("edit_page", strings.Replace(edit, `"screws"`, `"nails"`, 1), "the same")
	api.refused("edit_page", `{"notebook":"notes","page":"plan.md","old_text":"nails"}`, `"new_text" is needed`)

	api.on("GET"+path, http.StatusServiceUnavailable, `{"error":{"code":"folder_unavailable","message":"No helper is connected."}}`)
	api.refused("edit_page", edit, "No helper is connected.")
}

func TestCalendar(t *testing.T) {
	api := newFakeAPI(t)
	const lunch = `{"id":"e1","revision":3,"title":"Lunch","all_day":false,"start":"2026-12-25T12:00","end":"2026-12-25T13:00","time_zone":"Europe/London","repeat":"week","repeat_until":"2027-03-26","repository":"web","place":"Canteen","notes":"Cake","created_by":{"id":"p2","name":"Sam"},"can_edit":true}`
	const view = `{"id":"e1","title":"Lunch","start":"2026-12-25T12:00","end":"2026-12-25T13:00","time_zone":"Europe/London","repeat":"week","repeat_until":"2027-03-26","folder":"web","place":"Canteen","notes":"Cake","created_by":"Sam","can_edit":true`
	api.answers["GET /v1/calendar"] = func(call apiCall) (int, string) {
		if got := call.query.Encode(); got != "from=2026-12-20&time_zone=UTC&to=2027-01-03" {
			t.Errorf("list_calendar asks for %s", got)
		}
		return 200, `{"events":[{"event":` + lunch + `,"occurrence":"2026-12-25","start_at":"2026-12-25T12:00:00Z","end_at":"2026-12-25T13:00:00Z"},{"event":` + lunch + `,"occurrence":"2027-01-01"}],
			"tickets":[{"id":"t1","title":"Fix it","state":"todo","project":"web","start_date":"2026-12-24","due_date":"2026-12-28","updated_at":"x"}],
			"runs":[{"schedule_id":"s1","title":"Water","repository":"web","assignee":{"kind":"agent","agent":"pi"},"at":["2026-12-26T09:00:00Z"],"more":true}],"truncated":true}`
	}
	api.want("list_calendar", `{"from":"2026-12-20","to":"2027-01-03"}`, `{"events":[`+view+`,"days":["2026-12-25","2027-01-01"]}],"tickets":[{"id":"t1","title":"Fix it","state":"todo","folder":"web","due_date":"2026-12-28","start_date":"2026-12-24","updated_at":"x"}],`+
		`"scheduled_runs":[{"title":"Water","folder":"web","for":"pi","at":["2026-12-26T09:00:00Z"],"more":true}],"truncated":true}`)

	api.on("POST /v1/events", 201, lunch)
	api.want("create_event", `{"title":"Lunch","start":"2026-12-25T12:00","end":"2026-12-25T13:00","time_zone":"Europe/London","repeat":"week","folder":"web"}`, view+`}`)
	api.called(`POST /v1/events {"all_day":false,"end":"2026-12-25T13:00","notes":"","place":"","repeat":"week","repeat_until":"","repository":"web","start":"2026-12-25T12:00","time_zone":"Europe/London","title":"Lunch"}`)

	api.on("GET /v1/events/e1", 200, lunch)
	api.on("PUT /v1/events/e1", 200, lunch)
	api.want("update_event", `{"id":"e1","title":"Brunch","folder":""}`, view+`}`)
	api.called("GET /v1/events/e1", `PUT /v1/events/e1 {"all_day":false,"end":"2026-12-25T13:00","notes":"Cake","place":"Canteen","repeat":"week","repeat_until":"2027-03-26","repository":"","revision":3,"start":"2026-12-25T12:00","time_zone":"Europe/London","title":"Brunch"}`)
	api.want("update_event", `{"id":"e1","start":"2026-12-25","end":"2026-12-26","repeat":""}`, view+`}`)
	api.called("GET /v1/events/e1", `PUT /v1/events/e1 {"all_day":true,"end":"2026-12-26","notes":"Cake","place":"Canteen","repeat":"","repeat_until":"","repository":"web","revision":3,"start":"2026-12-25","time_zone":"","title":"Lunch"}`)
	api.refused("update_event", `{"id":"e1"}`, "Say what to change")
	api.refused("update_event", `{"id":"a/b","title":"x"}`, "is not an event id")

	api.on("DELETE /v1/events/e1", 204, "")
	api.want("delete_event", `{"id":"e1"}`, `{"deleted":true,"id":"e1"}`)
	api.refused("delete_event", `{"id":".."}`, "is not an event id")
	api.on("DELETE /v1/events/e1", 404, `{"error":{"code":"not_found","message":"Resource not found."}}`)
	api.refused("delete_event", `{"id":"e1"}`, "Not found.")
}

const (
	watering     = `{"id":"s1","revision":4,"status":"active","cron":"30 8 * * 1-5","time_zone":"Europe/London","repository":"web","task":"Water the plants","assignee":{"kind":"person","owner":"p2"},"owner":"p1","next_run_at":"2026-12-28T08:30:00Z"}`
	wateringView = `{"id":"s1","status":"active","cron":"30 8 * * 1-5","time_zone":"Europe/London","next_run_at":"2026-12-28T08:30:00Z","folder":"web","task":"Water the plants","assignee_id":"p2","created_by_id":"p1"`
)

// admin makes the person of the fake API the admin.
func (f *fakeAPI) admin() Factory {
	factory := f.factory()
	factory.Admin = true
	return factory
}

func (f *fakeAPI) wantAdmin(name, arguments, want string) {
	f.t.Helper()
	if text, failed := f.use(f.admin(), name, arguments); failed || text != want {
		f.t.Errorf("%s %s\n got %v %s\nwant %s", name, arguments, failed, text, want)
	}
}

func (f *fakeAPI) refusedAdmin(name, arguments, part string) {
	f.t.Helper()
	if text, failed := f.use(f.admin(), name, arguments); !failed || !strings.Contains(text, part) {
		f.t.Errorf("%s %s = %v %s, want a refusal with %q", name, arguments, failed, text, part)
	}
}

func TestSchedulesAreForTheAdmin(t *testing.T) {
	api := newFakeAPI(t)
	for name, arguments := range map[string]string{
		"list_schedules": `{}`, "get_schedule": `{"id":"s1"}`, "create_schedule": `{"folder":"web","task":"Water","cron":"0 9 * * *","time_zone":"Europe/London","assignee":"Dana"}`,
		"update_schedule": `{"id":"s1","paused":true}`, "delete_schedule": `{"id":"s1"}`, "run_schedule": `{"id":"s1"}`,
	} {
		api.refused(name, arguments, "Only the admin can see and change schedules")
		api.called()
	}
}

func TestReadSchedules(t *testing.T) {
	api := newFakeAPI(t)
	long := strings.Repeat("a", maxListedTask+1)
	api.on("GET /v1/schedules", 200, `{"schedules":[`+watering+`,{"id":"s2","status":"removed"},
		{"id":"s3","status":"paused","cron":"0 9 * * *","time_zone":"UTC","repository":"till","task":"`+long+`","assignee":{"kind":"automatic"},"owner":"p2","needs_assignee":true,"pause_reason":"The owner can no longer open this project.","open_thread_id":"t0"}]}`)
	api.wantAdmin("list_schedules", `{}`, `{"schedules":[`+wateringView+`},{"id":"s3","status":"paused","cron":"0 9 * * *","time_zone":"UTC","folder":"till","task":"`+long[1:]+`…","agent":"automatic","needs_assignee":true,"created_by_id":"p2","pause_reason":"The owner can no longer open this project.","open_ticket_id":"t0"}]}`)

	api.on("GET /v1/schedules/s1", 200, watering)
	api.answers["GET /v1/schedules/s1/runs"] = func(call apiCall) (int, string) {
		if got := call.query.Encode(); got != "limit=5" { // The dashboard's answer refuses more.
			t.Errorf("get_schedule asks for %s", got)
		}
		return 200, `{"runs":[{"occurrence_at":"2026-12-25T08:30:00Z","status":"ticket","thread_id":"t1"},{"occurrence_at":"2026-12-24T08:30:00Z","status":"queued","job_id":"j1","thread_id":"t0","waiting":"Pi is busy."}]}`
	}
	api.wantAdmin("get_schedule", `{"id":"s1"}`, wateringView+`,"last_runs":[{"at":"2026-12-25T08:30:00Z","status":"ticket","ticket_id":"t1"},{"at":"2026-12-24T08:30:00Z","status":"queued","ticket_id":"t0","waiting":"Pi is busy."}]}`)
	api.refusedAdmin("get_schedule", `{"id":"a/b"}`, "is not a schedule id")
	api.on("GET /v1/schedules/s9", 404, `{"error":{"code":"not_found","message":"Resource not found."}}`)
	api.refusedAdmin("get_schedule", `{"id":"s9"}`, "Not found.")
}

func TestCreateSchedule(t *testing.T) {
	api := newFakeAPI(t)
	api.on("POST /v1/schedules", 201, `{"schedule":`+watering+`,"replayed":false}`)
	for who, sent := range map[string]string{
		`,"agent":"pi"`:         `"assignee":{"agent":"pi","kind":"agent"},`,
		`,"assignee":"me"`:      `"assignee":{"kind":"person","owner":"p1"},`,
		`,"assignee":"Someone"`: `refused`,
	} {
		arguments := `{"folder":"web","task":"Water the plants","cron":"30 8 * * 1-5","time_zone":"Europe/London"` + who + `}`
		if sent == "refused" {
			api.refusedAdmin("create_schedule", arguments, "nobody called")
			api.called("GET /v1/people")
			continue
		}
		api.wantAdmin("create_schedule", arguments, wateringView+`}`)
		api.called(`POST /v1/schedules {` + sent + `"cron":"30 8 * * 1-5","repository":"web","task":"Water the plants","time_zone":"Europe/London"}`)
	}
	api.refusedAdmin("create_schedule", `{"folder":"web","task":"x","cron":"0 9 * * *","time_zone":"Europe/London","agent":"pi","assignee":"me"}`, "not both")
	api.refusedAdmin("create_schedule", `{"folder":"web","task":"x","cron":"0 9 * * *","time_zone":"Europe/London","agent":"claude"}`, "Choose one of: pi.")
	// It belongs to one user, and a time without its zone would run at the wrong hour.
	api.refusedAdmin("create_schedule", `{"folder":"web","task":"x","cron":"0 9 * * *","time_zone":"Europe/London"}`, "Say who does the work")
	api.refusedAdmin("create_schedule", `{"folder":"web","task":"x","cron":"0 9 * * *","time_zone":"Europe/London","agent":"automatic"}`, "belongs to one user")
	api.refusedAdmin("create_schedule", `{"folder":"web","task":"x","cron":"0 9 * * *","agent":"pi"}`, `"time_zone" is needed`)
	api.called()
	api.on("POST /v1/schedules", 400, `{"error":{"code":"invalid_cron","message":"Cron must be a valid five-field expression."}}`)
	api.refusedAdmin("create_schedule", `{"folder":"web","task":"x","cron":"daily","time_zone":"Europe/London","agent":"pi"}`, "five-field")
}

func TestUpdateSchedule(t *testing.T) {
	api := newFakeAPI(t)
	const path = "/v1/schedules/s1"
	state := func(revision int, status string) string {
		return strings.Replace(strings.Replace(watering, `"revision":4`, fmt.Sprintf(`"revision":%d`, revision), 1), "active", status, 1)
	}
	// patch answers each change with the next revision.
	start := func(status string, fails string) {
		api.on("GET "+path, 200, state(4, status))
		revision := 4
		api.answers["PATCH "+path] = func(call apiCall) (int, string) {
			if fails != "" && strings.Contains(call.body, `"action":"`+fails+`"`) {
				return 409, `{"error":{"code":"revision_conflict","message":"Schedule revision does not match the current revision."}}`
			}
			revision++
			switch {
			case strings.Contains(call.body, "pause"):
				status = "paused"
			case strings.Contains(call.body, "resume"):
				status = "active"
			}
			return 200, state(revision, status)
		}
	}
	const edit = `PATCH /v1/schedules/s1 {"action":"edit","cron":"0 9 * * *","repository":"web","task":"Water the plants","time_zone":"Europe/London"} at `

	// What is not named goes back as it was, and who does the work is not sent.
	start("active", "")
	api.wantAdmin("update_schedule", `{"id":"s1","cron":"0 9 * * *"}`, wateringView+`}`)
	api.called("GET "+path, edit+"4")
	api.wantAdmin("update_schedule", `{"id":"s1","agent":"pi","task":"Dust","folder":"till"}`, wateringView+`}`)
	api.called("GET "+path, `PATCH /v1/schedules/s1 {"action":"edit","assignee":{"agent":"pi","kind":"agent"},"cron":"30 8 * * 1-5","repository":"till","task":"Dust","time_zone":"Europe/London"} at 4`)
	api.wantAdmin("update_schedule", `{"id":"s1","time_zone":"Asia/Tokyo"}`, wateringView+`}`)
	api.called("GET "+path, `PATCH /v1/schedules/s1 {"action":"edit","cron":"30 8 * * 1-5","repository":"web","task":"Water the plants","time_zone":"Asia/Tokyo"} at 4`)
	api.refusedAdmin("update_schedule", `{"id":"s1","agent":"automatic"}`, "belongs to one user")
	api.called("GET " + path)

	// A change with a pause pauses first, and one with a resume resumes last.
	start("active", "")
	if text, failed := api.use(api.admin(), "update_schedule", `{"id":"s1","cron":"0 9 * * *","paused":true}`); failed || !strings.Contains(text, `"status":"paused"`) {
		t.Errorf("pause: %s", text)
	}
	api.called("GET "+path, `PATCH /v1/schedules/s1 {"action":"pause"} at 4`, edit+"5")
	start("paused", "")
	if text, failed := api.use(api.admin(), "update_schedule", `{"id":"s1","cron":"0 9 * * *","paused":false}`); failed || !strings.Contains(text, `"status":"active"`) {
		t.Errorf("resume: %s", text)
	}
	api.called("GET "+path, edit+"4", `PATCH /v1/schedules/s1 {"action":"resume"} at 5`)
	start("active", "")
	api.wantAdmin("update_schedule", `{"id":"s1","paused":false}`, wateringView+`}`)
	api.called("GET " + path)

	// A refusal says what was saved.
	start("active", "edit")
	api.refusedAdmin("update_schedule", `{"id":"s1","cron":"0 9 * * *"}`, "Schedule revision does not match")
	api.refusedAdmin("update_schedule", `{"id":"s1","cron":"0 9 * * *","paused":true}`, "The schedule is paused now, but the other changes were not saved. Schedule revision")
	start("paused", "resume")
	api.refusedAdmin("update_schedule", `{"id":"s1","cron":"0 9 * * *","paused":false}`, "The other changes were saved, but the schedule is still paused. Schedule revision")

	api.refusedAdmin("update_schedule", `{"id":"s1"}`, "Say what to change")
	api.called()
}

func TestDeleteAndRunSchedule(t *testing.T) {
	api := newFakeAPI(t)
	api.on("GET /v1/schedules/s1", 200, watering)
	api.on("DELETE /v1/schedules/s1", 200, watering)
	api.wantAdmin("delete_schedule", `{"id":"s1"}`, `{"deleted":true,"id":"s1"}`)
	api.called("GET /v1/schedules/s1", "DELETE /v1/schedules/s1 at 4")

	api.on("POST /v1/schedules/s1/run", 201, `{"occurrence_at":"2026-12-25T10:00:00Z","status":"queued","job_id":"j1"}`)
	api.wantAdmin("run_schedule", `{"id":"s1"}`, `{"at":"2026-12-25T10:00:00Z","status":"queued"}`)
	api.called("POST /v1/schedules/s1/run")
	api.on("POST /v1/schedules/s1/run", 503, `{"error":{"code":"execution_not_ready","message":"No agent is ready."}}`)
	api.refusedAdmin("run_schedule", `{"id":"s1"}`, "No agent is ready.")
	api.refusedAdmin("run_schedule", `{"id":".."}`, "is not a schedule id")
}
