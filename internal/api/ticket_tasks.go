package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type ticketTask struct {
	ID     string                `json:"id"`
	Text   string                `json:"text"`
	Agent  string                `json:"agent,omitempty"`
	Runs   []restjobs.TicketStep `json:"runs,omitempty"`
	Person *namedPerson          `json:"person,omitempty"`
	State  string                `json:"state"`
	// WaitsFor is what somebody chose, and OpenWaits what still holds the task now.
	WaitsFor   []string    `json:"waits_for"`
	OpenWaits  []string    `json:"open_waits"`
	Result     string      `json:"result,omitempty"`
	FinishedBy *assetAdder `json:"finished_by,omitempty"`
	FinishedAt *time.Time  `json:"finished_at,omitempty"`
	AddedBy    assetAdder  `json:"added_by"`
	AddedAt    time.Time   `json:"added_at"`
	Revision   int64       `json:"revision"`
}

type namedPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ticketTasks struct {
	Tasks      []ticketTask `json:"tasks"`
	WaitReason string       `json:"wait_reason,omitempty"`
	// TaskID is the task that a change added or changed.
	TaskID   string `json:"task_id,omitempty"`
	Replayed bool   `json:"replayed,omitempty"`
}

// namedChanger names the person or agent the store keeps by an ID.
func (h *Handler) namedChanger(id, kind string) assetAdder {
	by := assetAdder{ID: id, Kind: kind}
	if kind != restjobs.ChangerAgent {
		by.Name = h.PersonName(id)
		return by
	}
	by.ID, by.Name, _ = strings.Cut(id, ":")
	if by.Name == "" {
		by.Name = agentLabel(by.ID, h.agentStatuses())
	}
	return by
}

func (h *Handler) ticketTasks(tasks []restjobs.TicketTask) ticketTasks {
	standings := restjobs.TaskStandings(tasks)
	answer := ticketTasks{Tasks: []ticketTask{}}
	for i, task := range tasks {
		answer.WaitReason = task.WaitReason
		line := ticketTask{Agent: task.Agent, ID: task.ID, Text: task.Text, State: standings[i].State, WaitsFor: append([]string{}, task.WaitsFor...), OpenWaits: append([]string{}, standings[i].OpenWaits...),
			Result: task.Result, AddedBy: h.namedChanger(task.AddedBy, task.AddedByKind), AddedAt: task.AddedAt, Revision: task.Revision}
		if task.Person != "" {
			line.Person = &namedPerson{task.Person, h.PersonName(task.Person)}
		}
		if task.FinishedBy != "" {
			by := h.namedChanger(task.FinishedBy, task.FinishedByKind)
			line.FinishedBy, line.FinishedAt = &by, &task.FinishedAt
		}
		answer.Tasks = append(answer.Tasks, line)
	}
	return answer
}

// A pair remains governed by the step controls, not by editable task rows.
// Group its run history without counting a withdrawn assignment as a run.
func (h *Handler) pairTasks(s restjobs.ThreadSnapshot) ticketTasks {
	last := s.Steps[len(s.Steps)-1]
	jobs := make(map[string]restjobs.Snapshot, len(s.Jobs))
	for _, job := range s.Jobs {
		jobs[job.ID] = job
	}
	first := jobs[s.Steps[0].JobID]
	if first.ID == "" {
		// Only an unclaimed, withdrawn assignment remains.
		return ticketTasks{Tasks: []ticketTask{}}
	}
	makeTask := func(kind, text, role string) ticketTask {
		task := ticketTask{ID: kind, Text: text, State: "ready", WaitsFor: []string{}, OpenWaits: []string{},
			AddedBy: h.namedChanger(first.Submitter, restjobs.ChangerPerson), AddedAt: first.CreatedAt, Revision: 1}
		switch role {
		case restjobs.OwnerStep:
			if owner := s.Thread.Owner; owner != "" {
				task.Person = &namedPerson{owner, h.PersonName(owner)}
			}
		case restjobs.SkipStep:
			task.State = "skipped"
		default:
			task.Agent = role
		}
		return task
	}
	build := makeTask("build", "Build", last.Builder)
	check := makeTask("check", "Check", last.Checker)
	check.WaitsFor = []string{build.ID}
	for _, step := range s.Steps {
		job, ok := jobs[step.JobID]
		if !ok {
			continue
		}
		task := &build
		if step.Kind == "check" {
			task = &check
		}
		if step.State == restjobs.StatusQueued {
			step.WaitReason = h.ticketStepWait(step, restjobs.ThreadRepository(s))
		}
		task.Runs = append(task.Runs, step)
		if task.Agent == "" {
			continue
		}
		switch {
		case step.State == restjobs.StatusRunning && s.Thread.Status == restjobs.ThreadStatusNeedAttention:
			task.State = "need_attention"
		case job.AwaitingAnswer():
			task.State = "needs_answer"
		case step.State == restjobs.StatusSucceeded:
			task.State = "done"
		default:
			task.State = string(step.State)
		}
	}
	if build.State != "skipped" && build.State != "done" && check.State != "skipped" {
		check.State, check.OpenWaits = "waiting", check.WaitsFor
	}
	return ticketTasks{Tasks: []ticketTask{build, check}}
}

func (h *Handler) readTicketTasks(c routeCall) {
	v := h.viewer(c.r, c.caller)
	thread, tasks, err := v.taskList(c.r.Context(), c.params["id"])
	if err != nil {
		h.writeManagerError(c.w, err)
		return
	}
	if len(thread.Steps) > 0 && restjobs.HoldsThread(c.caller.ID, thread.Thread.Submitter, thread.Thread.Owner) {
		writeJSON(c.w, http.StatusOK, h.pairTasks(thread))
		return
	}
	list := h.ticketTasks(tasks)
	// An operator may start, stop and retry the tasks of every ticket, so needs to see how they stand.
	if v.operator() || restjobs.HoldsThread(c.caller.ID, thread.Thread.Submitter, thread.Thread.Owner) {
		for i := range list.Tasks {
			task := &list.Tasks[i]
			for _, job := range thread.Jobs {
				if job.Line != task.ID {
					continue
				}
				run := restjobs.TicketStep{Kind: "task", JobID: job.ID, State: job.Status, Agent: job.Request.Agent, Round: len(task.Runs) + 1}
				switch {
				case job.Status == restjobs.StatusQueued:
					run.WaitReason = h.ticketStepWait(run, restjobs.ThreadRepository(thread))
				case job.Status == restjobs.StatusRunning && thread.Thread.Status == restjobs.ThreadStatusNeedAttention:
					run.State = "need_attention"
				case job.AwaitingAnswer():
					run.State = "needs_answer"
				}
				task.Runs = append(task.Runs, run)
			}
		}
	}
	writeJSON(c.w, http.StatusOK, list)
}

// openTasks refuses what would finish a ticket before anything that cannot be undone. The store checks again under lock.
func (v viewer) openTasks(ctx context.Context, thread restjobs.ThreadSnapshot) error {
	if thread.Thread.CompletedAt != nil {
		return nil
	}
	tasks, err := v.ticketTasks(ctx, thread)
	if err == nil && restjobs.HasOpenTask(tasks) {
		err = restjobs.ErrTasksOpen
	}
	return err
}

// taskDoer refuses anyone who is not a person that may open the ticket, in words that say what to do instead.
func (h *Handler) taskDoer(r *http.Request, thread restjobs.ThreadSnapshot, id string) string {
	if person, ok := h.enabledPerson(id); ok {
		doer := h.viewer(r, person)
		doer.teammate = person.Role == "submitter" // They read it in the web app, however this request came in.
		if doer.readsTicket(thread) {
			return ""
		}
	}
	if _, agent := h.agentStatuses()[id]; agent || id == restjobs.AgentAutomatic {
		return "Use agent instead of person for an agent."
	}
	return "Choose an active person who may open this ticket, or leave it empty."
}

// changeTicketTask serves every change. The last part of the path says which one, except for adding, editing and removing.
func (h *Handler) changeTicketTask(c routeCall) {
	w, r, id := c.w, c.r, c.params["id"]
	person := h.viewer(r, c.caller)
	store, ok := h.threadWriter(w, person)
	if !ok {
		return
	}
	change := restjobs.TaskChange{ID: c.params["task"]}
	switch {
	case change.ID == "" && strings.HasSuffix(r.URL.Path, "/tasks"):
		change.Do = restjobs.TaskAdd
	case r.Method == http.MethodPatch:
		change.Do = restjobs.TaskEdit
	case r.Method == http.MethodDelete:
		change.Do = restjobs.TaskRemove
	default:
		change.Do = r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	}
	thread, err := person.OwnThread(id)
	if errors.Is(err, restjobs.ErrNotFound) && !person.connectedAgent && (change.Do == restjobs.TaskComplete || change.Do == restjobs.TaskReopen) {
		// The store checks under lock that the task is theirs.
		change.Own = true
		thread, _, err = person.taskList(r.Context(), id)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "A single Idempotency-Key is required.")
		return
	}
	change.Key = keys[0]
	if agent, ok := actingAgent(r); ok {
		// Keep the display name even if the connected key goes away.
		change.Agent = "connected-" + agent.ID + ":" + agent.Name
	}
	var fields []string
	status := http.StatusOK
	switch change.Do {
	case restjobs.TaskAdd:
		fields, status = []string{"text", "person", "waits_for", "agent", "above", "below"}, http.StatusCreated
		if person.connectedAgent {
			fields = fields[:4] // An agent's task goes last, never ahead of what a person planned.
		}
	case restjobs.TaskEdit:
		fields = []string{"text", "person", "waits_for", "agent", "above", "below"}
	case restjobs.TaskComplete:
		fields = []string{"result"}
	case restjobs.TaskStart, restjobs.TaskRetry:
		if !bodyless(r) {
			fields = []string{"issue_version"}
		}
	}
	if change.ID != "" {
		if change.Revision, ok = scheduleIfMatch(w, r); !ok {
			return
		}
	}
	if fields == nil || change.Do == restjobs.TaskComplete && bodyless(r) {
		if !bodyless(r) {
			h.writeManagerError(w, restjobs.ErrInvalidInput)
			return
		}
	} else {
		var raw map[string]json.RawMessage
		if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, fields, &raw) {
			return
		}
		targets := map[string]any{"issue_version": &change.IssueVersion, "agent": &change.TaskAgent, "text": &change.Text, "person": &change.Person, "waits_for": &change.WaitsFor, "above": &change.Above, "below": &change.Below, "result": &change.Result}
		for name, value := range raw {
			if !slices.Contains(fields, name) || string(value) == "null" || json.Unmarshal(value, targets[name]) != nil || (name == "above" || name == "below") && string(value) == `""` {
				h.writeManagerError(w, restjobs.ErrInvalidInput)
				return
			}
		}
	}
	if change.TaskAgent != nil && *change.TaskAgent != "" || change.Do == restjobs.TaskStart || change.Do == restjobs.TaskRetry {
		if h.config.RemoteWorkerAPI == nil {
			writeError(w, 409, "agent_tasks_unavailable", restjobs.ErrAgentTasks.Error())
			return
		}
		if !h.assignmentAllowed(restjobs.ThreadRepository(thread)) {
			writeError(w, 400, "invalid_request", "You cannot start an agent in this project.")
			return
		}
		check := func(agent string) bool {
			if agent != "" && agent != restjobs.AgentAutomatic && h.agentChoiceError(agent) != "" {
				writeError(w, 400, "invalid_request", "Choose an available agent.")
				return false
			}
			return true
		}
		if change.TaskAgent != nil && !check(*change.TaskAgent) {
			return
		}
		if change.Do == restjobs.TaskStart || change.Do == restjobs.TaskRetry {
			version, ok := h.issueReview(w, r, person, thread, change.IssueVersion)
			if !ok {
				return
			}
			change.IssueVersion = version
			tasks, err := person.ticketTasks(r.Context(), thread)
			if err != nil {
				h.writeManagerError(w, err)
				return
			}
			for _, task := range tasks {
				if task.State == restjobs.TaskOpen && (change.ID == "" || task.ID == change.ID) && !check(task.Agent) {
					return
				}
			}
		}
	}
	var refusal string
	if change.Person != nil && *change.Person != "" {
		refusal = h.taskDoer(r, thread, *change.Person)
		change.BadPerson = refusal != ""
	}
	list, err := store.ChangeTicketTaskAs(id, c.caller.ID, c.caller.Role == "operator", change)
	if errors.Is(err, restjobs.ErrAgentTasks) {
		writeError(w, 409, "agent_tasks_unavailable", err.Error())
		return
	}
	if errors.Is(err, restjobs.ErrTaskPerson) {
		writeError(w, http.StatusBadRequest, "invalid_person", refusal)
		return
	}
	if errors.Is(err, restjobs.ErrTaskConflict) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": errorDTO{Code: "revision_conflict", Message: "This task changed. Read the list again."}, "current": h.ticketTasks(list.Tasks)})
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	switch change.Do {
	case restjobs.TaskRemove, restjobs.TaskComplete, restjobs.TaskSkip:
		// The last open task may have held a ticket whose change is merged already.
		select {
		case h.reviewWake <- id:
		default:
		}
	}
	answer := h.ticketTasks(list.Tasks)
	answer.TaskID, answer.Replayed = list.TaskID, list.Replayed
	writeJSON(w, status, answer)
}

func (h *Handler) initialTasks(w http.ResponseWriter, r *http.Request, body json.RawMessage, thread restjobs.Thread) ([]restjobs.InitialTask, bool) {
	var rows []map[string]json.RawMessage
	invalid := func() ([]restjobs.InitialTask, bool) {
		h.writeManagerError(w, restjobs.ErrInvalidInput)
		return nil, false
	}
	if json.Unmarshal(body, &rows) != nil || len(rows) == 0 || len(rows) > restjobs.MaxTasks {
		return invalid()
	}
	tasks := make([]restjobs.InitialTask, len(rows))
	for i, row := range rows {
		task := &tasks[i]
		targets := map[string]any{"text": &task.Text, "agent": &task.Agent, "person": &task.Person, "waits_for": &task.WaitsFor}
		if row["text"] == nil || row["person"] != nil && row["agent"] != nil {
			return invalid()
		}
		for name, raw := range row {
			if targets[name] == nil || string(raw) == "null" || json.Unmarshal(raw, targets[name]) != nil {
				return invalid()
			}
		}
		if task.Person != "" {
			if reason := h.taskDoer(r, restjobs.ThreadSnapshot{Thread: thread}, task.Person); reason != "" {
				writeError(w, 400, "invalid_person", reason)
				return nil, false
			}
		}
		if task.Agent != "" {
			if h.config.RemoteWorkerAPI == nil {
				writeError(w, 409, "agent_tasks_unavailable", restjobs.ErrAgentTasks.Error())
				return nil, false
			}
			if !h.assignmentAllowed(thread.Repository) || task.Agent != restjobs.AgentAutomatic && h.agentChoiceError(task.Agent) != "" {
				writeError(w, 400, "invalid_request", "Choose an available agent.")
				return nil, false
			}
		}
	}
	return tasks, true
}
