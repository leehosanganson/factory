package restapi

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

var testAgent = ActingAgent{ID: "0123456789abcdef", Name: "Claude"}

// asAgent makes every dashboard request of the world come from the person's connected agent.
func (w *leakWorld) asAgent(caller leakCaller, method, path, body string) *httptest.ResponseRecorder {
	w.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(WithAgent(r.Context(), testAgent))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		r.Header.Set("Idempotency-Key", w.key())
		r.Header.Set("If-Match", `"1"`)
	}
	recorder := httptest.NewRecorder()
	if caller.id == "admin" {
		w.handler.ServeAsDashboardOperator(recorder, r)
	} else {
		w.handler.ServeAsDashboardSubmitter(recorder, r, restserver.Principal{ID: caller.id, Role: "submitter"})
	}
	return recorder
}

// The list is written out so that opening a route to connected agents is always a decision someone reads.
func TestRoutesOpenToAgents(t *testing.T) {
	want := map[string]string{
		"/v1/notifications":                        "GET",
		"/v1/people":                               "GET",
		"/v1/digest":                               "GET",
		"/v1/project-groups":                       "GET, POST",
		"/v1/project-groups/{id}":                  "PUT",
		"/v1/project-folders/{alias}":              "PUT",
		"/v1/goals":                                "GET, POST",
		"/v1/goals/{id}":                           "GET, PUT",
		"/v1/calendar":                             "GET",
		"/v1/events":                               "POST",
		"/v1/events/{id}":                          "GET, PUT, DELETE",
		"/v1/events/{id}/occurrences/{date}":       "PUT, DELETE",
		"/v1/threads":                              "GET, POST",
		"/v1/threads/{id}":                         "GET",
		"/v1/threads/{id}/entries":                 "GET",
		"/v1/threads/{id}/comments":                "POST",
		"/v1/threads/{id}/complete":                "POST",
		"/v1/threads/{id}/goal":                    "PUT",
		"/v1/threads/{id}/owner":                   "PUT",
		"/v1/threads/{id}/agent":                   "PUT",
		"/v1/threads/{id}/due-date":                "PUT",
		"/v1/threads/{id}/priority":                "PUT",
		"/v1/threads/{id}/labels":                  "PUT",
		"/v1/jobs/{id}":                            "GET",
		"/v1/jobs/{id}/cancel":                     "POST",
		"/v1/folder/notebooks":                     "GET, POST",
		"/v1/folder/notebooks/search":              "GET",
		"/v1/folder/notebooks/{name}/pages":        "GET",
		"/v1/folder/notebooks/{name}/pages/{file}": "GET, PUT",
	}
	got := map[string]string{}
	for _, route := range routes {
		if route.agents == "" {
			continue
		}
		got[route.path] = route.agents
		for _, method := range strings.Split(route.agents, ", ") {
			if !slices.Contains(strings.Split(route.methods, ", "), method) {
				t.Errorf("%s is open to agents for %s, which it does not take", route.path, method)
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("open to agents:\n%v\nwant\n%v", got, want)
	}
}

// Every other route and method answers a connected agent with one refusal, also when an admin connected it.
func TestAgentsAreRefusedEveryOtherRoute(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	for _, route := range routes {
		if route.callers&(dashboardAdmin|dashboardSubmitter) == 0 {
			continue
		}
		path := strings.NewReplacer("{id}", "x", "{name}", openNotebook, "{file}", "p.md", "{alias}", "widget", "{path...}", "x/y").Replace(route.path)
		if strings.Contains(path, "{") {
			path = path[:strings.Index(path, "{")] + "x"
		}
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			if found, _, ok := findRoute(path); ok && found.agentTakes(method) {
				continue
			}
			for _, caller := range []leakCaller{adminHere, aliceHere} {
				if code := w.asAgent(caller, method, path, "{}").Code; code != http.StatusForbidden && code != http.StatusNotFound {
					t.Errorf("%s's agent: %s %s answered %d", caller, method, path, code)
				}
			}
		}
	}
}

func TestAgentTicketNamesTheAgent(t *testing.T) {
	w := newLeakWorld(t)
	filed := w.asAgent(aliceHere, "POST", "/v1/threads", `{"repository":"widget","task":"Tidy the shed","start":false}`)
	var made struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if filed.Code != http.StatusCreated && filed.Code != http.StatusAccepted || json.Unmarshal(filed.Body.Bytes(), &made) != nil || made.Thread.ID == "" {
		t.Fatalf("file %d %s", filed.Code, filed.Body)
	}
	path := "/v1/threads/" + made.Thread.ID
	if answer := w.asAgent(aliceHere, "POST", path+"/comments", `{"body":"I looked at it."}`); answer.Code >= 300 {
		t.Fatalf("comment %d %s", answer.Code, answer.Body)
	}
	if body := w.must(aliceHere, "GET", path, "").Body.String(); !strings.Contains(body, `"via":"Claude","via_for":"Alice`) {
		t.Errorf("ticket does not name the agent: %s", body)
	}
	if body := w.must(aliceHere, "GET", path+"/entries", "").Body.String(); !strings.Contains(body, `"via":"Claude"`) {
		t.Errorf("comment does not name the agent: %s", body)
	}
	if body := w.must(bobHere, "GET", path, "").Body.String(); !strings.Contains(body, `"via":"Claude","via_for":"Alice`) {
		t.Errorf("a teammate does not see the agent: %s", body)
	}
	// A person's own ticket and comment name none.
	own := w.created(aliceHere, "/v1/threads", `{"repository":"widget","task":"Mine","start":false}`)
	w.must(aliceHere, "POST", "/v1/threads/"+own+"/comments", `{"body":"Mine too."}`)
	for _, path := range []string{"/v1/threads/" + own, "/v1/threads/" + own + "/entries"} {
		if body := w.must(aliceHere, "GET", path, "").Body.String(); strings.Contains(body, `"via"`) {
			t.Errorf("%s names an agent: %s", path, body)
		}
	}
	if answer := w.asAgent(aliceHere, "POST", path+"/complete", ""); answer.Code >= 300 {
		t.Errorf("an agent may close a ticket without work: %d %s", answer.Code, answer.Body)
	}
}

func TestAgentStartsWorkOnlyThroughATicket(t *testing.T) {
	w := newLeakWorld(t)
	assertError(t, w.asAgent(aliceHere, "POST", "/v1/threads", `{"repository":"widget","task":"Go"}`), http.StatusForbidden, "agent_not_allowed")
	assertError(t, w.asAgent(aliceHere, "POST", "/v1/threads", `{"repository":"widget","task":"Go","start":true}`), http.StatusForbidden, "agent_not_allowed")
}

// A remark on a finished result must not send the ticket back to work unless the agent says so.
func TestAgentCommentStartsWorkOnlyWhenItSaysSo(t *testing.T) {
	w := newLeakWorld(t)
	thread, _ := w.run("alice", "widget", "Paint the fence")
	path := "/v1/threads/" + thread + "/comments"
	comment := func(body string) (started bool) {
		t.Helper()
		answer := w.asAgent(aliceHere, "POST", path, body)
		if answer.Code != http.StatusOK {
			t.Fatalf("comment %d %s", answer.Code, answer.Body)
		}
		return strings.Contains(answer.Body.String(), `"started_job_id"`)
	}
	w.finish(restjobs.StatusSucceeded, "fence")
	for _, body := range []string{`{"body":"Looks good, thanks"}`, `{"body":"Thanks @codex"}`, `{"body":"Fine","start":false}`} {
		if comment(body) {
			t.Errorf("%s started work", body)
		}
	}
	snapshot, err := w.store.GetThread(thread)
	w.check(err)
	replies, err := w.store.ThreadReplies(context.Background(), thread)
	w.check(err)
	if len(snapshot.Jobs) != 1 || len(replies) != 0 {
		t.Errorf("%d runs and %d replies, want the first run only", len(snapshot.Jobs), len(replies))
	}
	if !comment(`{"body":"Use blue","start":true}`) {
		t.Error("the agent asked for work and none started")
	}
	w.finish(restjobs.StatusFailed, "fence")
	if comment(`{"body":"Never mind"}`) {
		t.Error("a remark on failed work started it again")
	}
	// A person can ask for the same, and starts work when they do not.
	if answer := w.must(aliceHere, "POST", path, `{"body":"Later","start":false}`); strings.Contains(answer.Body.String(), "started_job_id") {
		t.Errorf("a person's note started work: %s", answer.Body)
	}
	if answer := w.must(aliceHere, "POST", path, `{"body":"Again"}`); !strings.Contains(answer.Body.String(), "started_job_id") {
		t.Errorf("a person's comment started nothing: %s", answer.Body)
	}
}

func TestAgentCannotAcceptAResultOrSteer(t *testing.T) {
	w := newLeakWorld(t)
	thread, job := w.run("alice", "widget", "Paint the fence")
	path := "/v1/threads/" + thread
	assertError(t, w.asAgent(aliceHere, "POST", path+"/complete", ""), http.StatusForbidden, "agent_not_allowed") // Still running.
	for _, body := range []string{
		`{"body":"Stop that","steer_job_id":"` + job + `"}`,
		`{"body":"Stop that","steer_job_id":"` + job + `","stop":true}`,
	} {
		assertError(t, w.asAgent(aliceHere, "POST", path+"/comments", body), http.StatusForbidden, "agent_not_allowed")
	}
	w.finish(restjobs.StatusSucceeded, "fence")
	for _, caller := range []leakCaller{aliceHere, adminHere} {
		assertError(t, w.asAgent(caller, "POST", path+"/complete", ""), http.StatusForbidden, "agent_not_allowed")
	}
	if answer := w.ask(bobHere, "GET", path, ""); strings.Contains(answer.Body.String(), "completed_at") {
		t.Errorf("the ticket was closed: %s", answer.Body)
	}
	// A ticket the person may not change says nothing about its work.
	assertError(t, w.asAgent(bobHere, "POST", path+"/complete", ""), http.StatusNotFound, "not_found")
}

// Work that starts while an agent closes a ticket keeps it open, or nobody would look at the result.
func TestAgentCannotCloseATicketWhoseWorkJustStarted(t *testing.T) {
	w := newLeakWorld(t)
	fresh := w.created(aliceHere, "/v1/threads", `{"repository":"widget","task":"Tidy the shed","start":false}`)
	failed, _ := w.run("alice", "widget", "Paint the fence")
	w.finish(restjobs.StatusFailed, "fence")
	for name, thread := range map[string]string{"first run": fresh, "next run": failed} {
		w.store.beforeClose = func() {
			_, _, _, err := w.store.AdmitThreadJobAs(thread, w.key(), "alice", restjobs.Request{Repository: "widget", Task: "Go on"})
			w.check(err)
		}
		assertError(t, w.asAgent(aliceHere, "POST", "/v1/threads/"+thread+"/complete", ""), http.StatusConflict, "thread_changed")
		snapshot, err := w.store.GetThread(thread)
		w.check(err)
		if snapshot.Thread.CompletedAt != nil {
			t.Errorf("%s: the ticket was closed", name)
		}
	}
}

// The main folder decides who sees a project, so an agent can neither choose it nor move it away.
func TestAgentCannotChangeWhoSeesAProject(t *testing.T) {
	w := newLeakWorld(t)
	w.addNotebooks()
	assertError(t, w.asAgent(aliceHere, "POST", groupsPath, `{"name":"Plan","folder":"widget"}`), http.StatusForbidden, "agent_not_allowed")
	w.wantSees(aliceHere)
	id := w.group(aliceHere, "Plan", "widget", openNotebook)
	assertError(t, w.asAgent(aliceHere, "PUT", groupsPath+"/"+id, `{"name":"Plan","main":"`+openNotebook+`","revision":1}`), http.StatusForbidden, "agent_not_allowed")
	assertError(t, w.asAgent(aliceHere, "PUT", "/v1/project-folders/widget", moveBody("", id)), http.StatusForbidden, "agent_not_allowed")
	w.wantSees(aliceHere, "Plan*: widget(main) "+openNotebook)
	// It may rename the project and move other folders.
	if answer := w.asAgent(aliceHere, "PUT", groupsPath+"/"+id, `{"name":"Plans","revision":1}`); answer.Code != http.StatusOK {
		t.Fatalf("rename %d %s", answer.Code, answer.Body)
	}
	if answer := w.asAgent(aliceHere, "PUT", "/v1/project-folders/"+openNotebook, moveBody("", id)); answer.Code != http.StatusOK {
		t.Fatalf("move %d %s", answer.Code, answer.Body)
	}
	w.wantSees(aliceHere, "Plans*: widget(main)")
}

// An agent sees what its person sees. A limited project is a missing one, whatever the agent asks.
func TestAgentSeesNoMoreThanItsPerson(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedWork()
	w.limit("alice")
	for _, path := range []string{"/v1/threads?scope=project", "/v1/digest", "/v1/goals", groupsPath, "/v1/notifications", "/v1/folder/notebooks", "/v1/people"} {
		if body := w.asAgent(bobHere, "GET", path, "").Body.String(); strings.Contains(body, leakMarker) {
			t.Errorf("%s tells bob's agent about the limited project: %s", path, body)
		}
	}
	answer := w.asAgent(bobHere, "POST", "/v1/threads", `{"repository":"`+limitedProject+`","task":"Look","start":false}`)
	missing := w.asAgent(bobHere, "POST", "/v1/threads", `{"repository":"no-such","task":"Look","start":false}`)
	if answer.Code != missing.Code || answer.Body.String() != missing.Body.String() {
		t.Errorf("a limited project answers %d %s, a missing one %d %s", answer.Code, answer.Body, missing.Code, missing.Body)
	}
}

// sendAgent is send from admin's connected agent.
func (x *liveHarness) sendAgent(method, path, body string) (int, []byte) {
	x.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(WithAgent(r.Context(), testAgent))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	x.handler.ServeAsDashboardOperator(w, r)
	return w.Code, w.Body.Bytes()
}

const agentPagePath = "/v1/folder/notebooks/plan/pages/welcome.md"

func pageBody(content, base string) string {
	data, _ := json.Marshal(map[string]string{"content": content, "base_hash": base})
	return string(data)
}

func TestAgentPageChangeWaitsForAPerson(t *testing.T) {
	const before, after = "# Shed\n\nBuy nails.\n\nPaint it.\n", "# Shed\n\nBuy screws.\n\nPaint it.\n"
	x := newLiveHarness(t, before)
	status, data := x.sendAgent("PUT", agentPagePath, pageBody(after, textHash(before)))
	if status != http.StatusOK || string(data) != "{\"suggested\":1}\n" {
		t.Fatalf("propose %d %s", status, data)
	}
	if x.pages.disk() != before || x.pages.saveCount() != 0 {
		t.Fatalf("the page changed without a person: %q", x.pages.disk())
	}
	snapshot := x.open("admin")
	if snapshot.Text != before || len(snapshot.Suggestions) != 1 {
		t.Fatalf("snapshot %+v", snapshot)
	}
	suggestion := snapshot.Suggestions[0]
	if suggestion.Author.Kind != livepage.KindAgent || !strings.HasPrefix(suggestion.Author.Name, "Claude") || suggestion.Status != livepage.SuggestionOpen {
		t.Fatalf("suggestion %+v", suggestion)
	}
	status, _, data = x.send("admin", http.MethodPost, livePath+"/suggestions/"+suggestion.ID+"/keep", "k1", `{"epoch":"`+snapshot.Epoch+`"}`)
	if status != http.StatusOK || x.open("admin").Text != after {
		t.Fatalf("keep %d %s, text %q", status, data, x.open("admin").Text)
	}
	x.save("admin", snapshot, "s1")
	credits := projectsfolder.DecodeContributors(x.pages.credits[len(x.pages.credits)-1])
	if x.pages.disk() != after || len(credits) != 1 || credits[0].Person != "admin" || !strings.HasPrefix(credits[0].Label, "Claude") || credits[0].Direct {
		t.Fatalf("saved %q by %+v", x.pages.disk(), credits)
	}
}

// The history refuses a name with @, < or >, and would then lose who made the change.
func TestAgentPageCreditKeepsAPersonsUnusualName(t *testing.T) {
	x := newLiveHarness(t, "One\n")
	x.handler.config.People = []Person{{ID: "admin", Name: "Mira <the> @boss"}}
	if status, data := x.sendAgent("PUT", agentPagePath, pageBody("Two\n", textHash("One\n"))); status != http.StatusOK {
		t.Fatalf("propose %d %s", status, data)
	}
	snapshot := x.open("admin")
	x.send("admin", http.MethodPost, livePath+"/suggestions/"+snapshot.Suggestions[0].ID+"/keep", "k1", `{"epoch":"`+snapshot.Epoch+`"}`)
	x.save("admin", snapshot, "s1")
	credits := projectsfolder.DecodeContributors(x.pages.credits[len(x.pages.credits)-1])
	if len(credits) != 1 || credits[0].Label != "Claude, for Mira the boss" {
		t.Fatalf("saved by %+v", credits)
	}
}

func TestAgentPageChangeNeedsTheNewestText(t *testing.T) {
	const before = "One\n"
	x := newLiveHarness(t, before)
	status, data := x.sendAgent("PUT", agentPagePath, pageBody("Two\n", textHash("Older\n")))
	if status != http.StatusConflict || !strings.Contains(string(data), "page_changed") {
		t.Fatalf("old text %d %s", status, data)
	}
	// What a person typed and has not saved counts too, and is not lost.
	snapshot := x.open("admin")
	x.mustStep("admin", snapshot, 0, "s1", `[4,[0,"Mine",""]]`)
	status, data = x.sendAgent("PUT", agentPagePath, pageBody("Two\n", textHash(before)))
	if status != http.StatusConflict || !strings.Contains(string(data), "page_changed") {
		t.Fatalf("unsaved text %d %s", status, data)
	}
	if !strings.Contains(x.pages.disk(), "Mine") || strings.Contains(x.open("admin").Text, "Two") {
		t.Fatalf("disk %q, page %q", x.pages.disk(), x.open("admin").Text)
	}
}

func TestAgentCreatesAPageInItsOwnName(t *testing.T) {
	x := newLiveHarness(t, "One\n")
	status, data := x.sendAgent("PUT", "/v1/folder/notebooks/plan/pages/tools.md", pageBody("# Tools\n", ""))
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("create %d %s", status, data)
	}
	credits := projectsfolder.DecodeContributors(x.pages.credits[0])
	if len(credits) != 1 || !credits[0].Direct || credits[0].Label != "Claude" || credits[0].Person != "admin" {
		t.Fatalf("credits %+v", credits)
	}
	version := x.handler.pageVersion(projectsfolder.Version{Credits: x.pages.credits[0]}, "someone-else", false)
	if !strings.HasPrefix(version.Who, "Claude, for ") || strings.Contains(version.Who, "approved") || len(version.Makers) != 1 || version.Makers[0] != (pageMaker{Name: version.Who, Direct: true}) {
		t.Fatalf("the history says %q %+v", version.Who, version.Makers)
	}
}
