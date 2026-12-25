package restjobs

import (
	"path/filepath"
	"slices"
	"testing"
)

// A person hears of their own schedule when it comes due, and not when they press Run now themselves.
func checkOwnScheduleNotice(t *testing.T, store scheduleKindStore) {
	store.SetScheduleDirectory(bobDirectory(false))
	schedule, _, err := store.CreateSchedule("bob", "own", ScheduleInput{Cron: "* * * * *", Repository: "widget", Task: "Water the plants", Assignee: &ScheduleAssignee{Kind: "person", Owner: "bob"}})
	if err != nil {
		t.Fatal(err)
	}
	told := func() []string {
		t.Helper()
		page, err := store.ListNotificationsForPrincipal(t.Context(), "bob", OpenProjects{All: true}, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		var tickets []string
		for _, notice := range page.Notifications {
			if notice.Status != NotificationAssigned {
				t.Fatalf("notice %+v", notice)
			}
			tickets = append(tickets, notice.ThreadID)
		}
		return tickets
	}
	if _, err := store.RunScheduleNow(schedule.ID, "bob", false); err != nil {
		t.Fatal(err)
	}
	if got := told(); len(got) != 0 {
		t.Fatalf("pressing Run now told the same person: %q", got)
	}
	if err := store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 1, allScheduleKinds); err != nil {
		t.Fatal(err)
	}
	runs, err := store.ListScheduleRuns(schedule.ID, "bob", false, OpenProjects{All: true}, 0, 1)
	if err != nil || len(runs.Runs) != 1 {
		t.Fatalf("runs %+v %v", runs, err)
	}
	if got := told(); !slices.Equal(got, []string{runs.Runs[0].ThreadID}) {
		t.Fatalf("a due run told %q, want one notice about %s", got, runs.Runs[0].ThreadID)
	}
	other, err := store.RunScheduleNow(schedule.ID, "admin", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := told(); len(got) != 2 || got[0] != other.ThreadID {
		t.Fatalf("an administrator's Run now told %q, want %s first", got, other.ThreadID)
	}
}

func TestSQLiteOwnScheduleNotice(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "own.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkOwnScheduleNotice(t, store)
}

func TestPostgresOwnScheduleNotice(t *testing.T) { checkOwnScheduleNotice(t, postgresTicketStore(t)) }
