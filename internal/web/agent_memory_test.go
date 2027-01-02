package restweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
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

func TestSQLiteRememberTool(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
		member := c.teammate(t, owner, "dana")
		project := c.project(t, owner, "Garden", "widget")
		_, key := c.connectWith(t, member, "Release bot", "memory", project)
		if text, failed := useTool(t, c, key, "remember", `{"title":"Paint it blue","text":"It is calm."}`); !failed || !strings.Contains(text, "cannot be reached now") {
			t.Errorf("without PostgreSQL: %s", text)
		}
	})
}

func TestPostgresRememberTool(t *testing.T) { onDurableStores(t, "Postgres", testRememberTool) }

// testRememberTool keeps decisions through the connection an agent uses, in a PostgreSQL notebook.
func testRememberTool(t *testing.T, database sessionDatabase) {
	c := agentController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	member := c.teammate(t, owner, "dana")
	project := c.project(t, owner, "Garden", "widget")
	_, key := c.connectWith(t, member, "Release bot", "memory", project)
	first := `{"title":"Paint it blue","text":"It is calm."}`
	if text, failed := useTool(t, c, key, "remember", first); !failed || !strings.Contains(text, "has no notebook") {
		t.Errorf("without a notebook: %s", text)
	}
	id, leaving := c.connectWith(t, member, "Leaving bot", "memory", project)
	if w := owner.send(t, c, http.MethodPost, "/ui/api/v1/folder/notebooks", `{"title":"Garden notes","project":"`+project+`"}`); w.Code != http.StatusCreated {
		t.Fatalf("create notebook: %d %s", w.Code, w.Body)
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

	if w := member.send(t, c, http.MethodPost, agentRemovePath, `{"id":"`+id+`"}`); w.Code >= 300 {
		t.Errorf("disconnect: %d %s", w.Code, w.Body)
	}
	req := httptest.NewRequest(http.MethodPost, "/ui/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"remember","arguments":{"title":"Paint it black","text":"It is dark."}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+leaving)
	denied := httptest.NewRecorder()
	c.Handler.ServeHTTP(denied, req)
	if denied.Code != http.StatusUnauthorized {
		t.Errorf("a disconnected agent: %d %s", denied.Code, denied.Body)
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
