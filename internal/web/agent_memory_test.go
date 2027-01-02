package restweb

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
)

func TestSQLiteProjectMemoryAgent(t *testing.T) { onDurableStores(t, "SQLite", testProjectMemoryAgent) }
func TestPostgresProjectMemoryAgent(t *testing.T) {
	onDurableStores(t, "Postgres", testProjectMemoryAgent)
}

func testProjectMemoryAgent(t *testing.T, database sessionDatabase) {
	c := agentController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	project := c.project(t, owner, "Garden", "widget")
	_, key := c.connectWith(t, owner, "Memory", "memory", project)
	if len(key) == len(agentKeyPrefix)+agentSecretSize || len(key) == len(limitedKeyPrefix)+agentSecretSize {
		t.Fatal("an older Controller would accept the key shape")
	}
	call := func(key, tool, args, want string) string {
		t.Helper()
		text, failed := useTool(t, c, key, tool, args)
		if failed || !strings.Contains(text, want) {
			t.Fatalf("%s: %s", tool, text)
		}
		return text
	}
	call(key, "project_memory", `{}`, "No items found")
	_, writer := c.connect(t, owner, "Writer")
	text := call(writer, "create_ticket", `{"folder":"widget","text":"Order trees\nBuy apple trees"}`, `"id"`)
	var ticket struct{ ID string }
	if err := json.Unmarshal([]byte(text), &ticket); err != nil {
		t.Fatal(err)
	}
	call(writer, "complete_ticket", `{"id":"`+ticket.ID+`"}`, "")
	_, reader := c.connectWith(t, owner, "Reader", "read", project)
	call(reader, "project_memory", `{}`, "Order trees")
	call(writer, "project_memory", `{"project_id":"`+project+`"}`, "Order trees")
	if err := c.store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	c.startAgents()
	for _, tool := range []string{"list_projects", "create_ticket", "list_schedules"} {
		if text, failed := useTool(t, c, key, tool, `{}`); !failed || !strings.Contains(text, "only use project memory") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	text = call(key, "project_memory", `{}`, "Order trees")
	t.Log(text)
	id := regexp.MustCompile(`A-[0-9]+`).FindString(text)
	t.Log(call(key, "search_memory", `{"query":"apple"}`, "Buy apple trees"))
	t.Log(call(key, "read_memory", `{"id":"`+id+`"}`, "Buy apple trees"))
}

func TestSQLiteRememberTool(t *testing.T)   { onDurableStores(t, "SQLite", testRememberTool) }
func TestPostgresRememberTool(t *testing.T) { onDurableStores(t, "Postgres", testRememberTool) }

// testRememberTool keeps decisions through the connection an agent uses, with a Worker that keeps the pages.
func testRememberTool(t *testing.T, database sessionDatabase) {
	const secret = "worker-shared-secret-for-this-test"
	c := agentController(t, database, func(config *restapi.Config) {
		config.RemoteWorkerAPI = &restapi.RemoteWorkerAPIConfig{Secret: []byte(secret), Store: struct{ restapi.RemoteWorkerStore }{}}
	})
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	member := c.teammate(t, owner, "dana")
	project := c.project(t, owner, "Garden", "widget")
	_, key := c.connectWith(t, member, "Release bot", "memory", project)
	first := `{"title":"Paint it blue","text":"It is calm."}`
	away := "cannot be reached now"
	if strings.HasPrefix(t.Name(), "TestPostgres") {
		away = "has no notebook" // The database has every notebook of a server that never had a Worker.
	}
	if text, failed := useTool(t, c, key, "remember", first); !failed || !strings.Contains(text, away) {
		t.Errorf("without a Worker: %s", text)
	}
	id, leaving := c.connectWith(t, member, "Leaving bot", "memory", project)
	listing := make(chan func(), 1)
	startPageWorker(t, c, secret, listing)
	if w := owner.send(t, c, http.MethodPut, "/ui/api/v1/project-folders/garden-notes", `{"project":"`+project+`","from":null}`); w.Code != http.StatusOK {
		t.Fatalf("place the notebook: %d %s", w.Code, w.Body)
	}

	keep := func(key, args, want string) string {
		t.Helper()
		text, failed := useTool(t, c, key, "remember", args)
		if failed || !regexp.MustCompile("^Kept as A-[0-9]+ in Garden[.]"+want+"$").MatchString(text) {
			t.Fatalf("remember: %s", text)
		}
		return regexp.MustCompile(`A-[0-9]+`).FindString(text)
	}
	blue := keep(key, first, "")
	green := keep(key, `{"title":"Paint it green","text":"It is fresh.","replaces":"`+blue+`"}`, " It replaces "+blue+"[.]")
	text, _ := useTool(t, c, key, "read_memory", `{"id":"`+blue+`"}`)
	if !strings.Contains(text, "Replaced by "+green) || !strings.Contains(text, "by Release bot, for Dana Lee.") {
		t.Errorf("the old page: %s", text)
	}
	if text, failed := useTool(t, c, key, "remember", `{"title":"Paint it red","text":"It is warm.","replaces":"A-999999"}`); !failed || !strings.HasPrefix(text, "Not found.") {
		t.Errorf("a missing decision: %s", text)
	}

	// The person disconnects the agent while the Worker still lists the pages.
	listing <- func() {
		if w := member.send(t, c, http.MethodPost, agentRemovePath, `{"id":"`+id+`"}`); w.Code >= 300 {
			t.Errorf("disconnect: %d %s", w.Code, w.Body)
		}
	}
	if text, failed := useTool(t, c, leaving, "remember", `{"title":"Paint it black","text":"It is dark."}`); !failed || text != "Not kept. This agent is not connected any more." {
		t.Errorf("a disconnected agent: %s", text)
	}
	if text, _ := useTool(t, c, key, "project_memory", `{}`); strings.Contains(text, "black") {
		t.Errorf("a disconnected agent made a page: %s", text)
	}

	for name, person := range map[string]webSession{"admin": owner, "member": member} {
		for _, access := range []string{"read", "memory", "write"} {
			_, key := c.connectWith(t, person, "Bot "+access, access, project)
			args := `{"project_id":"` + project + `","title":"Rule of ` + name + ` ` + access + `","text":"It is calm."}`
			if access != "read" {
				keep(key, args, "")
			} else if text, failed := useTool(t, c, key, "remember", args); !failed || !strings.Contains(text, "may only read") {
				t.Errorf("%s with %s: %s", name, access, text)
			}
			if access != "memory" {
				continue
			}
			for _, tool := range []string{"create_page", "create_ticket", "comment_on_ticket", "create_project"} {
				if text, failed := useTool(t, c, key, tool, `{}`); !failed || !strings.Contains(text, "only use project memory") {
					t.Errorf("%s with a memory key, %s: %s", name, tool, text)
				}
			}
		}
	}
}

// startPageWorker has one notebook, garden-notes. It answers the calls about notebooks over the Worker's own routes, and keeps the pages in memory.
// It runs what is in listing before it answers with a list.
func startPageWorker(t *testing.T, c *controller, secret string, listing <-chan func()) {
	send := func(path string, body, answer any) {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		c.api.ServeHTTP(w, r)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), answer) != nil {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	type object = map[string]any
	pages := map[string]string{}
	answer := func(kind, notebook string, args map[string]string) any {
		switch kind {
		case "save_page":
			pages[args["path"]] = args["content"]
		case "read_page":
			return object{"content": pages[args["path"]]}
		case "list_pages":
			select {
			case act := <-listing:
				act()
			default:
			}
			list := []object{}
			for path, content := range pages {
				title, _, _ := strings.Cut(content[strings.Index(content, "# ")+2:], "\n")
				list = append(list, object{"file": strings.TrimPrefix(path, "pages/"), "title": title, "type": "decision"})
			}
			return object{"pages": list}
		}
		return object{}
	}
	sync := func(results []object) []object {
		var calls struct {
			Ops []struct {
				ID, Kind, Notebook string
				Args               map[string]string
			}
		}
		send("/v1/worker/notebook/sync", object{"worker_id": "worker-one", "boot_id": "boot-one", "results": results}, &calls)
		results = []object{}
		for _, op := range calls.Ops {
			results = append(results, object{"id": op.ID, "ok": true, "message": "Done.", "data": answer(op.Kind, op.Notebook, op.Args)})
		}
		return results
	}
	send("/v1/worker/folder/sync", object{"worker_id": "worker-one", "boot_id": "boot-one", "projects": []object{{"name": "garden-notes", "versioned": true, "state": "ready", "reason": "", "kind": "notebook", "title": "Garden notes"}}, "results": []object{}}, &object{})
	results := sync([]object{})
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
				results = sync(results)
			}
		}
	}()
	t.Cleanup(func() { close(done); <-ended })
}
