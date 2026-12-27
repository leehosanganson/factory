package restjobs

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

// accounts is a server where only these people still have an account, and root is the admin.
func accounts(enabled ...string) ProjectPeople {
	has := func(id string) bool {
		for _, person := range enabled {
			if person == id {
				return true
			}
		}
		return false
	}
	return ProjectPeople{IsAdmin: func(id string) bool { return id == "root" && has(id) }, IsEnabled: has}
}

func dueRuns(t *testing.T, store noticeAccessStore, schedule Schedule) int {
	t.Helper()
	page, err := store.ListScheduleRuns(schedule.ID, schedule.Owner, false, OpenProjects{All: true}, 0, 50)
	noticeCheck(t, err)
	return len(page.Runs)
}

// Access is lost between two times of a schedule. It is paused once, and only a person starts it again.
func TestPostgresAndSQLiteScheduleNeedsProjectAccess(t *testing.T) {
	limit := func(members ...string) *ProjectAccessChange {
		return &ProjectAccessChange{Alias: "secret", Limited: true, Members: members, KnownAliases: []string{"widget", "secret"}, ChangedBy: "root"}
	}
	person, agent := ScheduleAssignee{Kind: "person", Owner: "bob"}, ScheduleAssignee{Kind: "agent", Agent: "codex"}
	everyone := accounts("alice", "bob", "root")
	for _, test := range []struct {
		name     string
		owner    string
		assignee ScheduleAssignee
		project  string
		people   ProjectPeople
		change   *ProjectAccessChange
		reason   SchedulePauseReason
	}{
		{"nothing limited", "alice", person, "secret", everyone, nil, ""},
		{"nothing limited, people without an account", "alice", person, "secret", accounts("root"), nil, ""},
		{"another project limited", "alice", person, "widget", accounts("root"), limit(), ""},
		{"members", "alice", person, "secret", everyone, limit("alice", "bob"), ""},
		{"admin owns it", "root", agent, "secret", everyone, limit(), ""},
		{"owner lost access", "alice", person, "secret", everyone, limit("bob"), PauseOwnerAccess},
		{"owner of an agent's schedule lost access", "alice", agent, "secret", everyone, limit(), PauseOwnerAccess},
		{"assignee lost access", "alice", person, "secret", everyone, limit("alice"), PauseAssigneeAccess},
		{"owner has no account", "alice", person, "secret", accounts("bob", "root"), limit("alice", "bob"), PauseOwnerAccess},
		{"assignee has no account", "alice", person, "secret", accounts("alice", "root"), limit("alice", "bob"), PauseAssigneeAccess},
		{"admin was disabled", "root", agent, "secret", accounts("alice"), limit("alice"), PauseOwnerAccess},
		{"admin was demoted", "root", agent, "secret", ProjectPeople{IsAdmin: func(string) bool { return false }, IsEnabled: everyone.IsEnabled}, limit("alice"), PauseOwnerAccess},
	} {
		t.Run(test.name, func(t *testing.T) {
			eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, db *sql.DB) {
				store.SetScheduleDirectory(bobDirectory(false))
				store.SetProjectPeople(test.people)
				schedule, _, err := store.CreateSchedule(test.owner, "schedule", ScheduleInput{Cron: "* * * * *", Repository: test.project, Task: "work", Assignee: &test.assignee})
				noticeCheck(t, err)
				at := schedule.NextOccurrence()
				tick := func() error {
					err := store.DispatchDueScheduleKinds(t.Context(), at, 10, allScheduleKinds)
					// An agent's schedule makes no second run while the ticket of the first is open.
					page, listErr := store.ListScheduleRuns(schedule.ID, schedule.Owner, false, OpenProjects{All: true}, 0, 50)
					noticeCheck(t, listErr)
					for _, run := range page.Runs {
						if run.JobID != "" && run.Status == StatusQueued {
							_, cancelErr := store.(interface {
								Cancel(string) (Snapshot, error)
							}).Cancel(run.JobID)
							noticeCheck(t, cancelErr)
							_, closeErr := store.CompleteThreadAs(run.ThreadID, "root", true)
							noticeCheck(t, closeErr)
						}
					}
					return err
				}
				noticeCheck(t, tick())
				if got := dueRuns(t, store, schedule); got != 1 {
					t.Fatalf("runs = %d before, want 1", got)
				}
				if test.change != nil {
					setAccess(t, store, *test.change)
				}

				at = at.Add(time.Minute)
				_, err = db.Exec(`ALTER TABLE factory_project_members RENAME TO hidden_members`)
				noticeCheck(t, err)
				if err := tick(); err == nil {
					t.Error("it went ahead without knowing who may open the project")
				}
				if _, err := store.RunScheduleNow(schedule.ID, schedule.Owner, false); err == nil {
					t.Error("run now went ahead without knowing who may open the project")
				}
				_, err = db.Exec(`ALTER TABLE hidden_members RENAME TO factory_project_members`)
				noticeCheck(t, err)
				unread, err := store.GetSchedule(schedule.ID)
				noticeCheck(t, err)
				if got := dueRuns(t, store, schedule); got != 1 || unread.Status != ScheduleActive || unread.Revision != 1 {
					t.Fatalf("a failed read left %d runs and %+v", got, unread)
				}

				if test.reason != "" {
					if _, err := store.RunScheduleNow(schedule.ID, schedule.Owner, false); !errors.Is(err, ErrScheduleBlocked) {
						t.Errorf("run now = %v, want it blocked", err)
					}
				}
				noticeCheck(t, tick())
				got, err := store.GetSchedule(schedule.ID)
				noticeCheck(t, err)
				if test.reason == "" {
					if runs := dueRuns(t, store, schedule); runs != 2 || got.Status != ScheduleActive || got.Revision != 1 || got.PauseReason != "" {
						t.Fatalf("%d runs of %+v, want it to go on", runs, got)
					}
					return
				}
				if got.Status != SchedulePaused || got.PauseReason != test.reason || got.PauseReason.Reason() == "" || got.Revision != 2 || got.NextRunAt() != nil || got.PendingOccurrence() != nil {
					t.Fatalf("schedule = %+v, want it paused because of %s", got, test.reason)
				}
				history, err := store.ListScheduleHistory(schedule.ID, schedule.Owner, false, 1, 10)
				noticeCheck(t, err)
				if len(history.Events) != 1 || history.Events[0].Action != SchedulePauseAction || history.Events[0].Actor != "factory" || history.Events[0].Revision != 2 {
					t.Errorf("history = %+v, want one pause by Factory", history.Events)
				}

				// The access comes back, and still nothing starts.
				setAccess(t, store, ProjectAccessChange{Alias: "secret", Revision: 1, ChangedBy: "root"})
				at = at.Add(time.Minute)
				noticeCheck(t, tick())
				if again, err := store.GetSchedule(schedule.ID); err != nil || again.Revision != 2 || dueRuns(t, store, schedule) != 1 {
					t.Fatalf("schedule = %+v, %v with %d runs, want it still paused", again, err, dueRuns(t, store, schedule))
				}
				resumed, err := store.MutateSchedule(schedule.ID, schedule.Owner, 2, ScheduleResume, nil)
				noticeCheck(t, err)
				if stored, err := store.GetSchedule(schedule.ID); err != nil || resumed.PauseReason != "" || stored.PauseReason != "" {
					t.Errorf("a resumed schedule still says %q and %q, %v", resumed.PauseReason, stored.PauseReason, err)
				}
				at = at.Add(time.Minute)
				noticeCheck(t, tick())
				if runs := dueRuns(t, store, schedule); runs != 2 {
					t.Errorf("runs = %d after a person resumed it, want 2", runs)
				}
			})
		})
	}
}

// A process that does not know the admin starts nothing in a limited project and pauses nothing.
func TestPostgresAndSQLiteScheduleWaitsForPeople(t *testing.T) {
	eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, _ *sql.DB) {
		store.SetScheduleDirectory(bobDirectory(false))
		schedule, _, err := store.CreateSchedule("root", "schedule", ScheduleInput{Cron: "* * * * *", Repository: "secret", Task: "work"})
		noticeCheck(t, err)
		setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, ChangedBy: "root"})
		if err := store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 10, allScheduleKinds); err == nil {
			t.Error("it went ahead without knowing the admin")
		}
		if got, err := store.GetSchedule(schedule.ID); err != nil || got.Status != ScheduleActive || dueRuns(t, store, schedule) != 0 {
			t.Errorf("schedule = %+v, %v", got, err)
		}
	})
}
