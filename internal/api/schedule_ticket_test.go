package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
)

// scheduleTicketStore is a store that has schedules.
type scheduleTicketStore interface {
	approvalStore
	restjobs.ScheduleStore
	DispatchDueScheduleOccurrences(ctx context.Context, now time.Time, limit int) error
}

func eachScheduleTicketStore(t *testing.T, run func(*testing.T, scheduleTicketStore)) {
	t.Run("SQLite", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "schedule-ticket.db"), managerConfig(4, 64, 8))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.CloseStore() })
		run(t, store)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		store, _ := newPostgresRemoteWorkerHTTPFixture(t)
		run(t, store)
	})
}

// scheduledTicket makes alice's schedule for a project, and its first timed run.
func scheduledTicket(t *testing.T, store scheduleTicketStore, project string) (restjobs.Schedule, restjobs.ScheduleRun) {
	t.Helper()
	schedule, _, err := store.CreateSchedule("alice", "schedule", restjobs.ScheduleInput{Cron: "* * * * *", Repository: project, Task: "Plan the week"})
	if err != nil {
		t.Fatal(err)
	}
	dispatchSchedule(t, store, schedule.NextOccurrence())
	return schedule, scheduleRuns(t, store, schedule.ID)[0]
}

func dispatchSchedule(t *testing.T, store scheduleTicketStore, at time.Time) {
	t.Helper()
	if err := store.DispatchDueScheduleOccurrences(t.Context(), at, 1); err != nil {
		t.Fatal(err)
	}
}

func scheduleRuns(t *testing.T, store scheduleTicketStore, id string) []restjobs.ScheduleRun {
	t.Helper()
	page, err := store.ListScheduleRuns(id, "alice", false, restjobs.OpenProjects{All: true}, 0, 10)
	if err != nil || len(page.Runs) == 0 {
		t.Fatalf("runs %+v, %v", page.Runs, err)
	}
	return page.Runs
}

// The result of a scheduled run in a notes project is kept or sent back like that of any other ticket.
func TestPostgresAndSQLiteScheduledNotesAreKeptOrSentBack(t *testing.T) {
	eachScheduleTicketStore(t, func(t *testing.T, store scheduleTicketStore) {
		b := newKeepBench(t, store)
		schedule, run := scheduledTicket(t, store, "plan")
		b.ticket = run.ThreadID
		b.finish(restjobs.StatusSucceeded)
		b.expect(restjobs.ThreadStateReview, "")
		if rows := b.workingOn(alice).HandOffs; len(rows) != 1 {
			t.Fatalf("ready to review: %+v, want the scheduled ticket", rows)
		}
		runs := httptest.NewRecorder()
		b.h.ServeAsDashboardOperator(runs, httptest.NewRequest(http.MethodGet, "/v1/schedules/"+schedule.ID+"/runs?limit=5", nil))
		if runs.Code != http.StatusOK || !strings.Contains(runs.Body.String(), `"state":"review"`) || !strings.Contains(runs.Body.String(), run.ThreadID) {
			t.Fatalf("runs %d %s", runs.Code, runs.Body)
		}

		// Sent back: the agent works on the same ticket, and the schedule still waits for it.
		again := b.result("alice", "Add Friday")
		b.expect(restjobs.ThreadStateReview, "")
		dispatchSchedule(t, store, schedule.NextOccurrence().Add(time.Minute))
		if runs := scheduleRuns(t, store, schedule.ID); len(runs) != 1 {
			t.Fatalf("%d runs while the ticket is open", len(runs))
		}

		b.must(alice, again, "keep", "", http.StatusOK)
		b.expect(restjobs.ThreadStateDone, "alice")
		dispatchSchedule(t, store, schedule.NextOccurrence().Add(2*time.Minute))
		if runs := scheduleRuns(t, store, schedule.ID); len(runs) != 2 || runs[0].ThreadID == run.ThreadID {
			t.Fatalf("runs %+v, want a new ticket after Keep", runs)
		}
	})
}

// The pull request of a scheduled run in a code project is approved on its ticket.
func TestPostgresAndSQLiteScheduledPullRequestIsApproved(t *testing.T) {
	eachScheduleTicketStore(t, func(t *testing.T, store scheduleTicketStore) {
		fake := currentGitHubReview("abc1234")
		github := httptest.NewServer(fake)
		t.Cleanup(github.Close)
		handler := newTestHandler(t, store, nil)
		handler.config.DashboardOperatorID = "ops"
		handler.config.GitHubReviewer = restprovider.NewGitHubPublisherWithTokenPushAt(github.URL, mergeToken, github.Client(), nil)
		schedule, run := scheduledTicket(t, store, "widget")
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.RecordProviderOutcomeForAttempt(claim.Attempt, githubOutcome("abc1234")); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		approve := func() *httptest.ResponseRecorder {
			res := httptest.NewRecorder()
			handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodPost, "/v1/threads/"+run.ThreadID+"/merge", nil), alice)
			return res
		}
		if res := approve(); res.Code != http.StatusOK || fake.puts.Load() != 1 {
			t.Fatalf("approve %d %s after %d merges", res.Code, res.Body, fake.puts.Load())
		}
		ticket, err := store.GetThread(run.ThreadID)
		if err != nil || ticket.Thread.CompletedBy != "alice" {
			t.Fatalf("ticket %+v %v, want it done", ticket.Thread, err)
		}
		var open struct {
			Schedules []struct {
				OpenThreadID string `json:"open_thread_id"`
			} `json:"schedules"`
		}
		list := httptest.NewRecorder()
		handler.ServeAsDashboardOperator(list, httptest.NewRequest(http.MethodGet, "/v1/schedules", nil))
		if json.Unmarshal(list.Body.Bytes(), &open) != nil || len(open.Schedules) != 1 || open.Schedules[0].OpenThreadID != "" {
			t.Fatalf("schedules %s, want nothing that holds it", list.Body)
		}
		dispatchSchedule(t, store, schedule.NextOccurrence().Add(time.Minute))
		if runs := scheduleRuns(t, store, schedule.ID); len(runs) != 2 {
			t.Fatalf("%d runs, want the next one after the approval", len(runs))
		}
	})
}
