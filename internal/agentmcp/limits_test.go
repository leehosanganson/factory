package agentmcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestToolsOfLimitedAgents(t *testing.T) {
	// A new tool has to be put in one of these groups, so that someone decides about it.
	reads := []string{"project_memory", "search_memory", "read_memory", "list_projects", "list_tickets", "get_ticket", "list_tasks", "list_people", "list_goals", "get_goal", "list_notebooks", "search_notebooks", "list_pages", "read_page"}
	readsAll := []string{"weekly_summary", "list_calendar", "list_schedules", "get_schedule"}
	changes := []string{"remember", "create_ticket", "update_ticket", "comment_on_ticket", "complete_ticket", "add_criterion", "set_criterion_checked", "add_task", "run_tasks", "stop_run", "create_goal", "update_goal", "create_page", "edit_page"}
	changesAll := []string{"create_project", "update_project", "move_folder", "create_event", "update_event", "delete_event", "create_schedule", "update_schedule", "run_schedule", "delete_schedule", "create_notebook"}
	all := slices.Concat(reads, readsAll, changes, changesAll)
	for _, tool := range toolList {
		if !slices.Contains(all, tool.Name) {
			t.Errorf("%s is in no group", tool.Name)
		}
	}
	if len(all) != len(toolList) {
		t.Errorf("the groups name %d tools of %d", len(all), len(toolList))
	}
	for _, agent := range []struct {
		factory Factory
		want    []string
	}{
		{Factory{}, all},
		{Factory{MemoryOnly: true, Admin: true}, []string{"project_memory", "search_memory", "read_memory", "remember"}},
		{Factory{MemoryOnly: true, OneProject: true, ReadOnly: true}, []string{"project_memory", "search_memory", "read_memory", "remember"}},
		{Factory{ReadOnly: true}, slices.Concat(reads, readsAll)},
		{Factory{OneProject: true}, slices.Concat(reads, changes)},
		{Factory{ReadOnly: true, OneProject: true}, reads},
	} {
		var listed struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		answer, _ := post(t, agent.factory, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		if err := json.Unmarshal(answer.Body.Bytes(), &listed); err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, tool := range listed.Result.Tools {
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		want := slices.Sorted(slices.Values(agent.want))
		if !slices.Equal(names, want) {
			t.Errorf("read only %v, one project %v: tools\n%q\nwant\n%q", agent.factory.ReadOnly, agent.factory.OneProject, names, want)
		}
		// A client with an old list calls the others by name. Nothing reaches Factory: Call and Folders are nil here.
		for _, tool := range all {
			if slices.Contains(want, tool) {
				continue
			}
			answer, _ := post(t, agent.factory, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":{}}}`)
			if body := answer.Body.String(); !strings.Contains(body, `"isError":true`) || !strings.Contains(body, "This agent ") {
				t.Errorf("%s answers %s", tool, body)
			}
		}
	}
}

func TestInstructionsNameTheLimits(t *testing.T) {
	for _, agent := range []struct {
		factory       Factory
		read, project bool
	}{{Factory{}, false, false}, {Factory{ReadOnly: true}, true, false}, {Factory{OneProject: true}, false, true}, {Factory{ReadOnly: true, OneProject: true}, true, true}} {
		text := instructionsFor(agent.factory)
		if strings.Contains(text, "only read") != agent.read || strings.Contains(text, "one project") != agent.project {
			t.Errorf("%+v: %s", agent, text)
		}
	}
}
