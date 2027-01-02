package restweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// agentController runs accounts, tickets and agent keys on one durable store.
func agentController(t *testing.T, database sessionDatabase, configure ...func(*restapi.Config)) *controller {
	t.Helper()
	dir := t.TempDir()
	if err := createSetupAccount(dir, "admin", "owner", teammateOperatorPassword); err != nil {
		t.Fatal(err)
	}
	c := &controller{database: database}
	c.build = func() *Handler {
		accounts := restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil)
		h := testWebHandlerWithProvider(t, c.store.(restjobs.Manager), "", func(config *restapi.Config) {
			config.LivePeople = func() []restapi.Person {
				people := []restapi.Person{{ID: "admin", Name: "Olive Owner", Role: "operator", Enabled: true}}
				for _, teammate := range accounts.Teammates() {
					people = append(people, restapi.Person{ID: teammate.PrincipalID, Name: teammate.Name, Role: "submitter", Enabled: teammate.Enabled})
				}
				return people
			}
			for _, change := range configure {
				change(config)
			}
		}).(*Handler)
		h.accounts = accounts
		return h
	}
	c.startAgents()
	return c
}

func (c *controller) startAgents() {
	c.store = c.database.open()
	c.Handler = c.build()
	c.KeepSessions(c.store)
	c.KeepAgentKeys(c.store.(restjobs.AgentKeyStore))
}

// connect makes a key for the signed-in person's agent, which may do all that a connected agent can.
func (c *controller) connect(t *testing.T, person webSession, name string) (id, key string) {
	t.Helper()
	return c.connectWith(t, person, name, restjobs.AgentKeyWrite, "")
}

// connectWith is connect with a choice of access and project.
func (c *controller) connectWith(t *testing.T, person webSession, name, access, project string) (id, key string) {
	t.Helper()
	w := person.send(t, c, http.MethodPost, agentsPath, `{"name":"`+name+`","access":"`+access+`","project_id":"`+project+`"}`)
	var reply struct {
		Agent agentView `json:"agent"`
		Key   string    `json:"key"`
	}
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Agent.Name != name || !strings.HasPrefix(reply.Key, agentKeyPrefix) {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	return reply.Agent.ID, reply.Key
}

// teammate adds a person who has chosen their password, and signs them in.
func (c *controller) teammate(t *testing.T, owner webSession, username string) webSession {
	t.Helper()
	starting := addTeammate(t, c, owner, username)
	first := mustSignIn(t, c, username, starting)
	w := first.send(t, c, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("choose a password: %d %s", w.Code, w.Body)
	}
	return mustSignIn(t, c, username, teammateNewPassword)
}

func mcpRequest(key, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "https://factory.example"+agentMCPPath, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	return r
}

func ask(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const listToolsCall = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

// useTool calls a tool with the key and returns what the agent reads.
func useTool(t *testing.T, h http.Handler, key, tool, arguments string) (text string, failed bool) {
	t.Helper()
	w := ask(h, mcpRequest(key, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+arguments+`}}`))
	var reply struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || len(reply.Result.Content) != 1 {
		t.Fatalf("%s: %d %s", tool, w.Code, w.Body)
	}
	return reply.Result.Content[0].Text, reply.Result.IsError
}

func wantKeyWorks(t *testing.T, h http.Handler, key string, want bool, when string) {
	t.Helper()
	w := ask(h, mcpRequest(key, listToolsCall))
	if want && w.Code != http.StatusOK || !want && (w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "") {
		t.Errorf("%s: %d %s, want the key to work: %v", when, w.Code, w.Body, want)
	}
}

// The job's attempt identity is not a connected-agent key. Only a separate
// credential supplied by the person can start work through MCP.
func TestAttemptCannotStartWorkThroughMCP(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		for tool, args := range map[string]string{
			"create_ticket":     `{"folder":"widget","text":"Make a plan","start_agent":"pi"}`,
			"update_ticket":     `{"id":"ticket","agent":"pi"}`,
			"comment_on_ticket": `{"id":"ticket","text":"@pi Go","start":true}`,
		} {
			r := mcpRequest(strings.Repeat("a", 64), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`)
			if w := ask(c, r); w.Code != http.StatusUnauthorized {
				t.Errorf("%s: got %d", tool, w.Code)
			}
		}
	})
}

func TestSQLiteConnectedAgent(t *testing.T) { onDurableStores(t, "SQLite", testConnectedAgent) }
func TestPostgresConnectedAgent(t *testing.T) {
	onDurableStores(t, "Postgres", testConnectedAgent)
}

// testConnectedAgent follows one agent from its key to work done in its person's name.
func testConnectedAgent(t *testing.T, database sessionDatabase) {
	c := agentController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	dana := c.teammate(t, owner, "dana")
	ownerID, ownerKey := c.connect(t, owner, "Claude")
	_, danaKey := c.connect(t, dana, "Claude")

	var stored string
	rows, err := database.db.Query(`SELECT key_hash FROM factory_agent_keys`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			t.Fatal(err)
		}
		stored += hash + " "
	}
	if err := rows.Err(); err != nil || !strings.Contains(stored, sessionHash(ownerKey)) || strings.Contains(stored, ownerKey) {
		t.Fatalf("the store keeps only the hash of a key: %q, %v", stored, err)
	}

	text, failed := useTool(t, c, ownerKey, "create_project", `{"name":"Shop","picture":"shop"}`)
	if failed || !strings.Contains(text, `"folders":[]`) {
		t.Fatalf("create_project: %s", text)
	}
	project := projectID(t, c, ownerKey)
	if text, failed = useTool(t, c, ownerKey, "move_folder", `{"folder":"widget","project_id":"`+project+`"}`); failed {
		t.Fatalf("move_folder: %s", text)
	}
	// Its person decides who sees the project.
	if w := owner.send(t, c, http.MethodPut, "/ui/api/v1/project-groups/"+project, `{"name":"Shop","picture":"shop","main":"widget","revision":1}`); w.Code != http.StatusOK {
		t.Fatalf("main folder: %d %s", w.Code, w.Body)
	}
	text, failed = useTool(t, c, ownerKey, "create_ticket", `{"folder":"widget","text":"Fix the door","assignee":"Dana Lee","priority":"high","labels":["shop"]}`)
	var ticket struct {
		ID       string   `json:"id"`
		Link     string   `json:"link"`
		Problems []string `json:"not_saved"`
	}
	if failed || json.Unmarshal([]byte(text), &ticket) != nil || ticket.ID == "" || ticket.Problems != nil || ticket.Link != "https://factory.example/ui#request/"+ticket.ID {
		t.Fatalf("create_ticket: %s", text)
	}
	if text, failed = useTool(t, c, danaKey, "comment_on_ticket", `{"id":"`+ticket.ID+`","text":"On it"}`); failed {
		t.Fatalf("comment_on_ticket: %s", text)
	}
	text, failed = useTool(t, c, danaKey, "get_ticket", `{"id":"`+ticket.ID+`"}`)
	if failed || !strings.Contains(text, `"by":"Claude, for Dana Lee","text":"On it"`) || !strings.Contains(text, `"priority":"high"`) || !strings.Contains(text, `"assignee":"Dana Lee"`) {
		t.Errorf("get_ticket: %s", text)
	}
	for _, key := range []string{ownerKey, danaKey} {
		if text, failed = useTool(t, c, key, "list_tickets", `{"project_id":"`+projectID(t, c, key)+`","state":"todo"}`); failed || !strings.Contains(text, ticket.ID) {
			t.Errorf("list_tickets: %s", text)
		}
	}
	if text, failed = useTool(t, c, danaKey, "complete_ticket", `{"id":"`+ticket.ID+`"}`); failed {
		t.Errorf("complete_ticket: %s", text)
	}

	text, failed = useTool(t, c, ownerKey, "create_event", `{"title":"Open day","start":"2026-12-24","end":"2026-12-24","repeat":"week","folder":"widget"}`)
	var event struct {
		ID string `json:"id"`
	}
	if failed || json.Unmarshal([]byte(text), &event) != nil || event.ID == "" {
		t.Fatalf("create_event: %s", text)
	}
	if text, failed = useTool(t, c, danaKey, "list_calendar", `{"from":"2026-12-20","to":"2027-01-03"}`); failed || !strings.Contains(text, `"can_edit":false,"days":["2026-12-24","2026-12-31"]`) {
		t.Errorf("list_calendar: %s", text)
	}
	for _, tool := range []string{"update_event", "delete_event"} {
		if text, failed = useTool(t, c, danaKey, tool, strings.Replace(`{"id":"`+event.ID+`","title":"Mine"}`, `,"title":"Mine"`, map[string]string{"update_event": `,"title":"Mine"`}[tool], 1)); !failed || !strings.Contains(text, "Only") {
			t.Errorf("another person's %s: %v %s", tool, failed, text)
		}
	}
	if text, failed = useTool(t, c, ownerKey, "update_event", `{"id":"`+event.ID+`","start":"2026-12-24T10:00","end":"2026-12-24T16:00","time_zone":"Europe/London"}`); failed || !strings.Contains(text, `"title":"Open day","start":"2026-12-24T10:00"`) {
		t.Errorf("update_event: %s", text)
	}
	if text, failed = useTool(t, c, ownerKey, "delete_event", `{"id":"`+event.ID+`"}`); failed {
		t.Errorf("delete_event: %s", text)
	}
	if text, failed = useTool(t, c, ownerKey, "delete_event", `{"id":"`+event.ID+`"}`); !failed || !strings.Contains(text, "Not found.") {
		t.Errorf("delete_event again: %v %s", failed, text)
	}

	text, failed = useTool(t, c, ownerKey, "create_schedule", `{"folder":"widget","task":"Water the plants","cron":"30 8 * * 1-5","time_zone":"Europe/London","assignee":"Dana Lee"}`)
	var schedule struct {
		ID         string `json:"id"`
		AssigneeID string `json:"assignee_id"`
	}
	if failed || json.Unmarshal([]byte(text), &schedule) != nil || schedule.ID == "" || schedule.AssigneeID == "" {
		t.Fatalf("create_schedule: %s", text)
	}
	inFull := `"folder":"widget","task":"Water the plants","assignee_id":"` + schedule.AssigneeID + `","created_by_id":"admin"`
	if text, failed = useTool(t, c, ownerKey, "list_schedules", `{}`); failed || !strings.Contains(text, inFull) {
		t.Errorf("list_schedules: %s", text)
	}
	// Changing one thing keeps the rest, and each change passes on the revision it starts from.
	if text, failed = useTool(t, c, ownerKey, "update_schedule", `{"id":"`+schedule.ID+`","cron":"0 9 * * *","paused":true}`); failed || !strings.Contains(text, `"status":"paused","cron":"0 9 * * *","time_zone":"Europe/London",`+inFull) {
		t.Errorf("update_schedule: %s", text)
	}
	if text, failed = useTool(t, c, ownerKey, "run_schedule", `{"id":"`+schedule.ID+`"}`); failed || !strings.Contains(text, `"ticket_id"`) {
		t.Errorf("run_schedule: %s", text)
	}
	if text, failed = useTool(t, c, ownerKey, "get_schedule", `{"id":"`+schedule.ID+`"}`); failed || strings.Count(text, `"status":"ticket"`) != 1 {
		t.Errorf("get_schedule: %s", text)
	}
	if text, failed = useTool(t, c, danaKey, "delete_schedule", `{"id":"`+schedule.ID+`"}`); !failed || !strings.Contains(text, "Only the admin") {
		t.Errorf("a member's delete_schedule: %v %s", failed, text)
	}
	if text, failed = useTool(t, c, ownerKey, "delete_schedule", `{"id":"`+schedule.ID+`"}`); failed {
		t.Errorf("delete_schedule: %s", text)
	}
	if text, failed = useTool(t, c, ownerKey, "list_schedules", `{}`); failed || text != `{"schedules":[]}` {
		t.Errorf("list_schedules after the delete: %s", text)
	}

	// The key outlives a restart, and the list shows it to its owner alone.
	if err := c.store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	c.startAgents()
	wantKeyWorks(t, c, ownerKey, true, "after a restart")
	list := owner.send(t, c, http.MethodGet, agentsPath, "")
	if list.Code != http.StatusOK || strings.Count(list.Body.String(), `"id"`) != 1 || !strings.Contains(list.Body.String(), `"last_used_at"`) || strings.Contains(list.Body.String(), ownerKey) || strings.Contains(list.Body.String(), sessionHash(ownerKey)) {
		t.Errorf("list: %d %s", list.Code, list.Body)
	}

	// Another person cannot remove it; its owner can, more than once.
	if w := dana.send(t, c, http.MethodPost, agentRemovePath, `{"id":"`+ownerID+`"}`); w.Code != http.StatusOK {
		t.Errorf("another person's key: %d %s", w.Code, w.Body)
	}
	wantKeyWorks(t, c, ownerKey, true, "after another person tried to remove it")
	for range 2 {
		if w := owner.send(t, c, http.MethodPost, agentRemovePath, `{"id":"`+ownerID+`"}`); w.Code != http.StatusOK {
			t.Errorf("remove: %d %s", w.Code, w.Body)
		}
	}
	wantKeyWorks(t, c, ownerKey, false, "after its owner removed it")
	wantKeyWorks(t, c, danaKey, true, "after another key was removed")
}

func TestSQLiteAgentMakesATicketForATicket(t *testing.T) {
	onDurableStores(t, "SQLite", testAgentMakesATicketForATicket)
}
func TestPostgresAgentMakesATicketForATicket(t *testing.T) {
	onDurableStores(t, "Postgres", testAgentMakesATicketForATicket)
}

func testAgentMakesATicketForATicket(t *testing.T, database sessionDatabase) {
	c := agentController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	dana := c.teammate(t, owner, "dana")
	_, ownerKey := c.connect(t, owner, "Claude")
	_, danaKey := c.connect(t, dana, "Helper")
	store := c.store.(restjobs.ThreadStore)
	number := func(id string) int64 {
		t.Helper()
		ref := restjobs.AssetRef{Kind: restjobs.AssetTicket, Ref: id}
		numbers, err := c.store.(restjobs.AssetIDStore).AssetNumbers(t.Context(), []restjobs.AssetRef{ref})
		if err != nil {
			t.Fatal(err)
		}
		return numbers[ref]
	}
	create := func(key, text, ticket string) (string, string, bool) {
		t.Helper()
		answer, failed := useTool(t, c, key, "create_ticket", `{"folder":"widget","text":"`+text+`"`+ticket+`}`)
		var made struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(answer), &made)
		return made.ID, answer, failed
	}
	count := func() int {
		t.Helper()
		page, err := store.ListThreads(t.Context(), 0, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		return len(page.Threads)
	}
	first, answer, failed := create(ownerKey, "Paint the shop", "")
	if failed {
		t.Fatal(answer)
	}
	about := fmt.Sprintf(`,"ticket":"A-%d"`, number(first))

	// Dana reads the ticket and may not change it. Her agent gets the same answer as for one that is not there.
	before := count()
	_, unknown, _ := create(danaKey, "Buy paint", `,"ticket":"A-999999"`)
	if _, answer, failed = create(danaKey, "Buy paint", about); !failed || answer != unknown || !strings.Contains(answer, "Not found.") || count() != before {
		t.Fatalf("another person's ticket: %v %s, unknown: %s, %d tickets", failed, answer, unknown, count())
	}
	second, answer, failed := create(ownerKey, "Buy paint", about)
	if failed || strings.Contains(answer, "not_saved") {
		t.Fatal(answer)
	}
	assets, err := store.ThreadAssets(t.Context(), first)
	if err != nil || len(assets) != 1 || assets[0].Number != number(second) || assets[0].Origin != restjobs.ThreadAssetTool || assets[0].AddedByKind != "agent" || assets[0].AddedByName != "Claude" || assets[0].JobID != "" {
		t.Fatalf("assets = %+v, %v", assets, err)
	}
	w := owner.send(t, c, http.MethodGet, "/ui/api/v1/threads/"+first, "")
	if !strings.Contains(w.Body.String(), `"by":{"name":"Claude","kind":"agent"}`) {
		t.Errorf("the ticket: %d %s", w.Code, w.Body)
	}
}

func projectID(t *testing.T, h http.Handler, key string) string {
	t.Helper()
	text, _ := useTool(t, h, key, "list_projects", `{}`)
	var list struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	if json.Unmarshal([]byte(text), &list) != nil || len(list.Projects) != 1 {
		t.Fatalf("list_projects: %s", text)
	}
	return list.Projects[0].ID
}

func TestSQLiteAgentKeyFollowsItsAccount(t *testing.T) {
	onDurableStores(t, "SQLite", testAgentKeyFollowsItsAccount)
}
func TestPostgresAgentKeyFollowsItsAccount(t *testing.T) {
	onDurableStores(t, "Postgres", testAgentKeyFollowsItsAccount)
}

func testAgentKeyFollowsItsAccount(t *testing.T, database sessionDatabase) {
	c := agentController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	dana, sam := c.teammate(t, owner, "dana"), c.teammate(t, owner, "sam")
	_, danaKey := c.connect(t, dana, "Claude")
	_, samKey := c.connect(t, sam, "Claude")

	for _, enabled := range []bool{false, true} {
		body := fmt.Sprintf(`{"username":"dana","enabled":%t}`, enabled)
		if w := owner.send(t, c, http.MethodPost, teammatesPath+"/enabled", body); w.Code != http.StatusOK {
			t.Fatalf("switch: %d", w.Code)
		}
		wantSignedIn(t, c, dana, false, "after switch")
		wantKeyWorks(t, c, danaKey, enabled, "after switch")
		wantKeyWorks(t, c, samKey, true, "other account")
	}
	dana = mustSignIn(t, c, "dana", teammateNewPassword)
	keys := c.agentKeys
	c.agentKeys = brokenAgentKeys{keys}
	if w := owner.send(t, c, http.MethodPost, "/ui/api/v1/teammates/reset", `{"username":"dana"}`); w.Code != http.StatusServiceUnavailable {
		t.Errorf("a reset that cannot remove the keys: %d %s", w.Code, w.Body)
	}
	wantSignedIn(t, c, dana, true, "after a refused reset")
	if w := ask(c, mcpRequest(danaKey, listToolsCall)); w.Code != http.StatusServiceUnavailable {
		t.Errorf("a key that cannot be checked: %d %s", w.Code, w.Body)
	}
	c.agentKeys = keys

	if w := owner.send(t, c, http.MethodPost, "/ui/api/v1/teammates/reset", `{"username":"dana"}`); w.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	wantKeyWorks(t, c, danaKey, false, "after a reset")
	// Also not once the person has chosen a new password.
	if left, err := keys.AgentKeys(context.Background(), principalOf(t, c, "dana")); err != nil || len(left) != 0 {
		t.Errorf("keys after a reset: %v %v", left, err)
	}

	if w := owner.send(t, c, http.MethodPost, teammateTwoStepResetPath, `{"username":"sam"}`); w.Code != http.StatusOK {
		t.Fatalf("two-step reset: %d %s", w.Code, w.Body)
	}
	wantKeyWorks(t, c, samKey, false, "after a two-step reset")
	sam = mustSignIn(t, c, "sam", teammateNewPassword)
	_, samKey = c.connect(t, sam, "Claude")

	id := principalOf(t, c, "sam")
	if w := owner.send(t, c, http.MethodPost, "/ui/api/v1/teammates/remove", `{"username":"sam"}`); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	wantKeyWorks(t, c, samKey, false, "after its person was removed")
	if left, err := keys.AgentKeys(context.Background(), id); err != nil || len(left) != 0 {
		t.Errorf("keys of a removed person: %v %v", left, err)
	}
}

func principalOf(t *testing.T, c *controller, username string) string {
	t.Helper()
	for _, teammate := range c.accounts.Teammates() {
		if teammate.Username == username {
			return teammate.PrincipalID
		}
	}
	t.Fatalf("no teammate %s", username)
	return ""
}

type brokenAgentKeys struct{ restjobs.AgentKeyStore }

func (brokenAgentKeys) RemoveAgentKeys(context.Context, string) error { return errors.New("down") }
func (brokenAgentKeys) AgentKey(context.Context, string) (restjobs.AgentKey, error) {
	return restjobs.AgentKey{}, errors.New("down")
}

// The admin resets a password of a password file by changing the file.
func TestSQLiteAgentKeyEndsWithAChangedPasswordFile(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		passwords := alicePasswordFile(t, "the first password")
		c := &controller{database: database, build: func() *Handler {
			h := testWebHandler(t).(*Handler)
			h.passwords = passwords
			return h
		}}
		c.startAgents()
		_, key := c.connect(t, mustSignIn(t, c, "alice", "the first password"), "Claude")
		for _, step := range []struct {
			password string
			works    bool
		}{{"the first password", true}, {"the second password", false}} {
			if err := c.store.CloseStore(); err != nil {
				t.Fatal(err)
			}
			if !step.works {
				passwords = alicePasswordFile(t, step.password)
			}
			c.startAgents()
			wantKeyWorks(t, c, key, step.works, "with "+step.password)
		}
	})
}

// lateAgentKeys resets the person's password just before their new key is stored.
type lateAgentKeys struct {
	restjobs.AgentKeyStore
	reset func()
}

func (l lateAgentKeys) CreateAgentKey(ctx context.Context, key restjobs.AgentKey) error {
	l.reset()
	return l.AgentKeyStore.CreateAgentKey(ctx, key)
}

func TestSQLiteAgentConnectedDuringAResetIsRemoved(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
		dana := c.teammate(t, owner, "dana")
		id, keys := principalOf(t, c, "dana"), c.agentKeys
		c.agentKeys = lateAgentKeys{keys, func() {
			if w := owner.send(t, c, http.MethodPost, "/ui/api/v1/teammates/reset", `{"username":"dana"}`); w.Code != http.StatusOK {
				t.Errorf("reset: %d %s", w.Code, w.Body)
			}
		}}
		if w := dana.send(t, c, http.MethodPost, agentsPath, `{"name":"Claude"}`); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), agentKeyPrefix) {
			t.Errorf("connect: %d %s", w.Code, w.Body)
		}
		if left, err := keys.AgentKeys(context.Background(), id); err != nil || len(left) != 0 {
			t.Errorf("keys after the reset: %v %v", left, err)
		}
	})
}

func TestSQLiteAgentKeyOpensNothingElse(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
		_, key := c.connect(t, owner, "Claude")

		for _, path := range []string{"/ui/api/v1/threads", agentsPath, "/ui/api/v1/teammates"} {
			r := httptest.NewRequest(http.MethodGet, "https://factory.example"+path, nil)
			r.Header.Set("Authorization", "Bearer "+key)
			if w := ask(c, r); w.Code != http.StatusUnauthorized {
				t.Errorf("%s with a key: %d %s", path, w.Code, w.Body)
			}
		}

		// A signed-in browser is not a key.
		signedIn := mcpRequest("", listToolsCall)
		signedIn.AddCookie(owner.cookie)
		signedIn.Header.Set("X-CSRF-Token", owner.csrf)
		if w := ask(c, signedIn); w.Code != http.StatusUnauthorized {
			t.Errorf("a session: %d %s", w.Code, w.Body)
		}
		for _, wrong := range []string{"", "submitter-test-token", key + "x", key[:len(key)-1], agentKeyPrefix + strings.Repeat("A", 43)} {
			wantKeyWorks(t, c, wrong, false, "key "+wrong)
		}
		twice := mcpRequest(key, listToolsCall)
		twice.Header.Add("Authorization", "Bearer "+key)
		if w := ask(c, twice); w.Code != http.StatusUnauthorized {
			t.Errorf("two keys: %d", w.Code)
		}

		for origin, status := range map[string]int{"https://factory.example": 200, "https://evil.example": 403, "null": 403, "": 403} {
			r := mcpRequest(key, listToolsCall)
			r.Header["Origin"] = []string{origin}
			if w := ask(c, r); w.Code != status {
				t.Errorf("from %q: %d %s", origin, w.Code, w.Body)
			}
		}
		if w := ask(c, func() *http.Request {
			r := mcpRequest(key, "")
			r.Method = http.MethodGet
			return r
		}()); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET: %d %s", w.Code, w.Body)
		}
	})
}

func TestSQLiteAgentCallsAreCounted(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		now := time.Now().Truncate(time.Minute)
		c.now = func() time.Time { return now }
		owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
		_, first := c.connect(t, owner, "Claude")
		_, second := c.connect(t, owner, "Desk")
		for range maxAgentCalls {
			wantKeyWorks(t, c, first, true, "within the limit")
		}
		if w := ask(c, mcpRequest(first, listToolsCall)); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Errorf("over the limit: %d %s", w.Code, w.Body)
		}
		wantKeyWorks(t, c, second, true, "another agent")
		now = now.Add(time.Minute)
		wantKeyWorks(t, c, first, true, "a minute later")
	})
}

func TestSQLiteConnectingAnAgentIsRefused(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
		refused := func(who webSession, method, path, body string, status int, code string) {
			t.Helper()
			if w := who.send(t, c, method, path, body); w.Code != status || errorCode(t, w) != code {
				t.Errorf("%s %s %s: %d %s, want %d %s", method, path, body, w.Code, w.Body, status, code)
			}
		}
		refused(webSession{}, http.MethodGet, agentsPath, "", 401, "unauthorized")
		refused(webSession{cookie: owner.cookie}, http.MethodPost, agentsPath, `{"name":"Claude"}`, 403, "request_rejected")
		for _, name := range []string{"", " ", "a@b", "<b>", strings.Repeat("a", 41), `a\nb`} {
			refused(owner, http.MethodPost, agentsPath, `{"name":"`+name+`"}`, 400, "invalid_name")
		}
		// Someone with a starting password has to choose their own first.
		starting := mustSignIn(t, c, "dana", addTeammate(t, c, owner, "dana"))
		refused(starting, http.MethodPost, agentsPath, `{"name":"Claude"}`, 403, "password_change_required")

		for range 10 {
			c.connect(t, owner, "Claude")
		}
		refused(owner, http.MethodPost, agentsPath, `{"name":"Claude"}`, 409, "too_many_agents")
		c.agentKeys = nil
		refused(owner, http.MethodGet, agentsPath, "", 503, "durable_store_required")
	})
}

// With sign-in switched off, a key works only from where Factory opens without signing in.
func TestSQLiteAgentKeyWithSignInOff(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		h, dir := signInOffHandler(t, openFront()), t.TempDir()
		if err := createSetupAccount(dir, "admin", "owner", teammateOperatorPassword); err != nil {
			t.Fatal(err)
		}
		h.accounts = restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil)
		h.KeepAgentKeys(database.open().(restjobs.AgentKeyStore))
		reply, cookie := getLocalSession(t, h, "localhost:8443", proxyAddress)
		r := localRequest(http.MethodPost, agentsPath, "localhost:8443", proxyAddress, `{"name":"Claude"}`)
		r.Header.Set("Origin", "https://localhost:8443")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", reply.CSRF)
		r.AddCookie(cookie)
		w := ask(h, r)
		var made struct {
			Key string `json:"key"`
		}
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &made) != nil {
			t.Fatalf("connect: %d %s", w.Code, w.Body)
		}
		call := func(host, peer, key string) int {
			r := localRequest(http.MethodPost, agentMCPPath, host, peer, listToolsCall)
			r.Header.Set("Content-Type", "application/json")
			if key != "" {
				r.Header.Set("Authorization", "Bearer "+key)
			}
			return ask(h, r).Code
		}
		if code := call("localhost:8443", proxyAddress, made.Key); code != http.StatusOK {
			t.Errorf("this computer: %d", code)
		}
		if code := call("localhost:8443", proxyAddress, ""); code != http.StatusUnauthorized {
			t.Errorf("without a key: %d", code)
		}
		if code := call("factory.example", proxyAddress, made.Key); code != http.StatusUnauthorized {
			t.Errorf("another address: %d", code)
		}
		h.front.SignInOff = false
		if code := call("localhost:8443", proxyAddress, made.Key); code != http.StatusUnauthorized {
			t.Errorf("after sign-in is switched on: %d", code)
		}
	})
}
