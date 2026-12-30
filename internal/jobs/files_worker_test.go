package restjobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

type filesWorld struct {
	t      *testing.T
	store  *PostgresStore
	keys   int
	claims map[string]AttemptClaim
}

func newFilesWorld(t *testing.T) *filesWorld {
	config := testConfig()
	config.MaxRecords, config.MaxConcurrentJobs = 64, 4
	return &filesWorld{t: t, store: postgresTicketStoreWithConfig(t, config), claims: map[string]AttemptClaim{}}
}

func (w *filesWorld) key() string {
	w.keys++
	return fmt.Sprintf("files-%d", w.keys)
}

func (w *filesWorld) ticket(project string) (thread, job string) {
	w.t.Helper()
	created, _, err := w.store.AdmitSessionThreadAs(w.key(), "alice", Request{Repository: project, Task: "first"})
	if err != nil {
		w.t.Fatal(err)
	}
	return created.Thread.ID, created.Jobs[0].ID
}

func (w *filesWorld) next(thread, project string) string {
	w.t.Helper()
	_, job, _, err := w.store.AdmitThreadJobAs(thread, w.key(), "alice", Request{Repository: project, Task: "next"})
	if err != nil {
		w.t.Fatal(err)
	}
	return job.ID
}

// take claims as a Worker that has the projects widget and other and the notebook plan. It returns "" when there is nothing.
func (w *filesWorld) take(worker, boot string, former ...string) string {
	w.t.Helper()
	claim, err := w.store.ClaimRemoteAttemptWithFolders(context.Background(), w.key(), worker, boot, []string{"widget", "other"},
		FolderEligibility{Names: []string{"plan"}, Notebooks: []string{"plan"}, FormerWorkerIDs: former}, true, nil, []HarnessSelection{{}})
	if errors.Is(err, ErrNoQueuedJobs) {
		return ""
	}
	if err != nil {
		w.t.Fatal(err)
	}
	w.claims[claim.Job.ID] = claim
	return claim.Job.ID
}

func (w *filesWorld) want(worker, job string) {
	w.t.Helper()
	if got := w.take(worker, "boot"); got != job {
		w.t.Fatalf("%s took %q, want %q", worker, got, job)
	}
}

func (w *filesWorld) finish(job string, status Status) {
	w.t.Helper()
	if err := w.store.FinishRemoteAttempt(w.claims[job].Attempt, status, VerificationEvidence{}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *filesWorld) files(job string, notebook bool, want string) {
	w.t.Helper()
	if got, err := w.store.FilesWorker(job, notebook); err != nil || got != want {
		w.t.Fatalf("the files are on %q, %v, want %q", got, err, want)
	}
}

func TestPostgresFreshRaces(t *testing.T) {
	for _, other := range []string{"confirm", "return", "stop", "close", "confirmed then closed"} {
		t.Run(other, func(t *testing.T) {
			w := newFilesWorld(t)
			s := w.store
			thread, first := w.ticket("widget")
			w.want("one", first)
			w.finish(first, StatusSucceeded)
			_, job, _, err := s.AdmitThreadJobAs(thread, w.key(), "alice", Request{Repository: "widget", Task: "next", Agent: "writer"})
			must(t, err)
			confirm := func() bool {
				ok, err := s.FreshCopy(t.Context(), thread, job.ID, "alice", "two", "writer", 2, true)
				if err != nil {
					t.Error(err)
				}
				return ok
			}
			take := func(key, worker string, revision uint64) bool {
				c, err := s.ClaimRemoteAttemptWithHarness(t.Context(), key, worker, "boot", []string{"widget"}, true, []string{"writer"}, []HarnessSelection{{Agent: "writer", SessionRevision: revision}})
				if errors.Is(err, ErrNoQueuedJobs) {
					return false
				}
				if err != nil || c.Job.ID != job.ID || c.FreshCopy != (worker == "two") {
					t.Errorf("unexpected claim by %s: %v", worker, err)
				}
				return err == nil
			}
			done := make(chan bool, 1)
			if other == "confirmed then closed" {
				done <- confirm()
			} else {
				go func() { done <- confirm() }()
			}
			var second bool
			switch other {
			case "confirm":
				second = confirm()
			case "return":
				second = take("return", "one", 3)
			case "stop":
				_, err = s.Cancel(job.ID)
			case "close", "confirmed then closed":
				_, err = s.CompleteThreadAs(thread, "alice", false)
			}
			accepted := <-done
			must(t, err)
			if other == "confirmed then closed" && !accepted {
				t.Fatal("confirmation failed")
			}
			if confirm() {
				t.Fatal("reused consent")
			}
			switch other {
			case "confirm":
				if second == accepted || take("moved", "three", 3) {
					t.Fatal("consent was duplicated or transferred")
				}
				wins := make(chan bool, 2)
				for _, key := range []string{"a", "b"} {
					go func() { wins <- take(key, "two", 2) }()
				}
				firstWon, secondWon := <-wins, <-wins
				if firstWon == secondWon {
					t.Fatal("expected exactly one claim")
				}
			case "return":
				if !second || take("duplicate", "two", 2) {
					t.Fatal("return did not win exactly once")
				}
			case "stop", "close", "confirmed then closed":
				if take("late", "two", 2) {
					t.Fatal("claimed after " + other)
				}
			}
		})
	}
}

func TestPostgresFreshCorrectionStaysOnItsNewComputer(t *testing.T) {
	for _, end := range []Status{StatusSucceeded, StatusFailed, StatusCanceled} {
		t.Run(string(end), func(t *testing.T) {
			w := newFilesWorld(t)
			thread, first := w.ticket("widget")
			w.want("one", first)
			w.finish(first, StatusSucceeded)
			_, next, _, err := w.store.AdmitThreadJobAs(thread, w.key(), "alice", Request{Repository: "widget", Task: "correction", Agent: "writer"})
			if err != nil {
				t.Fatal(err)
			}
			confirm := func() bool {
				ok, err := w.store.FreshCopy(t.Context(), thread, next.ID, "alice", "two", "writer", 2, true)
				if err != nil {
					t.Fatal(err)
				}
				return ok
			}
			if end == StatusCanceled {
				if _, err := w.store.Cancel(next.ID); err != nil || confirm() {
					t.Fatal("confirmed a stopped run", err)
				}
				w.files(w.next(thread, "widget"), false, "one")
				return
			}
			if !confirm() || confirm() {
				t.Fatal("expected exactly one confirmation")
			}
			take := func(revision uint64) (AttemptClaim, error) {
				return w.store.ClaimRemoteAttemptWithHarness(t.Context(), w.key(), "two", "new-boot", []string{"widget"}, true, []string{"writer"}, []HarnessSelection{{Agent: "writer", SessionRevision: revision}})
			}
			if _, err := take(3); !errors.Is(err, ErrNoQueuedJobs) {
				t.Fatal("another move needs confirmation", err)
			}
			claim, err := take(2)
			if err != nil || !claim.FreshCopy || claim.Job.ID != next.ID {
				t.Fatal("did not get the fresh correction", err)
			}
			// A failed run transfers the files only if the agent actually started.
			if err := w.store.FinishRemoteAttempt(claim.Attempt, end, VerificationEvidence{Run: &RunSummary{Isolation: IsolationProcess}}); err != nil {
				t.Fatal(err)
			}
			third := w.next(thread, "widget")
			w.files(third, false, "two")
			w.want("one", "")
			w.want("two", third)
		})
	}
}

func TestPostgresNextRunGoesToTheWorkerWithTheFiles(t *testing.T) {
	for _, ended := range []Status{StatusSucceeded, StatusFailed, StatusCanceled} {
		t.Run("the first run "+string(ended), func(t *testing.T) {
			w := newFilesWorld(t)
			thread, first := w.ticket("widget")
			w.files(first, false, "")
			w.want("one", first)
			if ended == StatusCanceled {
				if _, err := w.store.Cancel(first); err != nil {
					t.Fatal(err)
				}
			}
			w.finish(first, ended)
			second := w.next(thread, "widget")
			w.files(second, false, "one")
			w.want("two", "")

			// Work behind the waiting run is not held up.
			_, other := w.ticket("widget")
			w.want("two", other)
			w.want("two", "")
			// A restart gives the Worker a new boot ID and keeps its worker ID.
			if got := w.take("one", "boot-after-restart"); got != second {
				t.Fatalf("the Worker with the files took %q, want %q", got, second)
			}
			w.finish(second, StatusFailed)
			third := w.next(thread, "widget")
			w.want("two", "")
			w.want("one", third)
		})
	}
}

// A restore, the sandbox switch or a person can give a Worker a new ID while its files stay.
func TestPostgresNextRunGoesToTheWorkerThatHadTheID(t *testing.T) {
	for _, project := range []string{"widget", "plan"} {
		t.Run(project, func(t *testing.T) {
			w := newFilesWorld(t)
			thread, first := w.ticket(project)
			w.want("one", first)
			w.finish(first, StatusSucceeded)
			second := w.next(thread, project)
			if got := w.take("two", "boot", "zero", "three"); got != "" {
				t.Fatalf("a Worker with other former IDs took %q", got)
			}
			if got := w.take("new-one", "boot", "zero", "one"); got != second {
				t.Fatalf("the renamed Worker took %q, want %q", got, second)
			}
			if worker := w.claims[second].Attempt.WorkerID; worker != "new-one" {
				t.Fatalf("the run is recorded under %q", worker)
			}
			w.finish(second, StatusSucceeded)
			// The files are found under either ID, whichever run is asked.
			third := w.next(thread, project)
			w.want("two", "")
			if got := w.take("newest", "boot", "one", "new-one"); got != third {
				t.Fatalf("the Worker renamed twice took %q, want %q", got, third)
			}
		})
	}
	w := newFilesWorld(t)
	if _, err := w.store.ClaimRemoteAttemptWithFolders(t.Context(), "claim", "one", "boot", []string{"widget"}, FolderEligibility{FormerWorkerIDs: []string{""}}, true, nil, []HarnessSelection{{}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("an empty former ID = %v", err)
	}
}

// Before this rule a second Worker could take a later run. It failed there, so the files are still with the first one.
func TestPostgresAFailureElsewhereDoesNotMoveTheFiles(t *testing.T) {
	w := newFilesWorld(t)
	thread, first := w.ticket("widget")
	w.want("one", first)
	w.finish(first, StatusFailed)
	second := w.next(thread, "widget")
	w.want("one", second)
	if _, err := w.store.db.Exec(`UPDATE factory_rest_worker_ownership SET worker_id='two' WHERE job_id=$1`, second); err != nil {
		t.Fatal(err)
	}
	attempt := w.claims[second]
	attempt.Attempt.WorkerID = "two"
	w.claims[second] = attempt
	if _, err := w.store.db.Exec(`UPDATE factory_rest_remote_claims SET worker_id='two' WHERE job_id=$1`, second); err != nil {
		t.Fatal(err)
	}
	w.finish(second, StatusFailed)
	third := w.next(thread, "widget")
	w.files(third, false, "one")
	w.want("two", "")
	w.want("one", third)
}

func TestPostgresNextNotebookRunIsTiedOnlyByAResult(t *testing.T) {
	w := newFilesWorld(t)
	thread, first := w.ticket("plan")
	w.want("one", first)
	w.finish(first, StatusFailed)
	second := w.next(thread, "plan")
	w.files(second, true, "")
	w.want("two", second)
	w.finish(second, StatusSucceeded)
	third := w.next(thread, "plan")
	w.files(third, true, "two")
	w.want("one", "")
	w.want("two", third)
	w.finish(third, StatusFailed)
	fourth := w.next(thread, "plan")
	w.want("one", "")
	w.want("two", fourth)
}

func TestPostgresNextRunIsFreeWithoutFiles(t *testing.T) {
	w := newFilesWorld(t)
	t.Run("in another project", func(t *testing.T) {
		thread, first := w.ticket("widget")
		w.want("one", first)
		w.finish(first, StatusSucceeded)
		second := w.next(thread, "other")
		w.files(second, false, "")
		w.want("two", second)
		w.finish(second, StatusFailed)
	})
	t.Run("after a run no Worker took", func(t *testing.T) {
		thread, first := w.ticket("widget")
		if _, err := w.store.Cancel(first); err != nil {
			t.Fatal(err)
		}
		second := w.next(thread, "widget")
		w.files(second, false, "")
		w.want("two", second)
		w.finish(second, StatusFailed)
	})
	t.Run("in a Thread without sessions", func(t *testing.T) {
		created, _, err := w.store.AdmitThreadAs(w.key(), "alice", Request{Repository: "widget", Task: "first"})
		if err != nil {
			t.Fatal(err)
		}
		for _, worker := range []string{"factory-1", "factory-2"} {
			claim, err := w.store.ClaimNextAttemptForWorker(worker, "boot")
			if err != nil {
				t.Fatalf("%s: %v", worker, err)
			}
			if err := w.store.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			w.files(w.next(created.Thread.ID, "widget"), false, "")
		}
	})
}

// The one computer of a local store takes every run of a ticket, also after a restart.
func runNextRunOnOneComputer(t *testing.T, store ThreadStore) {
	claims := store.(interface {
		ClaimNextAttempt() (AttemptClaim, error)
		FinishAttempt(AttemptHandle, Status) error
	})
	created, _, err := store.AdmitThreadAs("one-computer", "alice", Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	want := created.Jobs[0].ID
	for i, status := range []Status{StatusSucceeded, StatusFailed, StatusSucceeded} {
		claim, err := claims.ClaimNextAttempt()
		if err != nil || claim.Job.ID != want {
			t.Fatalf("run %d = %q, %v, want %q", i+1, claim.Job.ID, err, want)
		}
		if err := claims.FinishAttempt(claim.Attempt, status); err != nil {
			t.Fatal(err)
		}
		if identity, ok := store.(interface{ SetWorkerIdentity(string, string) error }); ok {
			if err := identity.SetWorkerIdentity(fmt.Sprintf("factory-%d", i), "boot"); err != nil {
				t.Fatal(err)
			}
		}
		_, next, _, err := store.AdmitThreadJobAs(created.Thread.ID, fmt.Sprintf("next-%d", i), "alice", Request{Repository: "widget", Task: "next"})
		if err != nil {
			t.Fatal(err)
		}
		want = next.ID
	}
}

func TestNextRunOnOneComputerMemory(t *testing.T) {
	store := testManager(t, testConfig())
	t.Cleanup(store.Close)
	runNextRunOnOneComputer(t, store)
}

func TestNextRunOnOneComputerSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "files.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	runNextRunOnOneComputer(t, store)
}

func TestPostgresNextRunOnOneComputer(t *testing.T) {
	runNextRunOnOneComputer(t, postgresTicketStore(t))
}
