package restjobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxTasks            = 30
	maxAgentAssignments = 10
	maxTaskResult       = 2000
)

var (
	ErrAgentTasks      = errors.New("agent tasks require PostgreSQL and remote Workers")
	ErrTaskConflict    = errors.New("task revision changed")
	ErrTaskCycle       = errors.New("tasks would wait for each other")
	ErrTaskUnknown     = errors.New("a named task is not in this ticket")
	ErrTaskWaiting     = errors.New("task still waits for another task")
	ErrTaskFinished    = errors.New("task is finished")
	ErrTaskNotFinished = errors.New("task is not finished")
	ErrTaskNotYours    = errors.New("someone else finished the task")
	ErrTaskPerson      = errors.New("person cannot do the task")
	ErrTooManyTasks    = errors.New("ticket holds the most tasks it can")
	ErrTasksOpen       = errors.New("ticket has open tasks")
	ErrTasksAndCheck   = errors.New("a ticket cannot have both tasks and a build and check")
)

// The states of a task. Only the first three are stored: an open task is ready or waiting by what it waits for.
const (
	TaskOpen    = "open"
	TaskDone    = "done"
	TaskSkipped = "skipped"
	TaskReady   = "ready"
	TaskWaiting = "waiting"
)

// TicketTask is one piece of work of a ticket. Lists of them are in the order the people chose.
type TicketTask struct {
	ID, Text, Person, Agent string
	WaitReason              string
	State                   string
	// Result and the finisher stay when a finished task is opened again, until somebody finishes or skips it anew.
	Result                     string
	FinishedBy, FinishedByKind string
	FinishedAt                 time.Time
	AddedBy, AddedByKind       string
	AddedAt                    time.Time
	// WaitsFor are tasks of the same ticket, in the order of the list. The slice is never changed in place.
	WaitsFor []string
	Revision int64
	position int
	ran      bool
}

// TaskStanding is worked out from the whole list each time, and never stored.
type TaskStanding struct {
	State     string
	OpenWaits []string
}

const (
	TaskStop     = "stop"
	TaskRetry    = "retry"
	TaskStart    = "start"
	TaskAdd      = "add"
	TaskEdit     = "edit"
	TaskRemove   = "remove"
	TaskComplete = "complete"
	TaskSkip     = "skip"
	TaskReopen   = "reopen"
)

type TaskChange struct {
	Do string
	// ID and Revision name the task as the person saw it. A new task has neither.
	ID           string
	Revision     int64
	Text         *string
	Person       *string
	TaskAgent    *string `json:",omitempty"`
	IssueVersion string  `json:",omitempty"`
	// WaitsFor of a new task is everything above it when it is nil.
	WaitsFor     *[]string
	Above, Below string
	Result       *string
	// Agent is the agent acting for the authorized person, if any.
	Agent string
	Key   string `json:"-"`
	// Own is for the person of a task who may read its ticket but not change it. They finish the task and take that back.
	Own bool `json:"-"`
	// BadPerson is set when Person cannot do the task now. Only a retry is answered then, as the person may have changed since.
	BadPerson bool `json:"-"`
}

// owned hides every task but the actor's own. It holds for a retry too, as the answer shows the whole list.
func (c TaskChange) owned(tasks []TicketTask, actor string) error {
	if !c.Own {
		return nil
	}
	i := taskIndex(tasks, c.ID)
	if c.Agent != "" || c.Do != TaskComplete && c.Do != TaskReopen || i < 0 || tasks[i].Person != actor {
		return ErrNotFound
	}
	return nil
}

// TaskList is the answer to a change: the whole list as it is now, and the task that was changed.
type TaskList struct {
	Tasks    []TicketTask
	TaskID   string
	Replayed bool
}

func (c TaskChange) agentAddition() bool { return c.Do == TaskAdd && c.Agent != "" }

func (c TaskChange) changer(person string) Changer {
	return CriterionChange{Agent: c.Agent}.changer(person)
}

// normalize checks what needs no list, and returns what identifies the request for a retry.
func (c *TaskChange) normalize() (hash string, err error) {
	c.Key = strings.TrimSpace(c.Key)
	if !validText(c.Key, 1, maxKeyBytes, false) || validatePublicAdmissionKey(c.Key) != nil || c.Above != "" && c.Below != "" {
		return "", ErrInvalidInput
	}
	if c.TaskAgent != nil && (c.Person != nil || *c.TaskAgent != "" && !ValidAgentName(*c.TaskAgent)) {
		return "", ErrInvalidInput
	}
	if c.IssueVersion != "" && (c.Agent != "" || c.Do != TaskStart && c.Do != TaskRetry) {
		return "", ErrInvalidInput
	}
	fields := c.TaskAgent != nil || c.Text != nil || c.Person != nil || c.WaitsFor != nil || c.Above != "" || c.Below != ""
	listAction := c.Do == TaskAdd || c.Do == TaskStart || c.Do == TaskStop
	if listAction != (c.ID == "") || listAction != (c.Revision == 0) || c.Revision < 0 || c.Result != nil && c.Do != TaskComplete {
		return "", ErrInvalidInput
	}
	switch c.Do {
	case TaskAdd:
		if c.Text == nil {
			return "", ErrInvalidInput
		}
	case TaskEdit:
		if !fields {
			return "", ErrInvalidInput
		}
	case TaskStart, TaskStop, TaskRetry, TaskRemove, TaskComplete, TaskSkip, TaskReopen:
		if fields {
			return "", ErrInvalidInput
		}
	default:
		return "", ErrInvalidInput
	}
	if c.Text != nil {
		text, err := criterionText(*c.Text)
		if err != nil {
			return "", err
		}
		c.Text = &text
	}
	if c.Person != nil && *c.Person != "" {
		person, err := normalizePrincipalID(*c.Person)
		if err != nil {
			return "", err
		}
		c.Person = &person
	}
	if c.Result != nil {
		result := strings.TrimSpace(*c.Result)
		if !utf8.ValidString(result) || strings.ContainsRune(result, 0) || utf8.RuneCountInString(result) > maxTaskResult {
			return "", ErrInvalidInput
		}
		c.Result = &result
	}
	if c.WaitsFor != nil && len(*c.WaitsFor) > MaxTasks {
		return "", ErrInvalidInput
	}
	encoded, err := json.Marshal(c)
	if err != nil {
		return "", ErrInvalidInput
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func taskIndex(tasks []TicketTask, id string) int {
	return slices.IndexFunc(tasks, func(t TicketTask) bool { return t.ID == id })
}

// waitsInOrder returns the named tasks once each, in the order of the list.
func waitsInOrder(tasks []TicketTask, ids []string) []string {
	var waits []string
	for _, task := range tasks {
		if slices.Contains(ids, task.ID) {
			waits = append(waits, task.ID)
		}
	}
	return waits
}

func arrangeTasks(tasks []TicketTask) []TicketTask {
	for i := range tasks {
		tasks[i].position = i + 1
		tasks[i].WaitsFor = waitsInOrder(tasks, tasks[i].WaitsFor)
	}
	return tasks
}

// openWaits are the open tasks that hold this one. A skipped task holds nothing itself, but what it waited for still does:
// skipping a step in the middle must not let the end start before the beginning.
func openWaits(tasks []TicketTask, task TicketTask) []string {
	var open []string
	seen := map[string]bool{}
	var walk func([]string)
	walk = func(ids []string) {
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			switch before := tasks[taskIndex(tasks, id)]; before.State {
			case TaskOpen:
				open = append(open, id)
			case TaskSkipped:
				walk(before.WaitsFor)
			}
		}
	}
	walk(task.WaitsFor)
	return waitsInOrder(tasks, open)
}

// TaskStandings says for each task of a list if it is done, ready or waiting.
func TaskStandings(tasks []TicketTask) []TaskStanding {
	standings := make([]TaskStanding, len(tasks))
	for i, task := range tasks {
		standings[i].State = task.State
		if task.State != TaskOpen {
			continue
		}
		standings[i].OpenWaits = openWaits(tasks, task)
		standings[i].State = TaskReady
		if len(standings[i].OpenWaits) > 0 {
			standings[i].State = TaskWaiting
		}
	}
	return standings
}

func HasOpenTask(tasks []TicketTask) bool {
	return slices.ContainsFunc(tasks, func(t TicketTask) bool { return t.State == TaskOpen })
}

// setWaits refuses a task of another ticket, and a circle of tasks that wait for each other.
func setWaits(tasks []TicketTask, task *TicketTask, ids []string) error {
	for _, id := range ids {
		if taskIndex(tasks, id) < 0 {
			return ErrTaskUnknown
		}
	}
	if waitsReach(tasks, ids, task.ID) {
		return ErrTaskCycle
	}
	task.WaitsFor = waitsInOrder(tasks, ids)
	return nil
}

// waitsReach reports whether any of ids is the target or waits for it, also through other tasks.
func waitsReach(tasks []TicketTask, ids []string, target string) bool {
	seen := map[string]bool{}
	var reaches func([]string) bool
	reaches = func(ids []string) bool {
		for _, id := range ids {
			if id == target {
				return true
			}
			if !seen[id] {
				seen[id] = true
				if reaches(tasks[taskIndex(tasks, id)].WaitsFor) {
					return true
				}
			}
		}
		return false
	}
	return reaches(ids)
}

func taskIDs(tasks []TicketTask) []string {
	var ids []string
	for _, task := range tasks {
		ids = append(ids, task.ID)
	}
	return ids
}

// waitsByPlace are the tasks that wait for exactly the tasks above them, finished ones too, as they do when nobody
// chooses. A task that ran or is finished keeps its waits.
func waitsByPlace(tasks []TicketTask) map[string]bool {
	placed := map[string]bool{}
	for i, task := range tasks {
		placed[task.ID] = task.State == TaskOpen && !task.ran && slices.Equal(task.WaitsFor, taskIDs(tasks[:i]))
	}
	return placed
}

// followPlace makes the placed tasks wait for the tasks above them after a move, except where a chosen wait would make
// a circle of it. Waits that still hold go first, so a circle costs a new wait and not an old one.
// Keep this the same as moveTask in frontend/src/task-list.ts.
func followPlace(tasks []TicketTask, placed map[string]bool) {
	for i := range tasks {
		if placed[tasks[i].ID] {
			above := taskIDs(tasks[:i])
			tasks[i].WaitsFor = slices.DeleteFunc(slices.Clone(tasks[i].WaitsFor), func(id string) bool { return !slices.Contains(above, id) })
		}
	}
	for i := range tasks {
		if !placed[tasks[i].ID] {
			continue
		}
		waits := slices.Clone(tasks[i].WaitsFor)
		for _, id := range taskIDs(tasks[:i]) {
			if !slices.Contains(waits, id) && !waitsReach(tasks, []string{id}, tasks[i].ID) {
				waits = append(waits, id)
			}
		}
		tasks[i].WaitsFor = waitsInOrder(tasks, waits)
	}
}

// apply works on a private copy while the store holds the ticket lock, and returns the new list and the changed task.
func (c TaskChange) apply(tasks []TicketTask, person string, agentTasksAdded int) ([]TicketTask, string, error) {
	if c.Do == TaskStart || c.Do == TaskStop {
		return tasks, "", nil
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	by := c.changer(person)
	if c.Do == TaskAdd {
		if len(tasks) >= MaxTasks {
			return nil, "", ErrTooManyTasks
		}
		id, err := newJobID()
		if err != nil {
			return nil, "", err
		}
		task := TicketTask{ID: id, Text: *c.Text, State: TaskOpen, AddedBy: by.ID, AddedByKind: by.Kind, AddedAt: now, Revision: 1}
		if c.agentAddition() && agentTasksAdded >= maxAgentAssignments {
			c.Person, c.TaskAgent = nil, nil
		}
		if c.TaskAgent != nil {
			task.Agent = *c.TaskAgent
		}
		if c.Person != nil {
			task.Person = *c.Person
		}
		at, err := c.place(tasks, len(tasks))
		if err != nil {
			return nil, "", err
		}
		if c.WaitsFor == nil {
			task.WaitsFor = taskIDs(tasks[:at])
		} else if err := setWaits(tasks, &task, *c.WaitsFor); err != nil {
			return nil, "", err
		}
		return arrangeTasks(slices.Insert(tasks, at, task)), id, nil
	}
	i := taskIndex(tasks, c.ID)
	if i < 0 {
		return nil, "", ErrNotFound
	}
	if tasks[i].Revision != c.Revision {
		return nil, "", ErrTaskConflict
	}
	task := tasks[i]
	finish := func(state string) {
		task.State, task.FinishedBy, task.FinishedByKind, task.FinishedAt, task.Result = state, by.ID, by.Kind, now, ""
	}
	switch c.Do {
	case TaskRetry:
		if task.State != TaskOpen || task.Agent == "" || len(openWaits(tasks, task)) > 0 {
			return nil, "", ErrTaskWaiting
		}
		tasks[i].Revision++
		return tasks, c.ID, nil
	case TaskRemove:
		tasks = slices.Delete(tasks, i, i+1)
		for j := range tasks {
			if slices.Contains(tasks[j].WaitsFor, c.ID) {
				tasks[j].WaitsFor = waitsInOrder(tasks, slices.Concat(tasks[j].WaitsFor, task.WaitsFor))
				tasks[j].Revision++
			}
		}
		return arrangeTasks(tasks), c.ID, nil
	case TaskEdit:
		return c.edit(tasks, i)
	case TaskReopen:
		if task.State == TaskOpen {
			return nil, "", ErrTaskNotFinished
		}
		if c.Own && (task.State != TaskDone || task.FinishedBy != by.ID || task.FinishedByKind != by.Kind) {
			return nil, "", ErrTaskNotYours
		}
		reopenTask(tasks, i)
		return tasks, c.ID, nil
	}
	if task.State != TaskOpen {
		return nil, "", ErrTaskFinished
	}
	if c.Do == TaskSkip {
		finish(TaskSkipped)
	} else {
		if len(openWaits(tasks, task)) > 0 {
			return nil, "", ErrTaskWaiting
		}
		finish(TaskDone)
		if c.Result != nil {
			task.Result = *c.Result
		}
	}
	task.Revision++
	tasks[i] = task
	return tasks, c.ID, nil
}

// reopenTask also opens the done tasks that waited for this one. A skipped task stays skipped, but passes it on.
func reopenTask(tasks []TicketTask, i int) {
	tasks[i].State = TaskOpen
	tasks[i].Revision++
	seen := map[string]bool{}
	var open func(id string)
	open = func(id string) {
		for j := range tasks {
			if seen[tasks[j].ID] || !slices.Contains(tasks[j].WaitsFor, id) {
				continue
			}
			seen[tasks[j].ID] = true
			if tasks[j].State == TaskDone {
				tasks[j].State = TaskOpen
				tasks[j].Revision++
			}
			open(tasks[j].ID)
		}
	}
	open(tasks[i].ID)
}

func (c TaskChange) edit(tasks []TicketTask, i int) ([]TicketTask, string, error) {
	task := tasks[i]
	if task.State != TaskOpen && (c.TaskAgent != nil || c.Text != nil || c.Person != nil || c.WaitsFor != nil) {
		return nil, "", ErrTaskFinished
	}
	if c.Text != nil {
		task.Text = *c.Text
	}
	if c.Person != nil {
		task.Person, task.Agent = *c.Person, ""
	}
	if c.TaskAgent != nil {
		task.Agent, task.Person = *c.TaskAgent, ""
	}
	if c.WaitsFor != nil {
		if err := setWaits(tasks, &task, *c.WaitsFor); err != nil {
			return nil, "", err
		}
	}
	changed := task.Agent != tasks[i].Agent || task.Text != tasks[i].Text || task.Person != tasks[i].Person || !slices.Equal(task.WaitsFor, tasks[i].WaitsFor)
	at := i
	moved := c.Above != "" || c.Below != ""
	placed := waitsByPlace(tasks)
	if c.WaitsFor != nil {
		placed[c.ID] = false
	}
	if moved {
		if c.Above+c.Below == c.ID {
			return nil, "", ErrInvalidInput
		}
		rest := slices.Delete(slices.Clone(tasks), i, i+1)
		var err error
		if at, err = c.place(rest, i); err != nil {
			return nil, "", err
		}
		tasks = slices.Insert(rest, at, task)
	}
	// A move keeps the revision, so two people who move tasks at once never refuse each other: the last move wins.
	if changed {
		task.Revision++
	}
	tasks[at] = task
	tasks = arrangeTasks(tasks)
	if moved {
		followPlace(tasks, placed)
	}
	return tasks, c.ID, nil
}

// place is where a task goes in a list that does not hold it.
func (c TaskChange) place(tasks []TicketTask, usual int) (int, error) {
	if c.Above == "" && c.Below == "" {
		return usual, nil
	}
	at := taskIndex(tasks, c.Above+c.Below)
	if at < 0 {
		return 0, ErrTaskUnknown
	}
	if c.Below != "" {
		at++
	}
	return at, nil
}

// sameTasks relies on every change of a task raising its revision or its place.
func sameTasks(a, b []TicketTask) bool {
	return slices.EqualFunc(a, b, func(a, b TicketTask) bool {
		return a.ID == b.ID && a.Revision == b.Revision && a.position == b.position
	})
}

type taskReplayKey struct{ principal, key string }

type taskReplay struct{ hash, taskID string }

func (m *LocalManager) TicketTasks(_ context.Context, id string) ([]TicketTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.threads[id]; t != nil {
		return slices.Clone(t.tasks), nil
	}
	return nil, nil
}

// ChangeTicketTaskAs answers a stale revision with ErrTaskConflict and the list as it is now.
func (m *LocalManager) ChangeTicketTaskAs(id, actor string, operator bool, change TaskChange) (TaskList, error) {
	if change.Do == TaskStart || change.Do == TaskStop || change.Do == TaskRetry || change.TaskAgent != nil && *change.TaskAgent != "" {
		return TaskList{}, ErrAgentTasks
	}
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return TaskList{}, err
	}
	hash, err := change.normalize()
	if err != nil {
		return TaskList{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.changeThreadLocked(id, actor, operator || change.Own)
	if err != nil {
		return TaskList{}, err
	}
	if err := change.owned(t.tasks, actor); err != nil {
		return TaskList{}, err
	}
	key := taskReplayKey{actor, change.Key}
	if earlier, ok := t.taskReplays[key]; ok {
		if earlier.hash != hash {
			return TaskList{}, ErrIdempotencyConflict
		}
		return TaskList{Tasks: slices.Clone(t.tasks), TaskID: earlier.taskID, Replayed: true}, nil
	}
	if change.BadPerson {
		return TaskList{}, ErrTaskPerson
	}
	if t.completedAt != nil {
		return TaskList{}, ErrThreadClosed
	}
	if t.paired && change.Do == TaskAdd {
		return TaskList{}, ErrTasksAndCheck
	}
	next, taskID, err := change.apply(slices.Clone(t.tasks), actor, t.agentTasksAdded)
	if err != nil {
		return TaskList{Tasks: slices.Clone(t.tasks)}, err
	}
	if !sameTasks(next, t.tasks) {
		if change.agentAddition() {
			t.agentTasksAdded++
		}
		t.tasks = next
		t.mark(change.changer(actor))
		m.touchThreadLocked(id)
	}
	if t.taskReplays == nil {
		t.taskReplays = map[taskReplayKey]taskReplay{}
	}
	t.taskReplays[key] = taskReplay{hash, taskID}
	return TaskList{Tasks: slices.Clone(next), TaskID: taskID}, nil
}

// InitialTask numbers waits from one in the submitted order. An omitted list
// waits for all preceding tasks; an empty list explicitly waits for none.
type InitialTask struct {
	Text     string `json:"text"`
	Person   string `json:"person,omitempty"`
	Agent    string `json:"agent,omitempty"`
	WaitsFor []int  `json:"waits_for"`
}

func (t Ticket) initialTasks(actor string, agents bool) ([]TicketTask, error) {
	if len(t.Tasks) == 0 && !t.StartTasks {
		return nil, nil
	}
	if len(t.Tasks) == 0 || len(t.Tasks) > MaxTasks || t.Via != "" || t.Owner != "" || t.PlanAgent != "" || t.Backlog && t.StartTasks {
		return nil, ErrInvalidInput
	}
	var tasks []TicketTask
	hasAgent := false
	for _, row := range t.Tasks {
		change := TaskChange{Key: "initial", Do: TaskAdd, Text: &row.Text, WaitsFor: &[]string{}}
		if row.Person != "" {
			change.Person = &row.Person
		}
		if row.Agent != "" {
			if !agents {
				return nil, ErrAgentTasks
			}
			change.TaskAgent = &row.Agent
			hasAgent = true
		}
		if _, err := change.normalize(); err != nil {
			return nil, err
		}
		var err error
		tasks, _, err = change.apply(tasks, actor, 0)
		if err != nil {
			return nil, err
		}
	}
	if t.StartTasks && !hasAgent {
		return nil, ErrInvalidInput
	}
	// Moving a row can make it wait for a later one. Allocate all IDs before linking them.
	for i, row := range t.Tasks {
		var ids []string
		if row.WaitsFor == nil {
			for _, prior := range tasks[:i] {
				ids = append(ids, prior.ID)
			}
		}
		for _, n := range row.WaitsFor {
			if n < 1 || n > len(tasks) || slices.Contains(ids, tasks[n-1].ID) {
				return nil, ErrInvalidInput
			}
			ids = append(ids, tasks[n-1].ID)
		}
		if err := setWaits(tasks, &tasks[i], ids); err != nil {
			return nil, err
		}
	}
	return tasks, nil
}
