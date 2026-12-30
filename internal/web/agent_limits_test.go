package restweb

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// agentList is what the person's own list says.
func (c *controller) agentList(t *testing.T, person webSession) (agents []agentView, body string) {
	t.Helper()
	w := person.send(t, c, http.MethodGet, agentsPath, "")
	var list struct {
		Agents []agentView `json:"agents"`
		Limits bool        `json:"limits"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || !list.Limits {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	return list.Agents, w.Body.String()
}

// project makes a project of the person, with folder as its main folder when it is not empty.
func (c *controller) project(t *testing.T, person webSession, name, folder string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name, "folder": folder})
	if folder == "" {
		body, _ = json.Marshal(map[string]string{"name": name})
	}
	w := person.send(t, c, http.MethodPost, "/ui/api/v1/project-groups", string(body))
	var made struct{ ID string }
	if w.Code != http.StatusCreated && w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &made) != nil || made.ID == "" {
		t.Fatalf("project: %d %s", w.Code, w.Body)
	}
	return made.ID
}

func TestSQLiteLimitedAgent(t *testing.T)   { onDurableStores(t, "SQLite", testLimitedAgent) }
func TestPostgresLimitedAgent(t *testing.T) { onDurableStores(t, "Postgres", testLimitedAgent) }

// testLimitedAgent follows agents with limits from the form to what they are refused, for the admin and a member.
func testLimitedAgent(t *testing.T, database sessionDatabase) {
	c := agentController(t, database)
	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	dana := c.teammate(t, owner, "dana")
	spring := c.project(t, owner, "Spring release", "widget")
	other := c.project(t, owner, "Secret plan", "") // Without a main folder only the admin sees it.
	_, full := c.connect(t, owner, "Full")
	text, failed := useTool(t, c, full, "create_ticket", `{"folder":"widget","text":"Fix the door"}`)
	var ticket struct{ ID string }
	if failed || json.Unmarshal([]byte(text), &ticket) != nil {
		t.Fatal(text)
	}

	for _, person := range []struct {
		name string
		who  webSession
	}{{"admin", owner}, {"member", dana}} {
		readID, reads := c.connectWith(t, person.who, "Reader", restjobs.AgentKeyRead, "")
		_, one := c.connectWith(t, person.who, "Release bot", restjobs.AgentKeyWrite, spring)
		_, both := c.connectWith(t, person.who, "Reporter", restjobs.AgentKeyRead, spring)
		for _, key := range []string{reads, one, both} {
			if !strings.HasPrefix(key, limitedKeyPrefix) || len(key) == len(agentKeyPrefix)+agentSecretSize {
				t.Errorf("%s: a Factory from before the limits takes the key", person.name)
			}
			if text, failed := useTool(t, c, key, "get_ticket", `{"id":"`+ticket.ID+`"}`); failed || !strings.Contains(text, "Fix the door") {
				t.Errorf("%s: get_ticket: %s", person.name, text)
			}
		}
		for _, key := range []string{reads, both} {
			if text, failed := useTool(t, c, key, "create_ticket", `{"folder":"widget","text":"No"}`); !failed || !strings.Contains(text, "may only read") {
				t.Errorf("%s: a read-only agent's create_ticket: %v %s", person.name, failed, text)
			}
		}
		if text, failed := useTool(t, c, one, "create_ticket", `{"folder":"widget","text":"Paint"}`); failed {
			t.Errorf("%s: create_ticket: %s", person.name, text)
		}
		if text, failed := useTool(t, c, one, "list_projects", `{}`); failed || !strings.Contains(text, "Spring release") || strings.Contains(text, "Secret plan") {
			t.Errorf("%s: list_projects: %s", person.name, text)
		}
		agents, _ := c.agentList(t, person.who)
		seen := map[string]agentView{}
		for _, agent := range agents {
			seen[agent.Name] = agent
		}
		if reader, release, reporter := seen["Reader"], seen["Release bot"], seen["Reporter"]; reader.ID != readID || reader.Access != "read" || reader.Project != nil || reader.ProjectUnavailable ||
			release.Access != "write" || release.Project == nil || *release.Project != (agentProject{ID: spring, Name: "Spring release"}) || reporter.Access != "read" || reporter.Project == nil {
			t.Errorf("%s: list %+v", person.name, agents)
		}

		// The limits outlive a restart.
		if err := c.store.CloseStore(); err != nil {
			t.Fatal(err)
		}
		c.startAgents()
		if text, failed := useTool(t, c, reads, "create_ticket", `{"folder":"widget","text":"No"}`); !failed || !strings.Contains(text, "may only read") {
			t.Errorf("%s: after a restart: %v %s", person.name, failed, text)
		}
	}

	refused := func(who webSession, body, code string) {
		t.Helper()
		if w := who.send(t, c, http.MethodPost, agentsPath, body); w.Code != http.StatusBadRequest || errorCode(t, w) != code || strings.Contains(w.Body.String(), "Secret") {
			t.Errorf("%s: %d %s, want %s", body, w.Code, w.Body, code)
		}
	}
	refused(owner, `{"name":"Claude","access":"admin"}`, "invalid_access")
	refused(owner, `{"name":"Claude","access":"write","project_id":"none"}`, "project_unavailable")
	refused(dana, `{"name":"Claude","access":"write","project_id":"`+other+`"}`, "project_unavailable")

	// Without a choice a new agent may only read.
	w := dana.send(t, c, http.MethodPost, agentsPath, `{"name":"Plain"}`)
	var plain struct{ Key string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &plain) != nil {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	if _, failed := useTool(t, c, plain.Key, "create_ticket", `{"folder":"widget","text":"No"}`); !failed {
		t.Error("an agent that was connected without a choice changed something")
	}

	// The project goes: its agents reach nothing, and the list no longer says its name.
	lastID, lastKey := c.connectWith(t, dana, "Last bot", restjobs.AgentKeyWrite, spring)
	if w := owner.send(t, c, http.MethodDelete, "/ui/api/v1/project-groups/"+spring, ""); w.Code >= 300 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	for tool, arguments := range map[string]string{
		"list_projects": `{}`, "list_tickets": `{}`, "get_ticket": `{"id":"` + ticket.ID + `"}`, "list_people": `{}`, "list_goals": `{}`,
		"list_notebooks": `{}`, "create_ticket": `{"folder":"widget","text":"No"}`,
	} {
		if text, failed := useTool(t, c, lastKey, tool, arguments); !failed || !strings.Contains(text, "The project this agent works in is not available.") || strings.Contains(text, "Spring") {
			t.Errorf("%s after the project went: %v %s", tool, failed, text)
		}
	}
	agents, body := c.agentList(t, dana)
	var last agentView
	for _, agent := range agents {
		if agent.ID == lastID {
			last = agent
			break
		}
	}
	if last.Name != "Last bot" || !last.ProjectUnavailable || last.Project != nil || strings.Contains(body, "Spring") {
		t.Errorf("list %s", body)
	}
	if w := dana.send(t, c, http.MethodPost, agentRemovePath, `{"id":"`+lastID+`"}`); w.Code != http.StatusOK {
		t.Errorf("remove: %d %s", w.Code, w.Body)
	}
	wantKeyWorks(t, c, lastKey, false, "after it was removed")
	wantKeyWorks(t, c, plain.Key, true, "after Last bot was removed")
}

// storedLimits changes what the store says about a key.
type storedLimits struct {
	restjobs.AgentKeyStore
	change func(*restjobs.AgentKey)
}

func (s storedLimits) AgentKey(ctx context.Context, hash string) (restjobs.AgentKey, error) {
	key, err := s.AgentKeyStore.AgentKey(ctx, hash)
	s.change(&key)
	return key, err
}

// A key works only with limits that Factory knows and that fit its form, so a mistake in the database never opens more.
func TestSQLiteAgentKeyWithStrangeLimitsIsRefused(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
		_, full := c.connect(t, owner, "Full")
		_, limited := c.connectWith(t, owner, "Reader", restjobs.AgentKeyRead, "")
		keys := c.agentKeys
		for name, test := range map[string]struct {
			key    string
			change func(*restjobs.AgentKey)
			works  bool
		}{
			"as stored":                {limited, func(*restjobs.AgentKey) {}, true},
			"unknown access":           {limited, func(k *restjobs.AgentKey) { k.Access = "all" }, false},
			"no access":                {limited, func(k *restjobs.AgentKey) { k.Access = "" }, false},
			"limits lost":              {limited, func(k *restjobs.AgentKey) { k.Access = "write" }, false},
			"unknown access of a full": {full, func(k *restjobs.AgentKey) { k.Access = "all" }, false},
			"limits added to a full":   {full, func(k *restjobs.AgentKey) { k.Access = "read" }, false},
			"a full key as stored":     {full, func(*restjobs.AgentKey) {}, true},
		} {
			c.agentKeys = storedLimits{keys, test.change}
			wantKeyWorks(t, c, test.key, test.works, name)
		}
	})
}

// A tool can call the API many times. A key that is removed in between stops at the next call.
func TestSQLiteAgentRemovedDuringACallStops(t *testing.T) {
	onDurableStores(t, "SQLite", func(t *testing.T, database sessionDatabase) {
		c := agentController(t, database)
		owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
		for _, access := range []string{restjobs.AgentKeyRead, restjobs.AgentKeyWrite} {
			for _, change := range []string{"removed", "limited"} {
				id, key := c.connectWith(t, owner, "Claude", access, "")
				keys, reads := c.agentKeys, 0
				c.agentKeys = storedLimits{keys, func(k *restjobs.AgentKey) {
					if reads++; reads <= 1 {
						return // The check of the request itself.
					}
					if change == "limited" {
						k.Access = "none"
					} else if err := keys.RemoveAgentKey(context.Background(), k.PrincipalID, id); err == nil {
						*k = restjobs.AgentKey{}
					}
				}}
				if text, failed := useTool(t, c, key, "list_goals", `{}`); !failed || strings.Contains(text, `"goals"`) {
					t.Errorf("%s, %s: %v %s", access, change, failed, text)
				}
				c.agentKeys = keys
			}
		}
	})
}
