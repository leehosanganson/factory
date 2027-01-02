package restjobs

import (
	"context"
	"testing"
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

func TestPostgresNotebookTransferUndoDeadlock(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	list := importList(moveItem(importPage, "text"))
	importStart(t, s, list)
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	importFinish(t, s, list, nil)
	_, err := s.db.Exec(`CREATE SEQUENCE deadlock_count;
 CREATE FUNCTION fail_undo() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 IF nextval('deadlock_count')=1 THEN RAISE EXCEPTION 'retry' USING ERRCODE='40P01'; END IF; RETURN OLD; END $$;
 CREATE TRIGGER deadlock BEFORE DELETE ON factory_notes FOR EACH ROW EXECUTE FUNCTION fail_undo()`)
	noticeCheck(t, err)
	_, err = s.UndoNotebookImport(ctx, "plan")
	noticeCheck(t, err)
	noticeCheck(t, s.GuardWorkerWrite(ctx, "plan", func() {}))
}

func TestPostgresNotebookTransferOriginWaits(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	list := importList(moveItem(importPage, "text"))
	importStart(t, s, list)
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	importFinish(t, s, list, nil)
	gate := pauseNotes(t, s, "AFTER DELETE ON factory_notes", "true")
	undo := gate.mustPause(func(ctx context.Context) error { _, err := s.UndoNotebookImport(ctx, "plan"); return err })
	var origin string
	read := gate.start(2, func(ctx context.Context) (err error) { origin, _, err = s.ImportOrigin(ctx, "plan"); return err })
	gate.open()
	noticeCheck(t, <-undo)
	noticeCheck(t, <-read)
	if origin != "" {
		t.Fatalf("an undo on its way is hidden: %s", origin)
	}
}

func TestPostgresNotebookTransferFirstChange(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	list := importList(moveItem(importPage, "text"))
	importStart(t, s, list)
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	importFinish(t, s, list, nil)
	queueImportRun(t, s)
	gate := pauseNotes(t, s, "AFTER INSERT ON factory_live_page_steps", "NEW.rev=1")
	id, err := s.NoteID(ctx, "plan", importPage)
	noticeCheck(t, err)
	noticeCheck(t, s.SaveLivePageState("plan", "notes/"+id, 0, []byte(`{}`)))
	edit := gate.mustPause(func(context.Context) error { return s.AppendLivePageStep("plan", "notes/"+id, 1, liveStep(1)) })
	undo := gate.start(2, func(ctx context.Context) error { _, err := s.UndoNotebookImport(ctx, "plan"); return err })
	claim := gate.start(3, func(ctx context.Context) error { _, err := claimImportRun(ctx, s); return err })
	gate.open()
	noticeCheck(t, <-edit)
	wantError(t, <-undo, ErrNotebookImport)
	noticeCheck(t, <-claim)
}
