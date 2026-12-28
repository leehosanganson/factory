package restjobs

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpenProjectListsMemory(t *testing.T) {
	store, err := NewManager(Config{QueueCapacity: 32, MaxConcurrentJobs: 1, MaxRecords: 32})
	if err != nil {
		t.Fatal(err)
	}
	runOpenProjectLists(t, store)
}

func TestOpenProjectListsSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "lists.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	runOpenProjectLists(t, store)
}

func TestPostgresOpenProjectLists(t *testing.T) {
	runOpenProjectLists(t, postgresTicketStore(t))
}

// A list leaves out closed projects before it cuts a page, so a page is full while more follows. A ticket or run
// also stays out while any run of the same ticket names a closed project.
func runOpenProjectLists(t *testing.T, store interface {
	ThreadStore
	ThreadChangeStore
	ListForPrincipal(ctx context.Context, principalID string, open OpenProjects, afterSequence, snapshotSequence uint64, limit int) (JobPage, error)
}) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var wantThreads, wantJobs []string
	run := func(key, repository string) ThreadSnapshot {
		t.Helper()
		thread, _, err := store.AdmitThreadAs(key, "alice", Request{Repository: repository, Task: key})
		check(err)
		return thread
	}
	ticket := func(key, repository string) string {
		t.Helper()
		thread, _, err := store.CreateTicketAs(key, "alice", Ticket{Repository: repository, Task: key})
		check(err)
		return thread.Thread.ID
	}
	for _, key := range []string{"one", "two", "three"} {
		open := run(key, "widget")
		wantThreads, wantJobs = append(wantThreads, open.Thread.ID), append(wantJobs, open.Jobs[0].ID)
		run(key+"-secret", "secret")
		ticket(key+"-secret-ticket", "secret")
	}
	wantThreads = append(wantThreads, ticket("ticket", "widget"))
	mixed := run("mixed", "widget")
	_, followUp, _, err := store.AdmitThreadJobAs(mixed.Thread.ID, "follow", "alice", Request{Repository: "secret", Task: "follow"})
	check(err)
	slices.Reverse(wantThreads)

	access := ProjectAccessState{Projects: map[string]ProjectAccess{
		"widget": {}, "secret": {Limited: true, Members: []string{"bob"}},
	}}
	open := access.OpenTo("alice")
	type threadLister func(before, snapshot uint64, limit int) (ThreadPage, error)
	for name, list := range map[string]threadLister{
		"held": func(before, snapshot uint64, limit int) (ThreadPage, error) {
			return store.ListThreadsForPrincipal(ctx, "alice", open, before, snapshot, limit)
		},
		"projects": func(before, snapshot uint64, limit int) (ThreadPage, error) {
			return store.ListThreadsForRepositories(ctx, []string{"widget", "secret"}, open, before, snapshot, limit)
		},
	} {
		var got []string
		var before, snapshot uint64
		for more := true; more; {
			page, err := list(before, snapshot, 2)
			check(err)
			if len(page.Threads) != 2 {
				t.Errorf("%s: a page holds %d rows, want 2", name, len(page.Threads))
			}
			for _, thread := range page.Threads {
				got = append(got, thread.ID)
			}
			before, snapshot, more = page.NextSequence, page.SnapshotSequence, page.HasMore
		}
		if !slices.Equal(got, wantThreads) {
			t.Errorf("%s threads = %v, want %v", name, got, wantThreads)
		}
	}
	first, err := store.ListForPrincipal(ctx, "alice", open, 0, 0, 2)
	check(err)
	second, err := store.ListForPrincipal(ctx, "alice", open, first.NextSequence, first.SnapshotSequence, 2)
	check(err)
	var gotJobs []string
	for _, job := range append(first.Jobs, second.Jobs...) {
		gotJobs = append(gotJobs, job.ID)
	}
	if !slices.Equal(gotJobs, wantJobs) || len(first.Jobs) != 2 || !first.HasMore || second.HasMore || second.NextSequence != 0 {
		t.Errorf("jobs = %v in pages %+v and %+v, want %v", gotJobs, first, second, wantJobs)
	}

	// The zero value shows nothing, and a member's lists show everything.
	if page, err := store.ListThreadsForPrincipal(ctx, "alice", OpenProjects{}, 0, 0, 10); err != nil || len(page.Threads) != 0 {
		t.Errorf("no open project lists %d threads, %v", len(page.Threads), err)
	}
	if page, err := store.ListForPrincipal(ctx, "alice", OpenProjects{}, 0, 0, 10); err != nil || len(page.Jobs) != 0 {
		t.Errorf("no open project lists %d jobs, %v", len(page.Jobs), err)
	}
	if page, err := store.ListThreadsForPrincipal(ctx, "alice", access.OpenTo("bob"), 0, 0, 50); err != nil || len(page.Threads) != 11 {
		t.Errorf("a member lists %d threads, %v, want 11", len(page.Threads), err)
	}

	readers, err := store.ThreadReaders(ctx, []string{mixed.Thread.ID})
	check(err)
	if got := readers[mixed.Thread.ID].JobRepositories; !slices.Equal(got, []string{"widget", "secret"}) {
		t.Errorf("projects of the runs = %v", got)
	}
	for job, want := range map[string]string{followUp.ID: mixed.Thread.ID, "missing": ""} {
		if got, err := store.JobThreadID(ctx, job); err != nil || got != want {
			t.Errorf("thread of job %q = %q %v, want %q", job, got, err, want)
		}
	}
}

func TestOpenScheduleRunsSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "schedule-runs.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	runOpenScheduleRuns(t, store)
}

func TestPostgresOpenScheduleRuns(t *testing.T) {
	runOpenScheduleRuns(t, postgresTicketStore(t))
}

// The runs a schedule had in a closed project leave its list before a page is cut. So does a ticket it created that has
// a run there.
func runOpenScheduleRuns(t *testing.T, store interface {
	ScheduleStore
	ThreadStore
}) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	input := func(repository string) *ScheduleInput {
		return &ScheduleInput{Cron: "0 0 1 1 *", Repository: repository, Task: "Paint", Assignee: &ScheduleAssignee{Kind: "person", Owner: "carol"}}
	}
	schedule, _, err := store.CreateSchedule("alice", "schedule", *input("widget"))
	check(err)
	var want []ScheduleRun
	run := func(repository, agent string) ScheduleRun {
		t.Helper()
		change := input(repository)
		if agent != "" {
			change.Assignee = &ScheduleAssignee{Kind: "agent", Agent: agent}
		}
		schedule, err = store.MutateScheduleAs(schedule.ID, "alice", false, schedule.Revision, ScheduleEdit, change)
		check(err)
		run, err := store.RunScheduleNow(schedule.ID, "alice", false)
		check(err)
		return run
	}
	for _, agent := range []string{"", "codex", ""} {
		want = append(want, run("widget", agent))
		run("secret", agent)
		run("secret", "")
	}
	mixed := run("widget", "")
	_, err = store.AssignThreadAgentAs(mixed.ThreadID, "start", "alice", false, "codex", true)
	check(err)
	_, _, _, err = store.AdmitThreadJobAs(mixed.ThreadID, "follow", "alice", Request{Repository: "secret", Task: "follow"})
	check(err)
	slices.Reverse(want)

	access := ProjectAccessState{Projects: map[string]ProjectAccess{"widget": {}, "secret": {Limited: true, Members: []string{"bob"}}}}
	first, err := store.ListScheduleRuns(schedule.ID, "alice", false, access.OpenTo("alice"), 0, 2)
	check(err)
	second, err := store.ListScheduleRuns(schedule.ID, "alice", false, access.OpenTo("alice"), first.NextBefore, 2)
	check(err)
	name := func(run ScheduleRun) string { return run.ThreadID + run.JobID }
	var got, wanted []string
	for _, run := range append(first.Runs, second.Runs...) {
		got = append(got, name(run))
	}
	for _, run := range want {
		wanted = append(wanted, name(run))
	}
	if !slices.Equal(got, wanted) || len(first.Runs) != 2 || !first.HasMore || second.HasMore {
		t.Errorf("runs = %v in pages %+v and %+v, want %v", got, first, second, wanted)
	}
	for open, count := range map[string]int{"nobody's": 0, "a member's": 10, "all": 10} {
		projects := map[string]OpenProjects{"a member's": access.OpenTo("bob"), "all": {All: true}}[open]
		if page, err := store.ListScheduleRuns(schedule.ID, "alice", false, projects, 0, 50); err != nil || len(page.Runs) != count {
			t.Errorf("%s projects list %d runs, %v, want %d", open, len(page.Runs), err, count)
		}
	}
}
