package restjobs

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// changeWatch runs one watch and returns what it reports.
type changeWatch struct {
	t       *testing.T
	reports chan []string
}

func watchChanges(t *testing.T, store ThreadChangeStore) *changeWatch {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan error, 1)
	watch := &changeWatch{t: t, reports: make(chan []string, 256)}
	go func() {
		done <- store.WatchThreadChanges(ctx, func() { close(ready) }, func(ids []string) error {
			watch.reports <- ids
			return nil
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("watch ended with %v, want canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("watch did not end")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("watch did not start: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not start")
	}
	return watch
}

// expect waits until id is reported. It returns every ID reported on the way.
func (w *changeWatch) expect(step, id string) []string {
	w.t.Helper()
	var seen []string
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ids := <-w.reports:
			seen = append(seen, ids...)
			if slices.Contains(ids, id) {
				return seen
			}
		case <-deadline:
			w.t.Fatalf("%s was not reported; saw %v, want %s", step, seen, id)
		}
	}
}

// quiet drops the rest of the reports of the last step.
func (w *changeWatch) quiet(wait time.Duration) []string {
	var seen []string
	for {
		select {
		case ids := <-w.reports:
			seen = append(seen, ids...)
		case <-time.After(wait):
			return seen
		}
	}
}

// runThreadChanges makes each kind of change through writer and expects watched to report it. For a durable
// store they are two stores on one database, as two processes would be.
func runThreadChanges(t *testing.T, watched, writer ThreadStore, settle time.Duration) {
	t.Helper()
	before := boardTicket(t, writer, "before-watch")
	other := boardTicket(t, writer, "other")
	watch := watchChanges(t, watched.(ThreadChangeStore))
	if seen := watch.quiet(settle); len(seen) != 0 {
		t.Fatalf("a new watch reported %v from before it was ready", seen)
	}
	var jobID string
	var criterion Criterion
	var attempt AttemptHandle
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	created := boardTicket(t, writer, "created")
	watch.expect("a new ticket", created)
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"backlog", func() error {
			yes := true
			_, err := writer.MoveThreadAs(before, "alice", false, "", "", &yes)
			return err
		}},
		{"priority", func() error { _, err := writer.SetThreadPriorityAs(before, "alice", false, "high"); return err }},
		{"labels", func() error {
			_, err := writer.SetThreadLabelsAs(before, "alice", false, []string{"Design"})
			return err
		}},
		{"position", func() error { _, err := writer.MoveThreadAs(before, "alice", false, "", created, nil); return err }},
		{"due date", func() error {
			_, err := writer.AssignThreadDatesAs(before, "alice", false, "2027-01-02", nil)
			return err
		}},
		{"start date", func() error {
			start := "2027-01-01"
			_, err := writer.AssignThreadDatesAs(before, "alice", false, "2027-01-02", &start)
			return err
		}},
		{"owner", func() error { _, err := writer.AssignThreadOwnerAs(before, "alice", false, "bob"); return err }},
		{"start work", func() error { _, err := writer.SetThreadWorkingAs(before, "bob", false, true); return err }},
		{"stop work", func() error { _, err := writer.SetThreadWorkingAs(before, "bob", false, false); return err }},
		{"comment", func() error {
			_, err := writer.(EntryStore).AddComment(t.Context(), Comment{ThreadID: before, Author: "alice", Key: "c1", Body: "hello"})
			return err
		}},
		{"goal", func() error {
			goals := writer.(GoalStore)
			goal, err := goals.CreateGoal("alice", GoalInput{Name: "Ship", Repository: "widget"})
			if err != nil {
				return err
			}
			return goals.SetThreadGoal("alice", before, goal.ID, "widget", false)
		}},
		{"criterion", func() error {
			text := "Ready"
			var err error
			criterion, err = writer.ChangeCriterionAs(before, "alice", false, CriterionChange{Text: &text})
			return err
		}},
		{"checked", func() error {
			yes := true
			_, err := writer.ChangeCriterionAs(before, "alice", false, CriterionChange{ID: criterion.ID, Revision: 1, Checked: &yes})
			return err
		}},
		{"deleted criterion", func() error {
			_, err := writer.ChangeCriterionAs(before, "alice", false, CriterionChange{ID: criterion.ID, Delete: true})
			return err
		}},
		{"asset", func() error {
			_, err := writer.AddThreadAssetAs(before, "alice", false, ThreadAsset{Number: 7, AddedByKind: "person"})
			return err
		}},
		{"asset of a run", func() error {
			return writer.LinkThreadAsset(t.Context(), before, ThreadAsset{Number: 8, Origin: ThreadAssetRun, AddedBy: "pi", AddedByKind: "agent"})
		}},
		{"asset taken off", func() error { return writer.RemoveThreadAssetAs(before, "alice", false, 7) }},
		{"new run", func() error {
			_, job, _, err := writer.AdmitThreadJobAs(before, "run-1", "alice", Request{Repository: "widget", Task: "work"})
			jobID = job.ID
			return err
		}},
		{"started run", func() error {
			claimed, err := writer.(Store).ClaimNextAttempt()
			attempt = claimed.Attempt
			if err == nil && claimed.Job.ID != jobID {
				t.Fatalf("claimed %s, want %s", claimed.Job.ID, jobID)
			}
			return err
		}},
		{"agent step", func() error {
			return writer.(Store).RecordStepForAttempt(attempt, Step{Code: "reading", At: time.Now().UTC()})
		}},
		{"cancellation request", func() error { _, err := writer.Cancel(jobID); return err }},
		{"stop instruction", func() error {
			_, err := writer.(EntryStore).AddComment(t.Context(), Comment{ThreadID: before, Author: "alice", Key: "redirect", Body: "instead", SteerJobID: jobID, Stop: true, CanStart: true})
			return err
		}},
		{"finished run and queued follow-up", func() error { return writer.(Store).FinishAttempt(attempt, StatusCanceled) }},
		{"completion", func() error { _, err := writer.CompleteThreadAs(before, "alice", false); return err }},
	} {
		check(step.run())
		if seen := append(watch.expect(step.name, before), watch.quiet(settle)...); slices.Contains(seen, other) {
			t.Errorf("%s reported %s, which did not change", step.name, other)
		}
	}
	// Setting the same value again changes nothing.
	_, err := writer.SetThreadPriorityAs(before, "alice", false, "high")
	check(err)
	_, err = writer.AddThreadAssetAs(before, "alice", false, ThreadAsset{Number: 8, AddedByKind: "person"})
	check(err)
	check(writer.RemoveThreadAssetAs(before, "alice", false, 7))
	check(writer.LinkThreadAsset(t.Context(), before, ThreadAsset{Number: 7, Origin: ThreadAssetRun, AddedByKind: "agent"}))
	if seen := watch.quiet(settle); len(seen) != 0 {
		t.Errorf("unchanged fields reported %v", seen)
	}

	run, _, err := writer.AdmitThreadAs("run-ticket", "bob", Request{Repository: "gadget", Task: "started with a run"})
	check(err)
	watch.expect("a ticket created with a run", run.Thread.ID)
	readers, err := watched.(ThreadChangeStore).ThreadReaders(t.Context(), []string{before, run.Thread.ID, "missing"})
	check(err)
	want := map[string]ThreadReaders{
		before:        {Submitter: "alice", Owner: "bob", Repository: "widget", JobRepositories: []string{"widget", "widget"}},
		run.Thread.ID: {Submitter: "bob", Owner: "bob", Repository: "gadget", JobRepositories: []string{"gadget"}},
	}
	if !reflect.DeepEqual(readers, want) {
		t.Fatalf("readers=%+v, want %+v", readers, want)
	}
}

func TestThreadChangesMemory(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	runThreadChanges(t, manager, manager, 20*time.Millisecond)
}

func TestThreadChangesSQLiteFromAnotherProcess(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "changes.db")
	runThreadChanges(t, openBoardSQLite(t, path), openBoardSQLite(t, path), threadChangePoll+200*time.Millisecond)
}

func TestThreadChangesPostgresFromAnotherProcess(t *testing.T) {
	first, second := postgresStorePair(t)
	// The watch holds one connection; the test stores have only one by default.
	first.db.SetMaxOpenConns(3)
	runThreadChanges(t, first, second, 3*postgresListenGather)
}

// A watch whose connection is lost ends with an error, so the stream closes and clients reload the list.
func TestThreadChangesPostgresLostConnectionEndsWatch(t *testing.T) {
	first, second := postgresStorePair(t)
	first.db.SetMaxOpenConns(3)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- first.WatchThreadChanges(context.Background(), func() { close(ready) }, func([]string) error { return nil })
	}()
	<-ready
	if _, err := second.db.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname=current_database() AND query='LISTEN factory_thread_changes'`); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("watch ended without an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not notice the lost connection")
	}
}

// Stopping can break off a read. The watch then ends as stopped, not as a failed read.
func TestPostgresThreadChangesStoppedDuringARead(t *testing.T) {
	postgres, _ := postgresStorePair(t)
	stopped, stop := context.WithCancel(context.Background())
	stop()
	for name, store := range map[string]ThreadChangeStore{
		"sqlite":   openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "changes.db")),
		"postgres": postgres,
	} {
		if err := store.WatchThreadChanges(stopped, func() {}, func([]string) error { return nil }); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: watch ended with %v, want canceled", name, err)
		}
	}
}
