package restjobs

import (
	"context"
	"testing"
	"time"
)

func TestPostgresNotebookTransferSchedule(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	s.SetScheduleDirectory(ScheduleDirectory{Assignable: func(id string) bool { return id == "alice" }, Sessions: true})
	schedule, _, err := s.CreateSchedule("alice", "schedule", ScheduleInput{Cron: "* * * * *", Repository: "plan", Task: "Make a note", Assignee: &ScheduleAssignee{Kind: "automatic"}})
	noticeCheck(t, err)
	list := importList(moveItem(importPage, "text"))
	importStart(t, s, list)
	for range 2 {
		noticeCheck(t, s.DispatchDueScheduleKinds(ctx, schedule.NextOccurrence(), 1, allScheduleKinds))
	}
	_, err = claimImportRun(ctx, s)
	wantError(t, err, ErrNoQueuedJobs)
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	importFinish(t, s, list, nil)
	claim, err := claimImportRun(ctx, s)
	noticeCheck(t, err)
	if !claim.WorkingNotes || len(latestRuns(t, s, schedule.ID)) != 1 {
		t.Fatal("schedule did not run once from the database")
	}
}

func TestPostgresNotebookTransferOriginWaits(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	list := importList(moveItem(importPage, "text"))
	list.Fingerprint = "files:worker-one"
	if origin, err := s.ImportOrigin(ctx, "plan"); err != nil || origin != "" {
		t.Fatal(origin, err)
	}
	importStart(t, s, list)
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	noticeCheck(t, s.FreezeNotebookImport(ctx, "plan"))
	if origin, err := s.ImportOrigin(ctx, "plan"); err != nil || origin != "" {
		t.Fatal(origin, err)
	}
	gate := pauseNotes(t, s, "AFTER UPDATE ON factory_notebook_homes", "NEW.home='database'")
	moved := gate.mustPause(func(ctx context.Context) error { return s.SwitchNotebookImport(ctx, "plan", list, nil) })
	var origin string
	read := gate.start(2, func(ctx context.Context) (err error) { origin, err = s.ImportOrigin(ctx, "plan"); return err })
	gate.open()
	noticeCheck(t, <-moved)
	noticeCheck(t, <-read)
	if origin != list.Head+":files:worker-one" {
		t.Fatalf("a switch on its way is hidden: %q", origin)
	}
	homes, err := s.NotebookHomes(ctx, "plan")
	if err != nil || len(homes) != 1 || !homes[0].Moved || homes[0].Worker != "worker-one" || homes[0].Copying {
		t.Fatal(homes, err)
	}
}

// Two servers share one database. Only one of them moves notebooks or cleans up, and a server that is gone holds nobody up.
func TestPostgresNotebookMovesLock(t *testing.T) {
	s := postgresTicketStore(t)
	s.db.SetMaxOpenConns(4)
	ctx, cancel := context.WithCancel(t.Context())
	// A server that ends idle transactions does not free the lock. The move takes the connection that has this setting.
	_, err := s.db.Exec(`SET idle_in_transaction_session_timeout = '100ms'`)
	noticeCheck(t, err)
	release, free, err := s.LockNotebookMoves(ctx)
	if err != nil || !free {
		t.Fatal(free, err)
	}
	cancel()
	time.Sleep(400 * time.Millisecond)
	if _, free, err := s.LockNotebookMoves(t.Context()); err != nil || free {
		t.Fatal("a second server moves at the same time", free, err)
	}
	release()
	again, free, err := s.LockNotebookMoves(t.Context())
	if err != nil || !free {
		t.Fatal(free, err)
	}
	again()
	if _, free, err := s.LockNotebookMoves(ctx); err == nil || free {
		t.Fatal("locked for a caller that is gone", free, err)
	}
}

// An older server could take back a notebook it had moved. It no longer can once a new one has started.
func TestPostgresNotebookTransferOldServer(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	list := importList(moveItem(importPage, "text"))
	importStart(t, s, list)
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	importFinish(t, s, list, nil)
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET import_undoable=true`)
	noticeCheck(t, err)
	names, err := s.UnfinishedNotebookImports(ctx)
	if err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	var undoable bool
	noticeCheck(t, s.db.QueryRow(`SELECT import_undoable FROM factory_notebook_homes`).Scan(&undoable))
	if undoable {
		t.Fatal("an older server can still take the notebook back")
	}
}
