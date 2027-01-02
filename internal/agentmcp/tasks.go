package agentmcp

import (
	"context"
	"encoding/json"
	"net/http"
)

// task is one line of a ticket's tasks, as the API answers it. Changing, finishing and removing tasks stays with people.
type task struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Agent  string `json:"agent,omitempty"`
	Person *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"person,omitempty"`
	Revision  int64             `json:"revision,omitempty"`
	State     string            `json:"state"`
	WaitsFor  []string          `json:"waits_for"`
	OpenWaits []string          `json:"open_waits"`
	Result    string            `json:"result,omitempty"`
	Runs      []json.RawMessage `json:"runs,omitempty"`
}

type taskList struct {
	Tasks      []task `json:"tasks"`
	WaitReason string `json:"wait_reason,omitempty"`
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
	Person   string    `json:"person,omitempty" desc:"Person id, name or me."`
	Agent    string    `json:"agent,omitempty" desc:"Agent instead of person."`
	WaitsFor *[]string `json:"waits_for,omitempty" desc:"Ids of tasks to finish first. Omit for all tasks above it, [] for none."`
}

func runAddTask(ctx context.Context, factory Factory, arguments addTask) (any, error) {
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"text": arguments.Text}
	if arguments.Agent != "" {
		body["agent"] = arguments.Agent
	}
	if arguments.Person != "" {
		if body["person"], err = factory.personID(ctx, arguments.Person); err != nil {
			return nil, err
		}
	}
	if arguments.WaitsFor != nil {
		body["waits_for"] = *arguments.WaitsFor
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
			if (arguments.Person != "" || arguments.Agent != "") && line.Agent == "" && line.Person == nil {
				return struct {
					task
					Notice string `json:"notice"`
				}{line, "After ten tasks from agents, a person must assign the rest."}, nil
			}
			return line, nil
		}
	}
	return added.taskList, nil
}

type runTasks struct {
	ID       string `json:"id" desc:"Ticket id."`
	Action   string `json:"action" desc:"start, stop or retry."`
	Task     string `json:"task,omitempty" desc:"Task id for retry."`
	Revision int64  `json:"revision,omitempty" desc:"Task revision for retry."`
}

func runTaskAction(ctx context.Context, f Factory, a runTasks) (any, error) {
	id, err := segment("a ticket id", a.ID)
	if err != nil {
		return nil, err
	}
	path := "/v1/threads/" + id + "/tasks/"
	switch a.Action {
	case "start", "stop":
		if a.Revision != 0 || a.Task != "" {
			return nil, refuse("Only retry takes a task.")
		}
	case "retry":
		task, err := segment("a task id", a.Task)
		if err != nil {
			return nil, err
		}
		if a.Revision < 1 {
			return nil, refuse("Give the task revision.")
		}
		path += task + "/"
	default:
		return nil, refuse("Choose start, stop or retry.")
	}
	var list taskList
	return &list, f.requestAt(ctx, http.MethodPost, path+a.Action, nil, nil, a.Revision, &list)
}
