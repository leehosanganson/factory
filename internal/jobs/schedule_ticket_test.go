package restjobs

import (
	"cmp"
	"database/sql"
	"slices"
	"testing"
	"time"
)

func agentSchedule(t *testing.T, store ScheduleStore, assignee *ScheduleAssignee) Schedule {
	t.Helper()
	schedule, _, err := store.CreateSchedule("alice", "schedule", ScheduleInput{Cron: "* * * * *", Repository: "secret", Task: "Update dependencies", Assignee: assignee})
	noticeCheck(t, err)
	return schedule
}

func latestRuns(t *testing.T, store ScheduleStore, id string) []ScheduleRun {
	t.Helper()
	page, err := store.ListScheduleRuns(id, "alice", false, OpenProjects{All: true}, 0, 10)
	noticeCheck(t, err)
	return page.Runs
}

// The ticket and its Job are written together, or neither is. The retry makes exactly one of each.
func TestPostgresAndSQLiteScheduledAgentWorkIsATicket(t *testing.T) {
	for _, assignee := range []ScheduleAssignee{{Kind: "agent", Agent: "claude"}, {Kind: "automatic"}} {
		t.Run(assignee.Kind, func(t *testing.T) {
			eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, db *sql.DB) {
				store.SetScheduleDirectory(ScheduleDirectory{Assignable: func(id string) bool { return id == "alice" }, Sessions: true})
				schedule := agentSchedule(t, store, &assignee)
				count := func(want int) {
					t.Helper()
					for _, table := range []string{"factory_threads", "factory_jobs", "factory_thread_jobs", "factory_job_idempotency", "factory_job_events", "factory_schedule_runs"} {
						var got int
						if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&got); err != nil || got != want {
							t.Fatalf("%s rows=%d err=%v, want %d", table, got, err, want)
						}
					}
				}
				inject, remove := `CREATE TRIGGER fail_run BEFORE INSERT ON factory_schedule_runs BEGIN SELECT RAISE(ABORT, 'injected'); END`, `DROP TRIGGER fail_run`
				_, postgres := store.(*PostgresStore)
				if postgres {
					inject, remove = `ALTER TABLE factory_schedule_runs ADD CONSTRAINT fail_run CHECK (job_id IS NULL)`, `ALTER TABLE factory_schedule_runs DROP CONSTRAINT fail_run`
				}
				_, err := db.Exec(inject)
				noticeCheck(t, err)
				if err := store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 1, allScheduleKinds); err == nil {
					t.Fatal("dispatch succeeded, want the injected failure")
				}
				if _, err := store.RunScheduleNow(schedule.ID, "alice", false); err == nil {
					t.Fatal("run now succeeded, want the injected failure")
				}
				count(0)
				_, err = db.Exec(remove)
				noticeCheck(t, err)
				for range 2 {
					noticeCheck(t, store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 1, allScheduleKinds))
				}
				count(1)

				run := latestRuns(t, store, schedule.ID)[0]
				ticket, err := store.GetThread(run.ThreadID)
				noticeCheck(t, err)
				if got := ticket.Thread; got.Submitter != "alice" || got.Owner != "alice" || got.OwnerChangedBy != "alice" || got.OwnerChangedAt == nil || got.Task != "Update dependencies" || got.Repository != "secret" || got.Agent != cmp.Or(assignee.Agent, AgentAutomatic) {
					t.Errorf("ticket %+v", got)
				}
				if len(ticket.Jobs) != 1 || ticket.Jobs[0].ID != run.JobID || ticket.Jobs[0].Submitter != "alice" || ticket.Jobs[0].Request.Agent != assignee.Agent || run.Status != StatusQueued {
					t.Errorf("run %+v of ticket jobs %+v", run, ticket.Jobs)
				}
				if postgres {
					var sessions bool
					if err := db.QueryRow(`SELECT thread_sessions FROM factory_threads`).Scan(&sessions); err != nil || !sessions {
						t.Errorf("thread_sessions=%v err=%v, want the ticket marked for HTTP Workers", sessions, err)
					}
				}
			})
		})
	}
}

func TestPostgresAndSQLiteScheduledRunTellsTheScheduleOwner(t *testing.T) {
	question := VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: &AwaitingAnswer{Question: "Which?"}}
	for _, end := range []struct {
		name   string
		job    Status
		asked  *VerificationEvidence
		status ThreadStatus
	}{
		{"done", StatusSucceeded, nil, ThreadStatusDone},
		{"failed", StatusFailed, nil, ThreadStatusDone}, // The notice says that the run ended, and its ticket why.
		{"question", StatusSucceeded, &question, ThreadStatusNeedsAnswer},
	} {
		for _, access := range []struct {
			name    string
			members []string
			told    []string
		}{{"open", nil, []string{"alice"}}, {"member", []string{"alice"}, []string{"alice"}}, {"former member", []string{"bob"}, []string{}}} {
			t.Run(end.name+"/"+access.name, func(t *testing.T) {
				eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, _ *sql.DB) {
					store.SetScheduleDirectory(bobDirectory(false))
					store.SetProjectPeople(rootAdmin)
					schedule := agentSchedule(t, store, nil)
					noticeCheck(t, store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 1, allScheduleKinds))
					job, err := store.ClaimNext()
					noticeCheck(t, err)
					if access.members != nil {
						setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Members: access.members, KnownAliases: []string{"secret"}, ChangedBy: "root"})
					}
					if end.asked != nil {
						noticeCheck(t, store.RecordVerificationEvidence(job.ID, *end.asked))
					}
					noticeCheck(t, store.Finish(job.ID, end.job))
					if got := noticed(t, store, end.status); !slices.Equal(got, access.told) {
						t.Errorf("told %v, want %v", got, access.told)
					}
				})
			})
		}
	}
}

func TestPostgresAndSQLiteScheduleWaitsForItsOpenTicket(t *testing.T) {
	eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, db *sql.DB) {
		store.SetScheduleDirectory(ScheduleDirectory{Assignable: func(id string) bool { return id == "alice" || id == "root" }})
		store.SetProjectPeople(accounts("alice", "root"))
		schedule := agentSchedule(t, store, nil)
		at := schedule.NextOccurrence()
		tick := func() {
			t.Helper()
			noticeCheck(t, store.DispatchDueScheduleKinds(t.Context(), at, 10, allScheduleKinds))
			at = at.Add(time.Minute)
		}
		finish := func(status Status) {
			t.Helper()
			job, err := store.ClaimNext()
			noticeCheck(t, err)
			noticeCheck(t, store.Finish(job.ID, status))
		}
		// expect checks the runs so far, those skipped, and the ticket that holds the schedule. A change starts the times
		// at the real clock again, which the test has left behind, so then it does not count the skipped ones.
		const any = int64(-1)
		expect := func(runs int, skipped int64, ticket string) {
			t.Helper()
			got, err := store.GetSchedule(schedule.ID)
			noticeCheck(t, err)
			schedule = got
			count := int64(0)
			if summary := got.SkippedOccurrences(); summary != nil {
				count = summary.Count
			}
			open, err := store.OpenScheduleTicket(t.Context(), got)
			noticeCheck(t, err)
			if made := len(latestRuns(t, store, schedule.ID)); made != runs || skipped != any && count != skipped || open != ticket || got.PendingOccurrence() != nil {
				t.Fatalf("%d runs, %d skipped, open ticket %q, pending %v; want %d, %d, %q", made, count, open, got.PendingOccurrence(), runs, skipped, ticket)
			}
		}
		complete := func(ticket string) {
			t.Helper()
			_, err := store.CompleteThreadAs(ticket, "alice", false)
			noticeCheck(t, err)
		}
		timed := func() string { t.Helper(); return latestRuns(t, store, schedule.ID)[0].ThreadID }

		tick()
		first := timed()
		expect(1, 0, first)
		finish(StatusSucceeded)
		tick()
		expect(1, 1, first)

		// Run now always runs, and its own ticket does not hold the schedule.
		manual, err := store.RunScheduleNow(schedule.ID, "root", true)
		noticeCheck(t, err)
		if manual.ThreadID == "" || manual.ThreadID == first || manual.JobID == "" {
			t.Fatalf("run now %+v, want a ticket of its own", manual)
		}
		manualTicket, err := store.GetThread(manual.ThreadID)
		noticeCheck(t, err)
		if manualTicket.Thread.Owner != "alice" || manualTicket.Thread.OwnerChangedBy != "alice" || len(manualTicket.Jobs) != 1 || manualTicket.Jobs[0].Submitter != "alice" {
			t.Fatal("Run now by an operator should keep the schedule maker as owner and submitter")
		}
		tick()
		expect(2, 2, first)
		complete(first)
		expect(2, 2, "")
		tick()
		third := timed()
		expect(3, 2, third)
		finish(StatusSucceeded) // The Run now.

		// A failed run is a ticket to look at too. Pausing the schedule does not free it, and closing the ticket does.
		finish(StatusFailed)
		tick()
		expect(3, 3, third)
		for _, change := range []ScheduleMutation{SchedulePause, ScheduleResume} {
			_, err := store.MutateSchedule(schedule.ID, "alice", schedule.Revision, change, nil)
			noticeCheck(t, err)
			schedule, err = store.GetSchedule(schedule.ID)
			noticeCheck(t, err)
		}
		tick()
		expect(3, any, third)
		complete(third)
		tick()
		fourth := timed()
		expect(4, any, fourth)

		// The ticket of a project that the schedule has left does not hold it.
		_, err = store.MutateSchedule(schedule.ID, "alice", schedule.Revision, ScheduleEdit, &ScheduleInput{Cron: "* * * * *", Repository: "widget", Task: "Update dependencies"})
		noticeCheck(t, err)
		expect(4, any, "")
		tick()
		fifth := timed()
		expect(5, any, fifth)

		// A ticket that is gone does not hold it either.
		for _, table := range []string{"factory_thread_jobs WHERE thread_id", "factory_threads WHERE id"} {
			_, err := db.Exec(`DELETE FROM `+table+`=$1`, fifth)
			noticeCheck(t, err)
		}
		expect(5, any, "")
		tick()
		sixth := timed()
		expect(6, any, sixth)

		// Removing the project takes its people's access, so the schedule pauses with a reason, also while a ticket is open.
		setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, KnownAliases: []string{"widget"}, ChangedBy: "root"})
		noticeCheck(t, store.RemoveProjectAccess(t.Context(), "widget", "root"))
		tick()
		paused, err := store.GetSchedule(schedule.ID)
		if err != nil || paused.Status != SchedulePaused || paused.PauseReason != PauseOwnerAccess {
			t.Fatalf("schedule of a removed project %+v %v", paused, err)
		}
	})
}

// A schedule from before runs had tickets keeps its history, and its next run has a ticket.
func TestPostgresAndSQLiteScheduleWithOldRunsGoesOn(t *testing.T) {
	eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, db *sql.DB) {
		for _, statement := range []string{oldJob, oldSchedule, oldRun} {
			_, err := db.Exec(statement)
			noticeCheck(t, err)
		}
		checkMigratedSchedule(t, store)
		schedule, err := store.GetSchedule("schedule-1")
		noticeCheck(t, err)
		if ticket, err := store.OpenScheduleTicket(t.Context(), schedule); err != nil || ticket != "" {
			t.Fatalf("an old run holds the schedule with ticket %q, %v", ticket, err)
		}
		noticeCheck(t, store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 1, allScheduleKinds))
		runs := latestRuns(t, store, schedule.ID)
		if len(runs) != 2 || runs[0].ThreadID == "" || runs[0].JobID == "" || runs[1].JobID != "job-1" || runs[1].ThreadID != "" {
			t.Fatalf("runs %+v, want a ticket for the new one only", runs)
		}
	})
}
