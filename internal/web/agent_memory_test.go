package restweb

import (
	"encoding/json"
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
		if text, failed := useTool(t, c, key, tool, `{}`); !failed || !strings.Contains(text, "only read project memory") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	text = call(key, "project_memory", `{}`, "Order trees")
	t.Log(text)
	id := regexp.MustCompile(`A-[0-9]+`).FindString(text)
	t.Log(call(key, "search_memory", `{"query":"apple"}`, "Buy apple trees"))
	t.Log(call(key, "read_memory", `{"id":"`+id+`"}`, "Buy apple trees"))
}
