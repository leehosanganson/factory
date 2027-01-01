package agentmcp

import (
	"context"
	"net/http"
)

// task is one line of a ticket's tasks, as the API answers it. Changing, finishing and removing tasks stays with people.
type task struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Person *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"person,omitempty"`
	State     string   `json:"state"`
	WaitsFor  []string `json:"waits_for"`
	OpenWaits []string `json:"open_waits"`
	Result    string   `json:"result,omitempty"`
}

type taskList struct {
	Tasks []task `json:"tasks"`
}

type listTasks struct {
	ID string `json:"id" desc:"The ticket's id."`
}

func runListTasks(ctx context.Context, factory Factory, arguments listTasks) (any, error) {
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	var list taskList
	return &list, get(ctx, factory, "/v1/threads/"+id+"/tasks", nil, &list)
}

type addTask struct {
	ID       string    `json:"id" desc:"The ticket's id."`
	Text     string    `json:"text" desc:"One line of 1 to 500 characters."`
	Person   string    `json:"person,omitempty" desc:"Who does it: an id or a name from list_people, or me. Omit for nobody yet."`
	WaitsFor *[]string `json:"waits_for,omitempty" desc:"Ids of tasks to finish first. Omit for all tasks above it, [] for none."`
	Above    string    `json:"above,omitempty" desc:"Id of the task to put it above. Omit for the end."`
}

func runAddTask(ctx context.Context, factory Factory, arguments addTask) (any, error) {
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"text": arguments.Text}
	if arguments.Person != "" {
		if body["person"], err = factory.personID(ctx, arguments.Person); err != nil {
			return nil, err
		}
	}
	if arguments.WaitsFor != nil {
		body["waits_for"] = *arguments.WaitsFor
	}
	if arguments.Above != "" {
		body["above"] = arguments.Above
	}
	var added struct {
		taskList
		TaskID string `json:"task_id"`
	}
	if err := send(ctx, factory, http.MethodPost, "/v1/threads/"+id+"/tasks", body, &added); err != nil {
		if hasStatus(err, http.StatusBadRequest) && hasCode(err, "invalid_request") {
			return nil, refuse("The task was not added. It must be one line of 1 to 500 characters.")
		}
		return nil, err
	}
	for _, line := range added.Tasks {
		if line.ID == added.TaskID {
			return line, nil
		}
	}
	return added.taskList, nil
}
