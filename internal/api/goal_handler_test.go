package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func goalTestHandler(t *testing.T) (*Handler, *restjobs.LocalManager) {
	t.Helper()
	manager := newTestManager(t, managerConfig(4, 8, 8))
	handler := newPrincipalTestHandler(t, manager,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
	)
	return handler, manager
}

type goalTestView struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Name      string `json:"name"`
	Closed    bool   `json:"closed"`
	CanEdit   bool   `json:"can_edit"`
	CreatedBy string `json:"created_by"`
}

func createGoalForTest(t *testing.T, handler http.Handler, token, body string) goalTestView {
	t.Helper()
	response := principalRequest(handler, http.MethodPost, "/v1/goals", body, token)
	if response.Code != http.StatusCreated {
		t.Fatalf("create goal status=%d body=%s", response.Code, response.Body.String())
	}
	var decoded struct {
		Goal goalTestView `json:"goal"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded.Goal
}

// Two people with the same goal open must not undo each other's changes to different fields.
func TestGoalUpdateKeepsOmittedFields(t *testing.T) {
	h, _ := goalTestHandler(t)
	h.config.People = ownerTestPeople
	goal := createGoalForTest(t, h, namedPrincipalToken("alice"), `{"project":"widget","name":"Menu","description":"Live","owner":"bob"}`)
	put := func(who, body string) goalResponse {
		t.Helper()
		res := principalRequest(h, http.MethodPut, "/v1/goals/"+goal.ID, body, namedPrincipalToken(who))
		var out struct {
			Goal goalResponse `json:"goal"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || res.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", who, body, res.Code, res.Body.String())
		}
		return out.Goal
	}
	put("alice", `{"name":"Lunch"}`)
	put("alice", `{"closed":true}`)
	got := put("bob", `{"due_date":"2028-02-29"}`)
	if got.Name != "Lunch" || got.Description != "Live" || !got.Closed || got.Owner != "bob" || got.DueDate == nil || *got.DueDate != "2028-02-29" {
		t.Fatalf("a date change undid another edit: %+v", got)
	}
	if got = put("bob", `{"description":"","closed":false}`); got.Name != "Lunch" || got.Description != "" || got.Closed || got.DueDate == nil {
		t.Fatalf("clearing the description and reopening: %+v", got)
	}
}

func TestGoalDescriptionLimit(t *testing.T) {
	h, _ := goalTestHandler(t)
	h.config.MaxRequestBodyBytes = 8192
	actor := namedPrincipalToken("alice")
	limit := strings.Repeat("🌿", 1000)
	goal := createGoalForTest(t, h, actor, `{"project":"widget","name":"Menu","description":"`+limit+`"}`)
	path := "/v1/goals/" + goal.ID
	for method, endpoint := range map[string]string{"POST": "/v1/goals", "PUT": path} {
		body := `{"description":"x` + limit + `"}`
		if method == "POST" {
			body = `{"project":"widget","name":"Too long",` + body[1:]
		}
		res := principalRequest(h, method, endpoint, body, actor)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "1,000 characters") {
			t.Errorf("%s: %d %s", method, res.Code, res.Body.String())
		}
	}
	if res := principalRequest(h, "GET", path, "", actor); !strings.Contains(res.Body.String(), limit) {
		t.Fatal("refused update changed the saved description")
	}
}

func TestGoalAssignment(t *testing.T) {
	h, _ := goalTestHandler(t)
	h.config.People = ownerTestPeople
	path := "/v1/goals"
	call := func(who, method, fields string, status int) goalResponse {
		t.Helper()
		body := ""
		switch method {
		case "POST":
			body = `{"name":"Menu","project":"widget"` + fields + "}"
		case "PUT":
			body = `{"name":"Lunch","closed":false` + fields + "}"
		}
		res := principalRequest(h, method, path, body, namedPrincipalToken(who))
		if res.Code != status {
			t.Fatalf("%s %s %s: %d %s", who, method, body, res.Code, res.Body.String())
		}
		var out struct {
			Goal goalResponse `json:"goal"`
		}
		if status < 300 {
			if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"owner", "owner_name", "due_date", "can_delete"} {
				if !strings.Contains(res.Body.String(), `"`+key+`":`) {
					t.Fatalf("missing %s: %s", key, res.Body.String())
				}
			}
		}
		return out.Goal
	}
	invalid := []string{`,"owner":"gone"`, `,"owner":"unknown"`, `,"owner":5`, `,"due_date":"2026-02-29"`, `,"due_date":true`}
	for _, field := range invalid {
		call("alice", "POST", field, 400)
	}
	if g := call("alice", "POST", "", 201); g.Owner != "" || g.DueDate != nil {
		t.Fatalf("defaults: %+v", g)
	}
	const fields = `,"owner":"bob","due_date":"2028-02-29"`
	g := call("alice", "POST", fields, 201)
	if g.OwnerName != "Bob" || !g.CanDelete || !g.CanEdit {
		t.Fatalf("creator: %+v", g)
	}
	path += "/" + g.ID
	for _, field := range invalid {
		call("alice", "PUT", field, 400)
	}
	call("bob", "DELETE", "", 403)
	h.config.People = nil
	got := call("bob", "PUT", "", 200)
	if got.CanDelete || !got.CanEdit || got.CreatedBy != "" || got.Owner != "bob" || got.OwnerName != "Someone" || got.DueDate == nil || *got.DueDate != "2028-02-29" {
		t.Fatalf("owner after directory change: %+v", got)
	}
	h.config.People = ownerTestPeople
	for _, clear := range []string{`,"owner":null,"due_date":""`, `,"owner":"","due_date":null`} {
		got = call("bob", "PUT", clear, 200)
		if got.CanEdit || got.Owner != "" || got.OwnerName != "" || got.DueDate != nil {
			t.Fatalf("cleared: %+v", got)
		}
		call("bob", "PUT", fields, 403)
		if admin := call("admin", "PUT", fields, 200); !admin.CanDelete || !admin.CanEdit {
			t.Fatalf("admin: %+v", admin)
		}
	}
}

func TestDigestDueGoals(t *testing.T) {
	h, store := goalTestHandler(t)
	today := time.Now().UTC()
	for _, tc := range []struct {
		name, owner string
		days        int
		closed      bool
	}{{"late", "bob", -10, false}, {"today", "bob", 0, false}, {"last", "bob", 7, false}, {"later", "bob", 8, false}, {"closed", "bob", -1, true}, {"other", "alice", 1, false}, {"none", "", 1, false}} {
		g, err := store.CreateGoal("alice", restjobs.GoalInput{Repository: "widget", Name: tc.name, Owner: tc.owner, DueDate: today.AddDate(0, 0, tc.days).Format(time.DateOnly)})
		if err != nil {
			t.Fatal(err)
		}
		if tc.closed {
			if _, err := store.UpdateGoal(g.ID, "alice", false, restjobs.GoalUpdate{Closed: new(true)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, query := range []string{"", "&week_start=2001-01-01"} {
		res := principalRequest(h, "GET", "/v1/digest?tz=UTC"+query, "", namedPrincipalToken("bob"))
		var d digestResponse
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &d) != nil {
			t.Fatal(res.Body.String())
		}
		if query != "" {
			if len(d.DueGoals) > 0 {
				t.Fatal(d.DueGoals)
			}
			continue
		}
		want := map[string]bool{"late": true, "today": false, "last": false}
		for _, g := range d.DueGoals {
			if late, ok := want[g.Name]; !ok || g.Overdue != late || g.ID == "" {
				t.Fatalf("unexpected goal: %+v", g)
			}
			delete(want, g.Name)
		}
		if len(want) > 0 {
			t.Fatal("missing", want)
		}
	}
}

const goalTestBody = `{"project":"widget","name":"Launch the spring menu","description":"Menu is live"}`

// The creator edits and deletes a Goal; a teammate reads it without edit rights
// or creator; operators edit everything; a submitter outside the project sees nothing.
func TestGoalPermissionsAcrossCreatorTeammateOperatorAndOutsider(t *testing.T) {
	handler, manager := goalTestHandler(t)
	created := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	if !created.CanEdit || created.CreatedBy != "alice" || created.Project != "widget" || created.Closed {
		t.Fatalf("creator view = %+v", created)
	}
	path := "/v1/goals/" + created.ID
	update := `{"name":"Spring menu","description":"Done","closed":false}`

	teammate := principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken("bob"))
	if teammate.Code != http.StatusOK || strings.Contains(teammate.Body.String(), `"created_by"`) || strings.Contains(teammate.Body.String(), `"can_edit":true`) {
		t.Fatalf("teammate view status=%d body=%s, want readable with no creator and no edit", teammate.Code, teammate.Body.String())
	}
	if response := principalRequest(handler, http.MethodPut, path, update, namedPrincipalToken("bob")); response.Code != http.StatusForbidden || errorCodeOf(t, response) != "goal_forbidden" {
		t.Fatalf("teammate update status=%d body=%s, want 403 goal_forbidden", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodDelete, path, "", namedPrincipalToken("bob")); response.Code != http.StatusForbidden {
		t.Fatalf("teammate delete status=%d, want 403", response.Code)
	}

	list := principalRequest(handler, http.MethodGet, "/v1/goals?project=widget", "", namedPrincipalToken("bob"))
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), created.ID) {
		t.Fatalf("teammate list status=%d body=%s", list.Code, list.Body.String())
	}

	if response := principalRequest(handler, http.MethodPut, path, update, namedPrincipalToken("alice")); response.Code != http.StatusOK {
		t.Fatalf("creator update status=%d body=%s", response.Code, response.Body.String())
	}
	operator := principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken("admin"))
	if operator.Code != http.StatusOK || !strings.Contains(operator.Body.String(), `"created_by":"alice"`) || !strings.Contains(operator.Body.String(), `"name":"Spring menu"`) {
		t.Fatalf("operator view = %s", operator.Body.String())
	}

	hidden, err := manager.CreateGoal("alice", restjobs.GoalInput{Repository: "gadget", Name: "Hidden project goal"})
	if err != nil {
		t.Fatal(err)
	}
	if response := principalRequest(handler, http.MethodGet, "/v1/goals/"+hidden.ID, "", namedPrincipalToken("bob")); response.Code != http.StatusNotFound {
		t.Fatalf("outsider read status=%d body=%s, want 404", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodGet, "/v1/goals", "", namedPrincipalToken("bob")); strings.Contains(response.Body.String(), hidden.ID) {
		t.Fatalf("outsider list leaks hidden goal: %s", response.Body.String())
	}

	if response := principalRequest(handler, http.MethodDelete, path, "", namedPrincipalToken("admin")); response.Code != http.StatusNoContent {
		t.Fatalf("operator delete status=%d body=%s, want 204", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("deleted goal status=%d, want 404", response.Code)
	}
}

// Only a request's owner, or an operator, moves it; the Goal must be open and in the request's project.
func TestGoalRequestAttachIsOwnerOnlyAndSameProject(t *testing.T) {
	handler, manager := goalTestHandler(t)
	created, _, err := manager.AdmitThreadAs("goal-attach", "alice", restjobs.Request{Repository: "widget", Task: "Plan the menu"})
	if err != nil {
		t.Fatal(err)
	}
	threadID := created.Thread.ID
	goal := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	attachPath := "/v1/threads/" + threadID + "/goal"
	attach := `{"goal_id":"` + goal.ID + `"}`

	if response := principalRequest(handler, http.MethodPut, attachPath, attach, namedPrincipalToken("bob")); response.Code != http.StatusNotFound {
		t.Fatalf("teammate attach status=%d body=%s, want 404", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPut, attachPath, `{}`, namedPrincipalToken("alice")); response.Code != http.StatusBadRequest {
		t.Fatalf("missing goal_id status=%d, want 400", response.Code)
	}
	if response := principalRequest(handler, http.MethodPut, attachPath, attach, namedPrincipalToken("alice")); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"goal":{"id":"`+goal.ID+`"`) {
		t.Fatalf("owner attach status=%d body=%s", response.Code, response.Body.String())
	}
	if detail := principalRequest(handler, http.MethodGet, "/v1/threads/"+threadID, "", namedPrincipalToken("alice")); !strings.Contains(detail.Body.String(), `"goal":{"id":"`+goal.ID+`"`) {
		t.Fatalf("owner thread detail lacks goal: %s", detail.Body.String())
	}
	teammateDetail := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(teammateDetail, httptest.NewRequest(http.MethodGet, "/v1/threads/"+threadID, nil), restserver.Principal{ID: "bob", Role: "submitter"})
	if !strings.Contains(teammateDetail.Body.String(), `"goal":{"id":"`+goal.ID+`"`) {
		t.Fatalf("teammate thread detail lacks readable goal: %s", teammateDetail.Body.String())
	}

	foreign, err := manager.CreateGoal("admin", restjobs.GoalInput{Repository: "gadget", Name: "Other project"})
	if err != nil {
		t.Fatal(err)
	}
	if response := principalRequest(handler, http.MethodPut, attachPath, `{"goal_id":"`+foreign.ID+`"}`, namedPrincipalToken("admin")); response.Code != http.StatusConflict || errorCodeOf(t, response) != "goal_project_mismatch" {
		t.Fatalf("cross-project attach status=%d body=%s, want 409 goal_project_mismatch", response.Code, response.Body.String())
	}

	if response := principalRequest(handler, http.MethodPut, "/v1/goals/"+goal.ID, `{"name":"Launch the spring menu","description":"","closed":true}`, namedPrincipalToken("alice")); response.Code != http.StatusOK {
		t.Fatalf("close goal status=%d body=%s", response.Code, response.Body.String())
	}
	other, _, err := manager.AdmitThreadAs("goal-closed", "alice", restjobs.Request{Repository: "widget", Task: "Late request"})
	if err != nil {
		t.Fatal(err)
	}
	if response := principalRequest(handler, http.MethodPut, "/v1/threads/"+other.Thread.ID+"/goal", attach, namedPrincipalToken("alice")); response.Code != http.StatusConflict || errorCodeOf(t, response) != "goal_closed" {
		t.Fatalf("closed goal attach status=%d body=%s, want 409 goal_closed", response.Code, response.Body.String())
	}

	if response := principalRequest(handler, http.MethodPut, attachPath, `{"goal_id":null}`, namedPrincipalToken("alice")); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"goal":null`) {
		t.Fatalf("detach status=%d body=%s", response.Code, response.Body.String())
	}
	if detail := principalRequest(handler, http.MethodGet, "/v1/threads/"+threadID, "", namedPrincipalToken("alice")); strings.Contains(detail.Body.String(), `"goal"`) {
		t.Fatalf("detached thread still shows goal: %s", detail.Body.String())
	}
}

// A private question needs its holder. Other readers see work, or no ticket at all.
func TestGoalProgressAndPullRequestsFollowTicketAccess(t *testing.T) {
	handler, manager := goalTestHandler(t)
	goal := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	asked := finishedTeammateThread(t, manager, "alice", "widget", "private prompt", restjobs.StatusSucceeded)
	shipped := answeredTeammateThread(t, manager, "alice", "widget", "shipped task", restjobs.StatusSucceeded)
	queued, _, err := manager.AdmitThreadAs("goal-queued", "alice", restjobs.Request{Repository: "widget", Task: "Queued work"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{asked, shipped, queued.Thread.ID} {
		if err := manager.SetThreadGoal("alice", id, goal.ID, "widget", false); err != nil {
			t.Fatal(err)
		}
	}

	for who, want := range map[string]goalProgress{
		"alice": {Total: 3, InProgress: 1, NeedsAttention: 1, Review: 1},
		"admin": {Total: 3, InProgress: 2, Review: 1},
		"bob":   {},
	} {
		token := namedPrincipalToken(who)
		response := principalRequest(handler, http.MethodGet, "/v1/goals/"+goal.ID, "", token)
		var detail goalDetailResponse
		if json.Unmarshal(response.Body.Bytes(), &detail) != nil || detail.Progress != want || len(detail.Requests) != want.Total || len(detail.PullRequests) != want.Review {
			t.Fatalf("%s goal: %s", who, response.Body)
		}
		list := principalRequest(handler, http.MethodGet, "/v1/goals", "", token)
		var out struct{ Goals []goalListItem }
		if json.Unmarshal(list.Body.Bytes(), &out) != nil || len(out.Goals) != 1 || out.Goals[0].Progress != want {
			t.Fatalf("%s list: %s", who, list.Body)
		}
		if who != "alice" && (strings.Contains(response.Body.String(), "needs_answer") || strings.Contains(response.Body.String(), `"queued"`)) {
			t.Errorf("%s saw private state: %s", who, response.Body)
		}
		if who == "alice" && (!strings.Contains(response.Body.String(), `"queued":true`) || detail.PullRequests[0].URL != teammateLink) {
			t.Errorf("missing queue or pull request: %s", response.Body)
		}
	}
}

// A todo ticket in a Goal counts as todo, never as in progress or done, and its
// row reads todo to every viewer. Assigning an agent moves it to in progress.
func TestGoalProgressCountsTodoTicketsSeparately(t *testing.T) {
	handler, manager := goalTestHandler(t)
	goal := createGoalForTest(t, handler, namedPrincipalToken("alice"), goalTestBody)
	ticket, _, err := manager.CreateTicketAs("goal-ticket", "alice", restjobs.Ticket{Repository: "widget", Task: "Plan the launch"})
	if err != nil {
		t.Fatal(err)
	}
	running, _, err := manager.AdmitThreadAs("goal-running", "alice", restjobs.Request{Repository: "widget", Task: "Running work"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ticket.Thread.ID, running.Thread.ID} {
		if err := manager.SetThreadGoal("alice", id, goal.ID, "widget", false); err != nil {
			t.Fatal(err)
		}
	}
	type goalDetail struct {
		Progress json.RawMessage `json:"progress"`
		Requests []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Title  string `json:"title"`
			State  string `json:"state"`
		} `json:"requests"`
	}
	read := func(token string) goalDetail {
		t.Helper()
		response := principalRequest(handler, http.MethodGet, "/v1/goals/"+goal.ID, "", token)
		if response.Code != http.StatusOK {
			t.Fatalf("goal detail status=%d body=%s", response.Code, response.Body.String())
		}
		var decoded goalDetail
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	for _, token := range []string{namedPrincipalToken("alice"), namedPrincipalToken("admin")} {
		detail := read(token)
		if want := `{"total":2,"todo":1,"done":0,"in_progress":1,"needs_attention":0,"review":0,"stopped":0}`; string(detail.Progress) != want {
			t.Fatalf("progress = %s, want %s", detail.Progress, want)
		}
		statuses := map[string]string{}
		for _, row := range detail.Requests {
			statuses[row.ID] = row.Status
			if row.ID == ticket.Thread.ID && (row.State != "todo" || (token == namedPrincipalToken("alice") && row.Title != "Plan the launch")) {
				t.Errorf("todo row = %+v", row)
			}
		}
		if statuses[ticket.Thread.ID] != "todo" || statuses[running.Thread.ID] != "in_progress" {
			t.Fatalf("request statuses = %v, want the ticket todo and the running request in_progress", statuses)
		}
	}
	list := principalRequest(handler, http.MethodGet, "/v1/goals", "", namedPrincipalToken("alice"))
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"progress":{"total":2,"todo":1,"done":0,"in_progress":1,"needs_attention":0,"review":0,"stopped":0}`) {
		t.Fatalf("goal list status=%d body=%s, want the todo count", list.Code, list.Body.String())
	}

	yes := true
	if _, err := manager.MoveThreadAs(ticket.Thread.ID, "alice", false, "", "", &yes); err != nil {
		t.Fatal(err)
	}
	if got := string(read(namedPrincipalToken("alice")).Progress); !strings.Contains(got, `"todo":0,"backlog":1`) {
		t.Fatalf("progress after move = %s", got)
	}
	assignAgent(t, handler, ticket.Thread.ID, "automatic", namedPrincipalToken("alice"), "", http.StatusOK)
	if want := `{"total":2,"todo":0,"done":0,"in_progress":2,"needs_attention":0,"review":0,"stopped":0}`; string(read(namedPrincipalToken("alice")).Progress) != want {
		t.Fatalf("progress after assignment = %s, want %s", read(namedPrincipalToken("alice")).Progress, want)
	}
}

func TestGoalRejectsUnknownFieldsBadNamesAndRouteMisuse(t *testing.T) {
	handler, _ := goalTestHandler(t)
	alice := namedPrincipalToken("alice")
	if response := principalRequest(handler, http.MethodPost, "/v1/goals", `{"project":"widget","name":"x","owner":"bob"}`, alice); response.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d body=%s", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPost, "/v1/goals", `{"project":"widget","name":"   "}`, alice); response.Code != http.StatusBadRequest || errorCodeOf(t, response) != "invalid_goal_name" {
		t.Fatalf("blank name = %d %s", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPost, "/v1/goals", `{"project":"unknown","name":"x"}`, alice); response.Code != http.StatusBadRequest {
		t.Fatalf("unknown project status=%d", response.Code)
	}
	goal := createGoalForTest(t, handler, alice, goalTestBody)
	if response := principalRequest(handler, http.MethodPut, "/v1/goals/"+goal.ID, `{"name":" "}`, alice); response.Code != http.StatusBadRequest || errorCodeOf(t, response) != "invalid_goal_name" {
		t.Fatalf("blank rename status=%d body=%s", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodPost, "/v1/goals/"+goal.ID, `{}`, alice); response.Code != http.StatusNotFound {
		t.Fatalf("post to goal status=%d, want 404 for an unrouted method", response.Code)
	}
	if response := principalRequest(handler, http.MethodGet, "/v1/goals/"+goal.ID+"/extra", "", alice); response.Code != http.StatusNotFound {
		t.Fatalf("nested goal path status=%d, want 404", response.Code)
	}
}
