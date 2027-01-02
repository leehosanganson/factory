package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// taskBook changes the tasks of one ticket in a test, and names them by their text.
type taskBook struct {
	t     *testing.T
	store blockerTestStore
	id    string
	keys  int
}

func newTaskBook(t *testing.T, store blockerTestStore, key string) *taskBook {
	t.Helper()
	thread, _, err := store.CreateTicketAs(key, "alice", Ticket{Repository: "widget", Task: key, Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	return &taskBook{t: t, store: store, id: thread.Thread.ID}
}

func (b *taskBook) list() []TicketTask {
	b.t.Helper()
	tasks, err := b.store.TicketTasks(b.t.Context(), b.id)
	if err != nil {
		b.t.Fatal(err)
	}
	return tasks
}

func (b *taskBook) task(text string) TicketTask {
	b.t.Helper()
	for _, task := range b.list() {
		if task.Text == text {
			return task
		}
	}
	b.t.Fatalf("no task %q", text)
	return TicketTask{}
}

func (b *taskBook) ids(texts ...string) *[]string {
	b.t.Helper()
	ids := []string{}
	for _, text := range texts {
		ids = append(ids, b.task(text).ID)
	}
	return &ids
}

func (b *taskBook) try(actor string, change TaskChange, want error) TaskList {
	b.t.Helper()
	if change.Key == "" {
		b.keys++
		change.Key = fmt.Sprintf("change-%d", b.keys)
	}
	list, err := b.store.ChangeTicketTaskAs(b.id, actor, false, change)
	if !errors.Is(err, want) {
		b.t.Fatalf("%s %+v: %v, want %v", actor, change, err, want)
	}
	return list
}

func (b *taskBook) add(text string, waits *[]string) {
	b.t.Helper()
	b.try("alice", TaskChange{Do: TaskAdd, Text: &text, WaitsFor: waits}, nil)
}

// do changes the task as it is now.
func (b *taskBook) do(do, text string, change TaskChange, want error) {
	b.t.Helper()
	task := b.task(text)
	change.Do, change.ID, change.Revision = do, task.ID, task.Revision
	b.try("alice", change, want)
}

// want compares the list with lines such as "paint waiting: sand prime".
func (b *taskBook) want(lines ...string) {
	b.t.Helper()
	tasks := b.list()
	names := map[string]string{}
	for _, task := range tasks {
		names[task.ID] = task.Text
	}
	var got []string
	for i, standing := range TaskStandings(tasks) {
		line := tasks[i].Text + " " + standing.State
		for j, id := range standing.OpenWaits {
			if j == 0 {
				line += ":"
			}
			line += " " + names[id]
		}
		got = append(got, line)
	}
	if !slices.Equal(got, lines) {
		b.t.Fatalf("tasks are\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(lines, "\n  "))
	}
}

func TestPostgresAgentTaskLimit(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		b := newTaskBook(t, s, "agent-limit")
		b.add("by a person", nil)
		person := "bob"
		for i := 1; i <= 11; i++ {
			text := fmt.Sprintf("task %d", i)
			c := TaskChange{Do: TaskAdd, Agent: "connected-a:Agent", Text: &text, Person: &person, Key: text}
			b.try("alice", c, nil)
			if !b.try("alice", c, nil).Replayed {
				t.Fatal("not replayed")
			}
			if got := b.task(text); (got.Person == person) != (i <= 10) || got.AddedByKind != ChangerAgent {
				t.Fatalf("%d: %+v", i, got)
			}
			b.do(TaskRemove, text, TaskChange{}, nil)
		}
	})
}

func TestPostgresTaskAgentStorage(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		b := newTaskBook(t, s, "agent-task")
		text, agent, person := "build", "builder", "bob"
		add := TaskChange{Do: TaskAdd, Text: &text, TaskAgent: &agent}
		if _, ok := s.(*PostgresStore); !ok {
			b.try("alice", add, ErrAgentTasks)
			b.want()
			return
		}
		b.try("alice", add, nil)
		if task := b.task(text); task.Agent != agent || task.Person != "" {
			t.Fatalf("agent: %+v", task)
		}
		b.do(TaskEdit, text, TaskChange{Person: &person}, nil)
		if task := b.task(text); task.Agent != "" || task.Person != person {
			t.Fatalf("person: %+v", task)
		}
	})
}

func TestPostgresTicketTasks(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Paint the hall")
		if b.want(); len(b.list()) != 0 {
			t.Fatal("a new ticket has tasks")
		}
		watch := watchChanges(t, store.(ThreadChangeStore))
		b.add("sand", nil)
		watch.expect("first task", b.id)
		b.add("prime", nil)
		b.add("paint", nil)
		b.add("buy tea", &[]string{})
		b.want("sand ready", "prime waiting: sand", "paint waiting: sand prime", "buy tea ready")

		// Who adds, holds and finishes a task is kept.
		text, person, result := " clean up ", "dana", "  Two coats.\nDry. "
		list := b.try("bob", TaskChange{Do: TaskAdd, Text: &text, Person: &person, Above: b.task("buy tea").ID, WaitsFor: b.ids("paint", "paint")}, nil)
		added := b.task("clean up")
		if list.TaskID != added.ID || len(list.Tasks) != 5 || added.AddedBy != "bob" || added.AddedByKind != ChangerPerson || added.AddedAt.IsZero() || added.Person != "dana" || added.Revision != 1 || len(added.WaitsFor) != 1 {
			t.Fatalf("added %+v in %+v", added, list)
		}
		b.want("sand ready", "prime waiting: sand", "paint waiting: sand prime", "clean up waiting: paint", "buy tea ready")
		b.do(TaskComplete, "prime", TaskChange{}, ErrTaskWaiting)
		b.do(TaskComplete, "sand", TaskChange{Result: &result}, nil)
		done := b.task("sand")
		if done.State != TaskDone || done.Result != "Two coats.\nDry." || done.FinishedBy != "alice" || done.FinishedByKind != ChangerPerson || done.FinishedAt.IsZero() {
			t.Fatalf("finished %+v", done)
		}
		b.want("sand done", "prime ready", "paint waiting: prime", "clean up waiting: paint", "buy tea ready")

		// A finished task keeps its words until it is opened again; only its place can change.
		b.do(TaskEdit, "sand", TaskChange{Text: &person}, ErrTaskFinished)
		b.do(TaskComplete, "sand", TaskChange{}, ErrTaskFinished)
		b.do(TaskSkip, "sand", TaskChange{}, ErrTaskFinished)
		b.do(TaskReopen, "prime", TaskChange{}, ErrTaskNotFinished)
		b.do(TaskEdit, "sand", TaskChange{Below: b.task("prime").ID}, nil)
		b.want("prime ready", "sand done", "paint waiting: prime", "clean up waiting: paint", "buy tea ready")
		b.do(TaskEdit, "buy tea", TaskChange{Above: b.task("prime").ID}, nil)
		b.want("buy tea ready", "prime waiting: buy tea", "sand done", "paint waiting: buy tea prime", "clean up waiting: paint")
		b.do(TaskEdit, "prime", TaskChange{WaitsFor: b.ids()}, nil)
		b.do(TaskEdit, "paint", TaskChange{WaitsFor: b.ids("prime")}, nil)

		// One edit can change everything, and one without a difference changes nothing.
		text, person = "drink tea", "alice"
		b.do(TaskEdit, "buy tea", TaskChange{Text: &text, Person: &person, WaitsFor: b.ids("paint", "sand")}, nil)
		b.want("drink tea waiting: paint", "prime ready", "sand done", "paint waiting: prime", "clean up waiting: paint")
		before := b.task("drink tea")
		if before.Person != "alice" || before.Revision != 2 {
			t.Fatalf("edited %+v", before)
		}
		b.do(TaskEdit, "drink tea", TaskChange{Text: &text, WaitsFor: b.ids("sand", "paint"), Above: b.task("prime").ID}, nil)
		nobody := ""
		if same := b.task("drink tea"); same.Revision != before.Revision {
			t.Fatalf("an edit without a difference: %+v", same)
		}
		b.do(TaskEdit, "drink tea", TaskChange{Person: &nobody}, nil)
		if b.task("drink tea").Person != "" {
			t.Fatal("the task still has a person")
		}
		thread, err := store.GetThread(b.id)
		if err != nil || thread.Thread.UpdatedBy != (Changer{ChangerPerson, "alice"}) {
			t.Fatalf("ticket changed by %+v, %v", thread.Thread.UpdatedBy, err)
		}
	})
}

func TestPostgresTicketTaskWaits(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Bake")
		for _, text := range []string{"mix", "rest", "bake", "cool"} {
			waits := &[]string{}
			if tasks := b.list(); len(tasks) > 0 {
				waits = &[]string{tasks[len(tasks)-1].ID}
			}
			b.add(text, waits)
		}
		b.want("mix ready", "rest waiting: mix", "bake waiting: rest", "cool waiting: bake")

		// A circle is refused, however long, and so is a task of another ticket.
		b.do(TaskEdit, "mix", TaskChange{WaitsFor: b.ids("mix")}, ErrTaskCycle)
		b.do(TaskEdit, "mix", TaskChange{WaitsFor: b.ids("cool")}, ErrTaskCycle)
		other := newTaskBook(t, store, "Another")
		other.add("elsewhere", nil)
		b.do(TaskEdit, "cool", TaskChange{WaitsFor: other.ids("elsewhere")}, ErrTaskUnknown)
		b.do(TaskEdit, "cool", TaskChange{Above: other.task("elsewhere").ID}, ErrTaskUnknown)
		elsewhere := other.task("elsewhere")
		b.try("alice", TaskChange{Do: TaskComplete, ID: elsewhere.ID, Revision: 1}, ErrNotFound)
		b.want("mix ready", "rest waiting: mix", "bake waiting: rest", "cool waiting: bake")

		// A skipped task passes on what it waited for.
		b.do(TaskSkip, "rest", TaskChange{}, nil)
		b.want("mix ready", "rest skipped", "bake waiting: mix", "cool waiting: bake")
		b.do(TaskComplete, "mix", TaskChange{}, nil)
		result := "Golden"
		b.do(TaskComplete, "bake", TaskChange{Result: &result}, nil)
		b.do(TaskComplete, "cool", TaskChange{}, nil)
		b.want("mix done", "rest skipped", "bake done", "cool done")

		// Opening one again opens what was built on it, also through the skipped task, and the results stay.
		baked := b.task("bake")
		b.do(TaskReopen, "mix", TaskChange{}, nil)
		b.want("mix ready", "rest skipped", "bake waiting: mix", "cool waiting: bake")
		if again := b.task("bake"); again.Result != "Golden" || again.FinishedBy != "alice" || again.Revision != baked.Revision+1 {
			t.Fatalf("opened again %+v", again)
		}

		// Removing one from the middle gives its waits to those that waited for it.
		b.do(TaskRemove, "rest", TaskChange{}, nil)
		b.want("mix ready", "bake waiting: mix", "cool waiting: bake")
		b.do(TaskRemove, "bake", TaskChange{}, nil)
		b.want("mix ready", "cool waiting: mix")
		b.do(TaskComplete, "mix", TaskChange{}, nil)
		b.want("mix done", "cool ready")
	})
}

func TestPostgresTicketTaskRefusals(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Limits")
		text, long := "one", strings.Repeat("花", 500)
		add := TaskChange{Do: TaskAdd, Text: &text, Key: "first"}
		b.try("dana", add, ErrNotFound)
		first := b.try("alice", add, nil)
		if again := b.try("alice", add, nil); !again.Replayed || again.TaskID != first.TaskID || len(again.Tasks) != 1 {
			t.Fatalf("a retry made %+v", again)
		}
		b.try("bob", add, nil) // A key belongs to one person.
		b.try("alice", TaskChange{Do: TaskAdd, Text: &long, Key: "first"}, ErrIdempotencyConflict)
		b.try("dana", add, ErrNotFound)

		stale := TaskChange{Do: TaskEdit, ID: first.TaskID, Revision: 1, Text: &long}
		b.try("bob", stale, nil)
		if list := b.try("alice", stale, ErrTaskConflict); len(list.Tasks) != 2 || list.Tasks[0].Text != long || list.Tasks[0].Revision != 2 {
			t.Fatalf("a conflict answers %+v", list)
		}
		for _, do := range []string{TaskRemove, TaskComplete, TaskSkip, TaskReopen} {
			b.try("alice", TaskChange{Do: do, ID: first.TaskID, Revision: 1}, ErrTaskConflict)
		}

		for _, bad := range []string{"", "  ", "two\nlines", long + "花", "x\xff"} {
			b.try("alice", TaskChange{Do: TaskAdd, Text: &bad}, ErrInvalidInput)
			b.try("alice", TaskChange{Do: TaskEdit, ID: first.TaskID, Revision: 2, Text: &bad}, ErrInvalidInput)
		}
		for _, bad := range []string{strings.Repeat("花", 2001), "x\x00", "x\xff"} {
			b.try("alice", TaskChange{Do: TaskComplete, ID: first.TaskID, Revision: 2, Result: &bad}, ErrInvalidInput)
		}
		many := make([]string, MaxTasks+1)
		for _, bad := range []TaskChange{
			{Do: TaskAdd}, {Do: "sing", ID: first.TaskID, Revision: 2}, {Do: TaskAdd, Text: &text, ID: first.TaskID}, {Do: TaskAdd, Text: &text, Revision: 1},
			{Do: TaskAdd, Text: &text, Key: "schedule:x"}, {Do: TaskAdd, Text: &text, Above: "a", Below: "b"}, {Do: TaskAdd, Text: &text, WaitsFor: &many},
			{Do: TaskEdit, ID: first.TaskID, Revision: 2}, {Do: TaskEdit, ID: first.TaskID, Text: &text}, {Do: TaskSkip, ID: first.TaskID, Revision: 2, Text: &text},
			{Do: TaskSkip, ID: first.TaskID, Revision: 2, Result: &text}, {Do: TaskEdit, ID: first.TaskID, Revision: 2, Above: first.TaskID},
		} {
			b.try("alice", bad, ErrInvalidInput)
		}
		for len(b.list()) < MaxTasks {
			b.add("more", nil)
		}
		b.try("alice", TaskChange{Do: TaskAdd, Text: &text}, ErrTooManyTasks)
		full := strings.Repeat("花", 2000)
		b.try("alice", TaskChange{Do: TaskComplete, ID: first.TaskID, Revision: 2, Result: &full}, nil)
		if len(b.list()) != MaxTasks || b.list()[0].Result != full {
			t.Fatal("the full list changed")
		}
	})
}

// Dana may not change the ticket. She finishes the task that is hers, and takes that back.
func TestPostgresTicketTaskOfThePerson(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Own")
		b.add("sand", &[]string{})
		b.add("paint", nil)
		b.add("tea", &[]string{})
		dana, nobody, result := "dana", "", "Smooth"
		for _, text := range []string{"sand", "paint"} {
			b.do(TaskEdit, text, TaskChange{Person: &dana}, nil)
		}
		own := func(do, text string, change TaskChange, want error) TaskList {
			t.Helper()
			task := b.task(text)
			change.Do, change.ID, change.Own = do, task.ID, true
			if change.Revision == 0 {
				change.Revision = task.Revision
			}
			return b.try("dana", change, want)
		}
		text := "no"
		own(TaskSkip, "sand", TaskChange{}, ErrNotFound)
		own(TaskRemove, "sand", TaskChange{}, ErrNotFound)
		own(TaskEdit, "sand", TaskChange{Text: &text}, ErrNotFound)
		own(TaskComplete, "tea", TaskChange{}, ErrNotFound)
		own(TaskComplete, "sand", TaskChange{Agent: "connected-1:Claude"}, ErrNotFound)
		b.try("dana", TaskChange{Do: TaskAdd, Text: &text, Own: true}, ErrNotFound)
		b.try("dana", TaskChange{Do: TaskComplete, ID: b.task("sand").ID, Revision: 2}, ErrNotFound)
		own(TaskComplete, "paint", TaskChange{}, ErrTaskWaiting)
		own(TaskComplete, "sand", TaskChange{Revision: 1}, ErrTaskConflict)

		finish := TaskChange{Revision: 2, Result: &result, Key: "finish"}
		own(TaskComplete, "sand", finish, nil)
		if again := own(TaskComplete, "sand", finish, nil); !again.Replayed {
			t.Fatal("a retry was not seen")
		}
		if got := b.task("sand"); got.State != TaskDone || got.Result != result || got.FinishedBy != dana || got.FinishedByKind != ChangerPerson {
			t.Fatalf("%+v", got)
		}
		b.want("sand done", "paint ready", "tea ready")
		own(TaskReopen, "sand", TaskChange{}, nil)
		own(TaskReopen, "sand", TaskChange{}, ErrTaskNotFinished)
		b.want("sand ready", "paint waiting: sand", "tea ready")

		// What somebody else decided about her task stays with those who hold the ticket.
		for _, do := range []string{TaskComplete, TaskSkip} {
			b.do(do, "sand", TaskChange{}, nil)
			own(TaskReopen, "sand", TaskChange{}, ErrTaskNotYours)
			b.do(TaskReopen, "sand", TaskChange{}, nil)
		}
		// Once it is no longer hers, a retry shows her nothing either.
		b.do(TaskEdit, "sand", TaskChange{Person: &nobody}, nil)
		if list := own(TaskComplete, "sand", finish, ErrNotFound); len(list.Tasks) != 0 {
			t.Fatalf("%+v", list)
		}
	})
}

func TestPostgresTicketTasksAtOnce(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Race")
		b.add("one", &[]string{})
		b.add("two", &[]string{})
		one, two := b.task("one"), b.task("two")
		run := func(actor, key string, change TaskChange) func() error {
			change.Key = key
			return func() error {
				_, err := store.ChangeTicketTaskAs(b.id, actor, false, change)
				return err
			}
		}
		oneOf := func(what string, x, y, want error) {
			t.Helper()
			if (x == nil) == (y == nil) || !errors.Is(errors.Join(x, y), want) {
				t.Fatalf("%s: %v and %v, want one %v", what, x, y, want)
			}
		}
		alice, bob := "by alice", "by bob"
		x, y := raceBlockers(run("alice", "edit", TaskChange{Do: TaskEdit, ID: one.ID, Revision: 1, Text: &alice}), run("bob", "edit", TaskChange{Do: TaskEdit, ID: one.ID, Revision: 1, Text: &bob}))
		oneOf("edit", x, y, ErrTaskConflict)
		// Neither knows of the other's wait, so only the list inside the transaction shows the circle.
		x, y = raceBlockers(run("alice", "wait", TaskChange{Do: TaskEdit, ID: one.ID, Revision: 2, WaitsFor: &[]string{two.ID}}), run("bob", "wait", TaskChange{Do: TaskEdit, ID: two.ID, Revision: 1, WaitsFor: &[]string{one.ID}}))
		oneOf("circle", x, y, ErrTaskCycle)
		same := TaskChange{Do: TaskAdd, Text: &alice}
		if x, y = raceBlockers(run("alice", "add", same), run("alice", "add", same)); x != nil || y != nil || len(b.list()) != 3 {
			t.Fatalf("the same request twice: %v, %v, %d tasks", x, y, len(b.list()))
		}
		// A new task and finishing the ticket: whichever comes second is refused.
		done := newTaskBook(t, store, "Finish")
		x, y = raceBlockers(func() error { _, err := store.CompleteThreadAs(done.id, "alice", false); return err },
			func() error {
				_, err := store.ChangeTicketTaskAs(done.id, "bob", false, TaskChange{Do: TaskAdd, Text: &bob, Key: "late"})
				return err
			})
		if (x == nil) == (y == nil) || x != nil && !errors.Is(x, ErrTasksOpen) || y != nil && !errors.Is(y, ErrThreadClosed) {
			t.Fatalf("finish %v, add %v", x, y)
		}
	})
}

// The person of a task may lose the project between a request and its retry. The retry still gets its answer.
func TestPostgresTaskRetryWithALostPerson(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Retry")
		text, dana := "sand", "dana"
		add := TaskChange{Do: TaskAdd, Text: &text, Person: &dana, Key: "add"}
		first := b.try("alice", add, nil)
		add.BadPerson = true
		if again := b.try("alice", add, nil); !again.Replayed || again.TaskID != first.TaskID {
			t.Fatalf("%+v", again)
		}
		b.try("bob", add, ErrTaskPerson)
		add.Key = "another"
		b.try("alice", add, ErrTaskPerson)
		b.do(TaskEdit, "sand", TaskChange{Person: &dana, BadPerson: true}, ErrTaskPerson)
		b.want("sand ready")
	})
}

// An open task keeps what the last person wrote. The next one to finish or skip it never signs those words.
func TestPostgresTaskResultBelongsToItsFinisher(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Results")
		b.add("sand", nil)
		words, dana, bob := "Dana's words", "dana", "bob"
		for _, do := range []string{TaskComplete, TaskSkip} {
			b.do(TaskEdit, "sand", TaskChange{Person: &dana}, nil)
			b.try("dana", TaskChange{Do: TaskComplete, ID: b.task("sand").ID, Revision: b.task("sand").Revision, Result: &words, Own: true}, nil)
			b.do(TaskReopen, "sand", TaskChange{}, nil)
			b.do(TaskEdit, "sand", TaskChange{Person: &bob}, nil)
			if got := b.task("sand"); got.Result != words || got.FinishedBy != "dana" {
				t.Fatalf("the open task lost its last result: %+v", got)
			}
			b.try("bob", TaskChange{Do: do, ID: b.task("sand").ID, Revision: b.task("sand").Revision}, nil)
			if got := b.task("sand"); got.Result != "" || got.FinishedBy != "bob" {
				t.Fatalf("after %s: %+v", do, got)
			}
			b.do(TaskReopen, "sand", TaskChange{}, nil)
		}
	})
}

// Everybody moves tasks in the list as they last saw it. The last move wins, and no task is lost or doubled.
// wantWaits compares every stored wait, also on finished tasks, with lines such as "paint: sand prime".
func (b *taskBook) wantWaits(lines ...string) {
	b.t.Helper()
	tasks := b.list()
	var got []string
	for _, task := range tasks {
		line := task.Text + ":"
		for _, id := range task.WaitsFor {
			line += " " + tasks[taskIndex(tasks, id)].Text
		}
		got = append(got, line)
	}
	if !slices.Equal(got, lines) {
		b.t.Fatalf("waits are\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(lines, "\n  "))
	}
}

// Keep the cases the same as those of moveTask in frontend/unit/ticket-tasks.test.ts.
func TestPostgresTaskMoveWaits(t *testing.T) {
	type task struct {
		text  string
		waits []string
	}
	auto := []task{{"a", nil}, {"b", []string{"a"}}, {"c", []string{"a", "b"}}}
	for _, test := range []struct {
		name               string
		tasks              []task
		done               string
		move, above, below string
		want               []string
	}{
		{name: "last to the top", tasks: auto, move: "c", above: "a", want: []string{"c:", "a: c", "b: c a"}},
		{name: "first to the bottom", tasks: auto, move: "a", below: "c", want: []string{"b:", "c: b", "a: b c"}},
		{name: "a chosen No wait stays", tasks: []task{{"a", nil}, {"b", nil}, {"c", []string{"a", "b"}}}, move: "b", above: "a", want: []string{"b:", "a: b", "c: b a"}},
		{name: "a chosen wait stays", tasks: []task{{"a", nil}, {"b", []string{"a"}}, {"c", []string{"a"}}}, move: "c", above: "a", want: []string{"c: a", "a:", "b: c a"}},
		{name: "a circle through another task", tasks: []task{{"a", nil}, {"b", []string{"a"}}, {"c", []string{"a", "b"}}, {"d", []string{"b"}}}, move: "d", above: "a", want: []string{"d: b", "a:", "b: a", "c: d a b"}},
		{name: "a finished task counts as above", tasks: auto, done: "a", move: "c", above: "b", want: []string{"a:", "c: a", "b: a c"}},
		{name: "a finished task keeps its waits", tasks: auto, done: "a", move: "b", above: "a", want: []string{"b:", "a:", "c: b a"}},
	} {
		eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
			t.Run(test.name, func(t *testing.T) {
				b := newTaskBook(t, store, test.name)
				for _, task := range test.tasks {
					b.add(task.text, b.ids(task.waits...))
				}
				if test.done != "" {
					b.do(TaskComplete, test.done, TaskChange{}, nil)
				}
				change := TaskChange{}
				if test.above != "" {
					change.Above = b.task(test.above).ID
				} else {
					change.Below = b.task(test.below).ID
				}
				b.do(TaskEdit, test.move, change, nil)
				b.wantWaits(test.want...)
				if test.done == "" && b.task(test.move).Revision != 1 {
					t.Fatal("a move changed the revision")
				}
			})
		})
	}
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Move with a choice")
		for _, text := range []string{"a", "b", "c"} {
			b.add(text, nil)
		}
		b.do(TaskEdit, "c", TaskChange{Above: b.task("b").ID, WaitsFor: b.ids()}, nil)
		b.wantWaits("a:", "c:", "b: a c")
	})
}

func TestPostgresTaskMovesAtOnce(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "Order")
		for _, text := range []string{"a", "b", "c", "d"} {
			b.add(text, &[]string{})
		}
		id := map[string]string{}
		for _, task := range b.list() {
			id[task.Text] = task.ID
		}
		order := func() string {
			t.Helper()
			var texts string
			for i, task := range b.list() {
				texts += task.Text
				if task.position != i+1 {
					t.Fatalf("task %q has place %d, want %d", task.Text, task.position, i+1)
				}
			}
			return texts
		}
		// Nobody reads the list again in between, also not for the same task.
		b.try("alice", TaskChange{Do: TaskEdit, ID: id["a"], Revision: 1, Below: id["c"]}, nil)
		b.try("bob", TaskChange{Do: TaskEdit, ID: id["c"], Revision: 1, Below: id["a"]}, nil)
		if got := order(); got != "bacd" {
			t.Fatal(got)
		}
		b.try("bob", TaskChange{Do: TaskEdit, ID: id["a"], Revision: 1, Above: id["b"]}, nil)
		if got := order(); got != "abcd" {
			t.Fatal(got)
		}

		moves := []TaskChange{
			{ID: id["a"], Below: id["d"]}, {ID: id["d"], Above: id["a"]}, {ID: id["b"], Below: id["c"]}, {ID: id["c"], Below: id["b"]},
			{ID: id["a"], Above: id["c"]}, {ID: id["d"], Below: id["b"]}, {ID: id["c"], Above: id["a"]}, {ID: id["b"], Above: id["d"]},
		}
		var wg sync.WaitGroup
		errs := make([]error, len(moves))
		start := make(chan struct{})
		for i, move := range moves {
			move.Do, move.Revision, move.Key = TaskEdit, 1, fmt.Sprintf("move-%d", i)
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = store.ChangeTicketTaskAs(b.id, []string{"alice", "bob"}[i%2], false, move)
			}()
		}
		close(start)
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		after := order()
		letters := strings.Split(after, "")
		if slices.Sort(letters); strings.Join(letters, "") != "abcd" {
			t.Fatalf("tasks after the moves: %s", after)
		}
		// The places themselves, as reading the list numbers them anew.
		var db *sql.DB
		switch s := store.(type) {
		case *SQLiteStore:
			db = s.db
		case *PostgresStore:
			db = s.db
		default:
			return
		}
		var places, first, last int
		if err := db.QueryRow(`SELECT COUNT(DISTINCT position),MIN(position),MAX(position) FROM factory_ticket_tasks WHERE thread_id=$1`, b.id).Scan(&places, &first, &last); err != nil || places != 4 || first != 1 || last != 4 {
			t.Fatalf("%d places from %d to %d, %v", places, first, last, err)
		}
	})
}

func TestPostgresOpenTaskKeepsTicketOpen(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		b := newTaskBook(t, store, "By hand")
		b.add("sand", nil)
		b.add("paint", nil)
		finish := func(actor string, want error) {
			t.Helper()
			if _, err := store.CompleteThreadAs(b.id, actor, false); !errors.Is(err, want) {
				t.Fatalf("finish by %s: %v, want %v", actor, err, want)
			}
		}
		finish("alice", ErrTasksOpen)
		finish("dana", ErrNotFound)
		b.do(TaskSkip, "sand", TaskChange{}, nil)
		finish("alice", ErrTasksOpen)
		b.do(TaskComplete, "paint", TaskChange{}, nil)
		if done, err := store.CompleteThreadAs(b.id, "alice", false); err != nil || done.Thread.CompletedAt == nil {
			t.Fatal(err)
		}
		b.do(TaskReopen, "paint", TaskChange{}, ErrThreadClosed)
		text := "late"
		b.try("alice", TaskChange{Do: TaskAdd, Text: &text}, ErrThreadClosed)
		if again, err := store.CompleteThreadAs(b.id, "alice", false); err != nil || again.Thread.CompletedAt == nil {
			t.Fatalf("finishing twice: %v", err)
		}
	})
}

func TestPostgresMergeWaitsForTasks(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		store := threads.(requestStatusStore)
		thread, _, err := store.AdmitThreadAs("merge", "alice", Request{Repository: "widget", Task: "merge"})
		if err != nil {
			t.Fatal(err)
		}
		b := &taskBook{t: t, store: threads, id: thread.Thread.ID}
		b.add("write to the customer", nil)
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.RecordProviderOutcomeForAttempt(claim.Attempt, testDelivery(claim.Attempt.JobID)); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		pending := func(want int) {
			t.Helper()
			page, err := threads.(ReviewStore).ListPendingReviews(t.Context(), 0, 0)
			if err != nil || len(page.Threads) != want {
				t.Fatalf("pending reviews %+v, %v, want %d", page.Threads, err, want)
			}
		}
		run := thread.Jobs[0].ID
		pending(0)
		if _, err := store.CompleteMergedThread(b.id, run); !errors.Is(err, ErrNotFound) {
			t.Fatalf("merge with an open task: %v", err)
		}
		if _, err := store.CompleteApprovedThreadAs(b.id, "alice", false, run, ApprovedReview{JobID: run, Number: 21, Record: ReviewRecord{State: "merged", Head: "abc1234", By: "fern"}}); !errors.Is(err, ErrTasksOpen) {
			t.Fatalf("approval with an open task: %v", err)
		}
		if saved, err := threads.(ReviewStore).SavedReview(t.Context(), run, 21); err != nil || saved.State != "" {
			t.Fatalf("the refused approval saved a review: %+v, %v", saved, err)
		}
		if _, err := store.FinishKeptThreadAs(b.id, "alice", false, run, run); !errors.Is(err, ErrTasksOpen) {
			t.Fatalf("keeping the run with an open task: %v", err)
		}
		b.do(TaskComplete, "write to the customer", TaskChange{}, nil)
		pending(1)
		if done, err := store.CompleteMergedThread(b.id, run); err != nil || done.Thread.CompletedAt == nil {
			t.Fatalf("merge after the last task: %v", err)
		}
	})
}

// A build and check keeps its own steps, so neither can begin on a ticket that has the other.
func TestPostgresTasksAndBuildCheckExcludeEachOther(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		thread, _, err := threads.AdmitThreadAs("pair", "alice", ticketRequest("widget", "Build", "builder"))
		if err != nil {
			t.Fatal(err)
		}
		var db *sql.DB
		switch s := threads.(type) {
		case *LocalManager:
			s.mu.Lock()
			s.threads[thread.Thread.ID].paired = true
			s.mu.Unlock()
		case *SQLiteStore:
			db = s.db
		case *PostgresStore:
			db = s.db
			plain := newTaskBook(t, threads, "plain")
			plain.add("by hand", nil)
			if _, err := s.StartTicketSteps(plain.id, "pair-key", "alice", false, "builder", "tester"); !errors.Is(err, ErrTasksAndCheck) {
				t.Fatalf("build and check on a ticket with tasks: %v", err)
			}
		}
		if db != nil {
			if _, err := db.Exec(`INSERT INTO factory_ticket_steps(job_id,kind,builder,checker,round) VALUES($1,'build','builder','tester',1)`, thread.Jobs[0].ID); err != nil {
				t.Fatal(err)
			}
		}
		b := &taskBook{t: t, store: threads, id: thread.Thread.ID}
		text := "by hand"
		b.try("alice", TaskChange{Do: TaskAdd, Text: &text}, ErrTasksAndCheck)
		b.want()
	})
}

// An existing database gets empty tables, and its tickets stay as they were.
func TestPostgresTicketTasksMigration(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		b := newTaskBook(t, threads, "existing")
		var db *sql.DB
		var migrate func(context.Context) error
		ledger := "factory_schema_migrations"
		switch s := threads.(type) {
		case *SQLiteStore:
			db, migrate = s.db, s.migrate
		case *PostgresStore:
			db, migrate, ledger = s.db, s.migrate, "factory_rest_schema_migrations"
		default:
			t.Skip("memory has no migration")
		}
		for _, stmt := range rewindTicketSteps(ledger == "factory_rest_schema_migrations") {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(stmt, "ticket_tasks.sql") {
				break // The older migrations stay.
			}
		}
		if err := migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		b.want()
		b.add("first", nil)
		if _, err := db.Exec(`DELETE FROM factory_threads WHERE id=$1`, b.id); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := db.QueryRow(`SELECT (SELECT count(*) FROM factory_ticket_tasks)+(SELECT count(*) FROM factory_ticket_task_idempotency)`).Scan(&left); err != nil || left != 0 {
			t.Fatalf("%d rows left of a deleted ticket, %v", left, err)
		}
	})
}

func TestPostgresInitialTicketTasks(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		ticket := Ticket{Repository: "widget", Task: "Travel", Tasks: []InitialTask{{Text: "Choose", WaitsFor: []int{2}}, {Text: "Look"}}}
		if _, _, err := s.CreateTicketAs("plan", "alice", ticket); !errors.Is(err, ErrTaskCycle) {
			t.Fatal(err)
		}
		ticket.Tasks[1].WaitsFor = []int{}
		var id string
		for _, retry := range []bool{false, true} {
			got, replayed, err := s.CreateTicketAs("plan", "alice", ticket)
			if err != nil || replayed != retry || retry && got.Thread.ID != id {
				t.Fatalf("replay %v: %v %v", retry, replayed, err)
			}
			id = got.Thread.ID
		}
		tasks, err := s.TicketTasks(t.Context(), id)
		if err != nil || len(tasks) != 2 || !slices.Equal(tasks[0].WaitsFor, []string{tasks[1].ID}) || len(tasks[1].WaitsFor) != 0 {
			t.Fatalf("%+v %v", tasks, err)
		}
		ticket.Tasks[1].Text = "Changed"
		if _, _, err := s.CreateTicketAs("plan", "alice", ticket); !errors.Is(err, ErrIdempotencyConflict) {
			t.Fatal(err)
		}
	})
}
