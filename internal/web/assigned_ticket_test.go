package restweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// assignedTicketFixture serves the real API behind the dashboard for the operator admin and the teammates
// alice, bob and dana. Only the project widget may be read; "secret" is known to no one but its people.
type assignedTicketFixture struct {
	manager *restjobs.LocalManager
	handler http.Handler
	session map[string]webSession
}

func newAssignedTicketFixture(t *testing.T, configure ...func(*restapi.Config)) assignedTicketFixture {
	t.Helper()
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 32, MaxConcurrentJobs: 1, MaxRecords: 64, MaxEventsPerJob: 16})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keyPath, verifierPath := dir+"/key", dir+"/principals.json"
	if err := os.WriteFile(keyPath, []byte("legacy-web-test-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	names := []string{"admin", "alice", "bob", "dana"}
	var verifiers []any
	var principals []restserver.PrincipalConfig
	var people []restapi.Person
	for _, name := range names {
		role := "submitter"
		if name == "admin" {
			role = "operator"
		}
		digest := sha256.Sum256([]byte(name + "-token-for-tests"))
		verifiers = append(verifiers, map[string]string{"id": name, "token_sha256": hex.EncodeToString(digest[:])})
		principals = append(principals, restserver.PrincipalConfig{ID: name, Role: role, TokenFile: verifierPath, Enabled: true})
		people = append(people, restapi.Person{ID: name, Name: strings.ToUpper(name[:1]) + name[1:], Role: role, Enabled: true})
	}
	verifier, _ := json.Marshal(map[string]any{"version": 1, "principals": verifiers})
	if err := os.WriteFile(verifierPath, verifier, 0o600); err != nil {
		t.Fatal(err)
	}
	resolver, err := restserver.LoadPrincipalResolver(restserver.Config{APIKeyFile: keyPath, Principals: principals})
	if err != nil {
		t.Fatal(err)
	}
	config := restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, DashboardOperatorID: "admin", People: people, Ready: func() bool { return true }}
	for _, change := range configure {
		change(&config)
	}
	api, err := restapi.New(manager, resolver.APIKey(), config)
	if err != nil {
		t.Fatal(err)
	}
	fixture := assignedTicketFixture{manager: manager, handler: New(api, "admin"), session: map[string]webSession{}}
	for _, name := range names {
		login := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/login", strings.NewReader(url.Values{"token": {name + "-token-for-tests"}}.Encode()))
		login.Header.Set("Origin", "https://factory.example")
		login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		fixture.handler.ServeHTTP(w, login)
		var reply map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
		if w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
			t.Fatalf("sign in %s = %d %s", name, w.Code, w.Body)
		}
		fixture.session[name] = webSession{cookie: w.Result().Cookies()[0], csrf: stringField(reply, "csrf")}
	}
	return fixture
}

// call sends one dashboard request as who, with a new idempotency key.
func (f assignedTicketFixture) call(t *testing.T, who, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "https://factory.example/ui/api/v1"+path, strings.NewReader(body))
	if method != http.MethodGet && body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Origin", "https://factory.example")
	r.Header.Set("Idempotency-Key", hex.EncodeToString([]byte(t.Name() + who + method + path + body))[:64])
	r.Header.Set("X-CSRF-Token", f.session[who].csrf)
	r.AddCookie(f.session[who].cookie)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func (f assignedTicketFixture) want(t *testing.T, who, method, path, body string, status int) string {
	t.Helper()
	w := f.call(t, who, method, path, body)
	if w.Code != status {
		t.Errorf("%s %s %s = %d %s, want %d", who, method, path, w.Code, w.Body, status)
	}
	return w.Body.String()
}

// ticket creates a ticket as the person, directly in the store so its project need not be readable.
func (f assignedTicketFixture) ticket(t *testing.T, creator, key, repository, task string) string {
	t.Helper()
	snapshot, _, err := f.manager.CreateTicketAs(key, creator, restjobs.Ticket{Repository: repository, Task: task})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot.Thread.ID
}

type listedTicket struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Task  string `json:"task"`
	Mine  bool   `json:"mine"`
}

func (f assignedTicketFixture) list(t *testing.T, who, query string) []listedTicket {
	t.Helper()
	var page struct {
		Threads []listedTicket `json:"threads"`
	}
	if body := f.want(t, who, http.MethodGet, "/threads"+query, "", http.StatusOK); json.Unmarshal([]byte(body), &page) != nil {
		t.Fatalf("list for %s = %s", who, body)
	}
	return page.Threads
}

func (f assignedTicketFixture) onBoard(t *testing.T, who, id string) bool {
	t.Helper()
	return slices.ContainsFunc(f.list(t, who, ""), func(row listedTicket) bool { return row.ID == id })
}

func (f assignedTicketFixture) assignedNotices(t *testing.T, who, id string) int {
	t.Helper()
	var page struct {
		Notifications []struct {
			ThreadID string `json:"thread_id"`
			Status   string `json:"status"`
		} `json:"notifications"`
	}
	if body := f.want(t, who, http.MethodGet, "/notifications", "", http.StatusOK); json.Unmarshal([]byte(body), &page) != nil {
		t.Fatalf("inbox for %s = %s", who, body)
	}
	count := 0
	for _, notice := range page.Notifications {
		if notice.ThreadID == id && notice.Status == "assigned" {
			count++
		}
	}
	return count
}

// assignedTicketRoutes is every dashboard route that names one ticket.
func assignedTicketRoutes(id, other string) []struct{ method, path, body string } {
	path := "/threads/" + id
	return []struct{ method, path, body string }{
		{http.MethodGet, path, ""},
		{http.MethodGet, path + "/entries", ""},
		{http.MethodPost, path + "/comments", `{"body":"hello"}`},
		{http.MethodPut, path + "/due-date", `{"due_date":"2027-01-31"}`},
		{http.MethodPut, path + "/priority", `{"priority":"high"}`},
		{http.MethodPut, path + "/labels", `{"labels":["Design"]}`},
		{http.MethodPut, path + "/assets/A-1", ""},
		{http.MethodDelete, path + "/assets/A-1", ""},
		{http.MethodPut, path + "/position", `{"above":"` + other + `"}`},
		{http.MethodPut, path + "/goal", `{"goal_id":null}`},
		{http.MethodPut, path + "/agent", `{"agent":""}`},
		{http.MethodPut, path + "/owner", `{"owner":"bob"}`},
		{http.MethodPost, path + "/complete", ""},
	}
}

func TestAssignedTicketIsTheAssigneesOwn(t *testing.T) {
	f := newAssignedTicketFixture(t)
	const task = "Order the new chairs\nThe budget code is 4411."
	id := f.ticket(t, "alice", "chairs", "secret", task)
	other := f.ticket(t, "alice", "desks", "secret", "Order the desks\nPrivate too.")
	bobs := f.ticket(t, "bob", "bobs", "secret", "Something of Bob's")
	path := "/threads/" + id

	if f.onBoard(t, "bob", id) {
		t.Fatal("bob lists the ticket before it is assigned to him")
	}
	f.want(t, "bob", http.MethodGet, path, "", http.StatusNotFound)
	f.want(t, "alice", http.MethodPut, path+"/owner", `{"owner":"bob"}`, http.StatusOK)

	rows := f.list(t, "bob", "")
	if len(rows) != 2 || !slices.ContainsFunc(rows, func(row listedTicket) bool {
		return row.ID == id && row.Title == "Order the new chairs" && row.Task == task
	}) {
		t.Fatalf("bob's board = %+v, want his own ticket and the assigned one with its text", rows)
	}
	if got := f.assignedNotices(t, "bob", id); got != 1 {
		t.Fatalf("bob's assignment notices = %d, want 1", got)
	}
	if inbox := f.want(t, "bob", http.MethodGet, "/notifications", "", http.StatusOK); !strings.Contains(inbox, `"title":"Order the new chairs"`) || strings.Contains(inbox, "budget code") {
		t.Fatalf("bob's inbox = %s, want the title only", inbox)
	}
	f.want(t, "alice", http.MethodPut, path+"/owner", `{"owner":"bob"}`, http.StatusOK)
	if got := f.assignedNotices(t, "bob", id); got != 1 {
		t.Fatalf("notices after assigning him again = %d, want 1", got)
	}
	detail := f.want(t, "bob", http.MethodGet, path, "", http.StatusOK)
	if !strings.Contains(detail, "budget code") || strings.Contains(detail, "read_only") {
		t.Fatalf("bob's detail = %s, want the ticket text and no read-only mark", detail)
	}
	for _, route := range assignedTicketRoutes(id, bobs) {
		if strings.HasSuffix(route.path, "/complete") {
			continue
		}
		want := http.StatusOK
		if route.method == http.MethodDelete {
			want = http.StatusNoContent
		}
		if w := f.call(t, "bob", route.method, route.path, route.body); w.Code != want {
			t.Errorf("bob %s %s = %d %s, want %d", route.method, route.path, w.Code, w.Body, want)
		}
	}
	// The assignment opens one ticket, not the creator's others.
	for _, route := range assignedTicketRoutes(other, bobs) {
		f.want(t, "bob", route.method, route.path, route.body, http.StatusNotFound)
	}
	f.want(t, "bob", http.MethodPut, path+"/position", `{"above":"`+other+`"}`, http.StatusNotFound)

	completed := f.want(t, "bob", http.MethodPost, path+"/complete", "", http.StatusOK)
	if strings.Contains(completed, "submitted_by") {
		t.Fatalf("complete answered the raw ticket: %s", completed)
	}
	if snapshot, err := f.manager.GetThread(id); err != nil || snapshot.Thread.CompletedBy != "bob" {
		t.Fatalf("completed by %q (%v), want bob", snapshot.Thread.CompletedBy, err)
	}
	if !f.onBoard(t, "alice", id) || !strings.Contains(f.want(t, "alice", http.MethodGet, path, "", http.StatusOK), "budget code") {
		t.Fatal("the creator lost the ticket they assigned")
	}
}

func TestUnrelatedTeammateGetsNotFoundOnEveryTicketRoute(t *testing.T) {
	f := newAssignedTicketFixture(t)
	id := f.ticket(t, "alice", "private", "secret", "Private work\nWith details.")
	danas := f.ticket(t, "dana", "danas", "secret", "Something of Dana's")
	f.want(t, "alice", http.MethodPut, "/threads/"+id+"/owner", `{"owner":"bob"}`, http.StatusOK)

	missing := assignedTicketRoutes("thr_missing", danas)
	for i, route := range assignedTicketRoutes(id, danas) {
		body := f.want(t, "dana", route.method, route.path, route.body, http.StatusNotFound)
		if unknown := f.want(t, "dana", missing[i].method, missing[i].path, missing[i].body, http.StatusNotFound); body != unknown {
			t.Errorf("%s %s answers %s, but %s for a ticket that does not exist", route.method, route.path, body, unknown)
		}
	}
	f.want(t, "dana", http.MethodPut, "/threads/"+id+"/agent", `{"agent":"automatic"}`, http.StatusNotFound)
	f.want(t, "dana", http.MethodPost, "/threads/"+id+"/jobs", `{"repository":"widget","task":"More"}`, http.StatusNotFound)
	f.want(t, "dana", http.MethodPost, "/threads/"+id+"/merge", "", http.StatusNotFound)
	f.want(t, "dana", http.MethodPut, "/threads/"+danas+"/position", `{"above":"`+id+`"}`, http.StatusNotFound)
	if f.onBoard(t, "dana", id) || f.assignedNotices(t, "dana", id) != 0 {
		t.Error("dana's board or Inbox names the ticket")
	}
	if strings.Contains(f.want(t, "dana", http.MethodGet, "/threads", "", http.StatusOK), id) {
		t.Error("dana's list names the ticket")
	}
	if strings.Contains(f.want(t, "dana", http.MethodGet, "/digest", "", http.StatusOK), id) {
		t.Error("dana's digest names the ticket")
	}
	if !strings.Contains(f.want(t, "bob", http.MethodGet, "/digest", "", http.StatusOK)+f.want(t, "bob", http.MethodGet, "/threads", "", http.StatusOK), id) {
		t.Error("bob's own board does not name the ticket")
	}
}

func TestDashboardReassignedReply(t *testing.T) {
	f := newAssignedTicketFixture(t)
	for repo, want := range map[string]int{"secret": 404, "widget": 200} {
		id := f.ticket(t, "alice", repo, repo, "Work")
		f.want(t, "alice", "PUT", "/threads/"+id+"/owner", `{"owner":"bob"}`, 200)
		_, err := f.manager.AddComment(t.Context(), restjobs.Comment{ThreadID: id, Key: "ask", Author: "bob", Body: "@pi question", Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi"}}}, Reply: &restjobs.ReplyPolicy{Repository: repo, ReadyAgents: []string{"pi"}}})
		if err != nil {
			t.Fatal(err)
		}
		replies, err := f.manager.ThreadReplies(t.Context(), id)
		if err != nil || len(replies) != 1 {
			t.Fatalf("replies: %+v %v", replies, err)
		}
		path := "/jobs/" + replies[0].JobID
		f.want(t, "bob", "GET", path, "", 200)
		f.want(t, "alice", "PUT", "/threads/"+id+"/owner", `{"owner":"dana"}`, 200)
		f.want(t, "bob", "GET", path, "", want)
		if want == 404 {
			f.want(t, "bob", "POST", path+"/cancel", "", 404)
		}
	}
}

func TestDashboardWaitingHidesUnknownAgent(t *testing.T) {
	f := newAssignedTicketFixture(t)
	id := f.ticket(t, "alice", "unknown", "widget", "Work")
	if _, _, _, err := f.manager.AdmitThreadJobAs(id, "first", "alice", restjobs.Request{Repository: "widget", Task: "Work", Agent: "private-agent"}); err != nil {
		t.Fatal(err)
	}
	f.want(t, "alice", "PUT", "/threads/"+id+"/owner", `{"owner":"bob"}`, 200)
	for _, path := range []string{"/threads", "/threads/" + id} {
		body := f.want(t, "bob", "GET", path, "", 200)
		if !strings.Contains(body, id) || strings.Contains(body, "private-agent") {
			t.Errorf("assignee %s: %s", path, body)
		}
	}
}

func TestReassignedTicketLeavesTheFormerAssignee(t *testing.T) {
	f := newAssignedTicketFixture(t)
	hidden := f.ticket(t, "alice", "hidden", "secret", "Hidden work\nWith details.")
	shared := f.ticket(t, "alice", "shared", "widget", "Shared work\nWith private details.")
	own := f.ticket(t, "bob", "own", "secret", "Bob's own work")
	var job string
	for _, id := range []string{hidden, shared, own} {
		creator := "alice"
		if id == own {
			creator = "bob"
		}
		f.want(t, creator, http.MethodPut, "/threads/"+id+"/owner", `{"owner":"bob"}`, http.StatusOK)
		if id != own {
			f.want(t, "alice", http.MethodPost, "/threads/"+id+"/comments", `{"body":"Please look"}`, http.StatusOK)
		}
		if id == hidden {
			_, run, _, err := f.manager.AdmitThreadJobAs(id, "first", "bob", restjobs.Request{Repository: "secret", Task: "Hidden work\nWith details."})
			if err != nil {
				t.Fatal(err)
			}
			job = run.ID
			f.want(t, "bob", http.MethodGet, "/jobs/"+job, "", http.StatusOK)
		}
		f.want(t, "bob", http.MethodPut, "/threads/"+id+"/owner", `{"owner":"dana"}`, http.StatusOK)
		if f.assignedNotices(t, "bob", id) != 0 || f.assignedNotices(t, "dana", id) != 1 {
			t.Errorf("notices for %s: bob %d, dana %d, want 0 and 1", id, f.assignedNotices(t, "bob", id), f.assignedNotices(t, "dana", id))
		}
	}
	for _, path := range []string{"/jobs", "/jobs/" + job, "/jobs/" + job + "/events", "/jobs/" + job + "/history", "/jobs/" + job + "/download", "/jobs/" + job + "/files?path=index.html"} {
		f.want(t, "bob", http.MethodGet, path, "", http.StatusNotFound)
	}
	f.want(t, "bob", http.MethodPost, "/jobs/"+job+"/cancel", "", http.StatusNotFound)
	f.want(t, "bob", http.MethodPost, "/threads/"+hidden+"/comments", `{"body":"stop","steer_job_id":"`+job+`"}`, http.StatusNotFound)
	f.want(t, "alice", http.MethodGet, "/jobs/"+job, "", http.StatusOK)
	// The comment notice stays, but it no longer names a ticket that bob may not open.
	if inbox := f.want(t, "bob", http.MethodGet, "/notifications", "", http.StatusOK); !strings.Contains(inbox, hidden) || strings.Contains(inbox, "Hidden work") || !strings.Contains(inbox, `"title":"Shared work"`) {
		t.Errorf("former assignee's inbox = %s", inbox)
	}
	danas := f.ticket(t, "bob", "neighbour", "secret", "Neighbour")
	for _, route := range assignedTicketRoutes(hidden, danas) {
		f.want(t, "bob", route.method, route.path, route.body, http.StatusNotFound)
	}
	if f.onBoard(t, "bob", hidden) || f.onBoard(t, "bob", shared) {
		t.Error("the former assignee still lists the ticket")
	}
	// The project still lets bob read this one, as before it was assigned to him: title, no text, no control.
	detail := f.want(t, "bob", http.MethodGet, "/threads/"+shared, "", http.StatusOK)
	if !strings.Contains(detail, `"read_only":true`) || !strings.Contains(detail, "Shared work") || strings.Contains(detail, "private details") {
		t.Errorf("former assignee's project view = %s", detail)
	}
	f.want(t, "bob", http.MethodPost, "/threads/"+shared+"/complete", "", http.StatusNotFound)
	// A creator keeps their own ticket when it moves on.
	if !f.onBoard(t, "bob", own) {
		t.Error("bob lost the ticket he created")
	}
	f.want(t, "bob", http.MethodPost, "/threads/"+own+"/complete", "", http.StatusOK)
}

func TestTeammateAndOperatorCompleteThroughTheDashboard(t *testing.T) {
	f := newAssignedTicketFixture(t)
	for _, tc := range []struct{ creator, owner, by string }{
		{"alice", "", "alice"}, {"alice", "bob", "alice"}, {"alice", "bob", "bob"}, {"alice", "", "admin"}, {"admin", "bob", "bob"},
	} {
		id := f.ticket(t, tc.creator, "complete-"+tc.creator+tc.owner+tc.by, "secret", "Finish it")
		f.want(t, tc.creator, http.MethodPut, "/threads/"+id+"/owner", `{"owner":"`+tc.owner+`"}`, http.StatusOK)
		f.want(t, "dana", http.MethodPost, "/threads/"+id+"/complete", "", http.StatusNotFound)
		f.want(t, tc.by, http.MethodPost, "/threads/"+id+"/complete", "", http.StatusOK)
		if snapshot, _ := f.manager.GetThread(id); snapshot.Thread.CompletedBy != tc.by {
			t.Errorf("%+v completed by %q", tc, snapshot.Thread.CompletedBy)
		}
	}
}

func TestEveryoneWhoMayOpenATicketSeesItsTitle(t *testing.T) {
	f := newAssignedTicketFixture(t)
	id := f.ticket(t, "alice", "one-line", "widget", "Call the landlord")
	long := f.ticket(t, "alice", "two-lines", "widget", "Book a room\nPRIVATE-DETAIL")
	rows := f.list(t, "admin", "")
	for _, want := range []listedTicket{{ID: id, Title: "Call the landlord"}, {ID: long, Title: "Book a room"}} {
		if !slices.Contains(rows, want) {
			t.Errorf("the operator lists %+v, want %+v", rows, want)
		}
	}
	for _, who := range []string{"admin", "dana"} {
		detail := f.want(t, who, http.MethodGet, "/threads/"+long, "", http.StatusOK)
		if !strings.Contains(detail, `"title":"Book a room"`) || strings.Contains(detail, "PRIVATE-DETAIL") {
			t.Errorf("%s opens %s, want the title without the text", who, detail)
		}
	}
}

// An agent the assignee starts runs under the assignee's name and only in a project they may use.
func TestAssigneeStartsAnAgentAsThemselves(t *testing.T) {
	f := newAssignedTicketFixture(t)
	id := f.ticket(t, "alice", "run", "widget", "Write the page\nSECRET-BRIEF")
	closed := f.ticket(t, "alice", "closed-project", "secret", "Write the other page")
	for _, ticket := range []string{id, closed} {
		f.want(t, "alice", http.MethodPut, "/threads/"+ticket+"/owner", `{"owner":"bob"}`, http.StatusOK)
	}
	f.want(t, "bob", http.MethodPut, "/threads/"+closed+"/agent", `{"agent":"automatic"}`, http.StatusBadRequest)
	if snapshot, _ := f.manager.GetThread(closed); len(snapshot.Jobs) != 0 {
		t.Fatal("an agent started in a project the server does not offer")
	}
	f.want(t, "bob", http.MethodPut, "/threads/"+id+"/agent", `{"agent":"automatic"}`, http.StatusOK)
	snapshot, err := f.manager.GetThread(id)
	if err != nil || len(snapshot.Jobs) != 1 || snapshot.Jobs[0].Submitter != "bob" {
		t.Fatalf("jobs = %+v (%v), want one started by bob", snapshot.Jobs, err)
	}
	jobPath := "/jobs/" + snapshot.Jobs[0].ID
	for _, who := range []string{"alice", "bob"} {
		if detail := f.want(t, who, http.MethodGet, "/threads/"+id, "", http.StatusOK); !strings.Contains(detail, `"specification"`) {
			t.Errorf("%s reads %s, want the run in full", who, detail)
		}
		f.want(t, who, http.MethodGet, jobPath, "", http.StatusOK)
	}
	f.want(t, "dana", http.MethodGet, jobPath, "", http.StatusNotFound)
	f.want(t, "dana", http.MethodPost, jobPath+"/cancel", "{}", http.StatusNotFound)
}

// A run the creator started stays the creator's: the assignee reads what the ticket asks for in the discussion and
// sees the outcome, but gets neither the Job nor its controls.
func TestCreatorsRunStaysPrivateFromTheAssignee(t *testing.T) {
	f := newAssignedTicketFixture(t)
	admitted, _, err := f.manager.AdmitThreadAs("creators-run", "alice", restjobs.Request{Repository: "secret", Task: "Write the page\nSECRET-BRIEF"})
	if err != nil {
		t.Fatal(err)
	}
	id, job := admitted.Thread.ID, admitted.Jobs[0].ID
	f.want(t, "alice", http.MethodPut, "/threads/"+id+"/owner", `{"owner":"bob"}`, http.StatusOK)
	detail := f.want(t, "bob", http.MethodGet, "/threads/"+id, "", http.StatusOK)
	if !strings.Contains(detail, `"title":"Write the page"`) || strings.Contains(detail, "SECRET-BRIEF") || strings.Contains(detail, "read_only") {
		t.Errorf("bob's detail = %s", detail)
	}
	if entries := f.want(t, "bob", http.MethodGet, "/threads/"+id+"/entries", "", http.StatusOK); !strings.Contains(entries, "SECRET-BRIEF") || strings.Contains(entries, "steerable_job_id") {
		t.Errorf("bob's discussion = %s", entries)
	}
	f.want(t, "bob", http.MethodGet, "/jobs/"+job, "", http.StatusNotFound)
	f.want(t, "bob", http.MethodPost, "/jobs/"+job+"/cancel", "{}", http.StatusNotFound)
	f.want(t, "bob", http.MethodGet, "/jobs/"+job+"/download", "", http.StatusNotFound)
	f.want(t, "bob", http.MethodPost, "/threads/"+id+"/comments", `{"body":"stop","steer_job_id":"`+job+`"}`, http.StatusForbidden)
}
