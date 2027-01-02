package restjobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func TestPostgresImportRestart(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	other := noteWithPicture(t, s)
	list := importList(moveItem(importPage, "private"), moveItem("sources/menu.txt", "soup"))
	keys := map[int]string{1: "copy"}
	for _, stop := range []string{"begin", "reserve", "batch", "freeze", "switch"} {
		t.Run(stop, func(t *testing.T) {
			noticeCheck(t, s.BeginNotebookImport(ctx, "move", "Move", list))
			if stop != "begin" {
				if err := s.ReserveImportFile(ctx, "move", "shown", list.Items[1]); err == nil {
					t.Fatal("reserved another notebook's file")
				}
				noticeCheck(t, s.ReserveImportFile(ctx, "move", "copy", list.Items[1]))
			}
			if stop != "begin" && stop != "reserve" {
				noticeCheck(t, s.ImportNotebookBatch(ctx, "move", list, 0, keys))
			}
			if stop == "freeze" || stop == "switch" {
				noticeCheck(t, s.FreezeNotebookImport(ctx, "move"))
			}
			if notes, _, err := s.ScanNotes(ctx, []string{"move"}, 100); err != nil || len(notes) > 0 {
				t.Fatal(notes, err)
			}
			if _, err := s.NoteID(ctx, "move", importPage); !errors.Is(err, ErrNotebookNotInDatabase) {
				t.Fatal(err)
			}
			if _, err := s.ReadyNoteFiles(ctx, "move"); !errors.Is(err, ErrNotebookNotInDatabase) {
				t.Fatal(err)
			}
			if _, err := s.ListNotes(ctx, "move"); !errors.Is(err, ErrNotebookNotInDatabase) {
				t.Fatal(err)
			}
			if got, _, err := s.ReadNoteByID(ctx, other.NoteRef); err != nil || got != other {
				t.Fatal(got, err)
			}
			if moves, err := s.UnfinishedNotebookImports(ctx); err != nil || !slices.Equal(moves, []string{"move"}) {
				t.Fatal(moves, err)
			}
			if stop == "switch" {
				noticeCheck(t, s.SwitchNotebookImport(ctx, "move", list, keys))
				if _, err := s.AbortNotebookImport(ctx, "move"); err == nil {
					t.Fatal("aborted a switched notebook")
				}
				if moves, err := s.UnfinishedNotebookImports(ctx); err != nil || len(moves) > 0 {
					t.Fatal(moves, err)
				}
				wantError(t, s.GuardWorkerWrite(ctx, "move", func() {}), ErrNotebookNotOnWorker)
				return
			}
			files, err := s.AbortNotebookImport(ctx, "move")
			noticeCheck(t, err)
			noticeCheck(t, s.GuardWorkerWrite(ctx, "move", func() {}))
			if stop != "begin" {
				if !slices.Equal(files, []string{"copy"}) {
					t.Fatal(files)
				}
				if moves, err := s.UnfinishedNotebookImports(ctx); err != nil || !slices.Equal(moves, []string{"move"}) {
					t.Fatal(moves, err)
				}
				if retry, err := s.AbortNotebookImport(ctx, "move"); err != nil || !slices.Equal(retry, files) {
					t.Fatal(retry, err)
				}
				noticeCheck(t, s.FinishImportCleanup(ctx, "move"))
			}
			if moves, err := s.UnfinishedNotebookImports(ctx); err != nil || len(moves) > 0 {
				t.Fatal(moves, err)
			}
			if got := readyKeys(t, s); !slices.Equal(got, []string{"shown"}) {
				t.Fatal(got)
			}
		})
	}
}

func queueImportRun(t *testing.T, s *PostgresStore) {
	t.Helper()
	_, _, err := s.AdmitSessionThreadAs("move-job", "root", Request{Repository: "plan", Task: "write a note"})
	noticeCheck(t, err)
}
func claimImportRun(ctx context.Context, s *PostgresStore) (AttemptClaim, error) {
	return s.ClaimRemoteAttemptWithFolders(ctx, "claim", "worker", "boot", []string{"plan"}, FolderEligibility{WorkingNotes: true, Sandboxed: true}, true, nil, []HarnessSelection{{}})
}

func TestPostgresImportCarriesLive(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	list := importList(moveItem(importPage, "first"))
	noticeCheck(t, s.SaveLivePageState("plan", importPage, 0, []byte(`{"saved_rev":0}`)))
	noticeCheck(t, s.SaveLivePageComment("plan", importPage, "id", []byte(`{"text":"comment"}`)))
	importStart(t, s, list)
	noticeCheck(t, s.AppendLivePageStep("plan", importPage, 1, liveStep(1)))
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	importFinish(t, s, list, nil)
	n, _, err := s.ReadNote(ctx, "plan", importPage)
	noticeCheck(t, err)
	for key, want := range map[string]int{"notes/" + n.ID: 1, importPage: 0} {
		if page, ok, err := s.LoadLivePage("plan", key); err != nil || ok != (want == 1) || len(page.Steps) != want {
			t.Fatal(key, page, ok, err)
		}
		if comments, err := s.ListLivePageComments("plan", key); err != nil || len(comments) != want {
			t.Fatal(key, comments, err)
		}
	}
	if path, again, err := s.CarryLivePage(ctx, n.NoteRef); err != nil || again || path != importPage {
		t.Fatal(path, again, err)
	}
}

func TestPostgresImportRace(t *testing.T) {
	for _, first := range []string{"live", "switch", "claim", "begin", "save", "combine"} {
		t.Run(first, func(t *testing.T) {
			s := postgresTicketStore(t)
			ctx := t.Context()
			list := importList(moveItem(importPage, "saved"))
			queueImportRun(t, s)
			begin := func(ctx context.Context) error { return s.BeginNotebookImport(ctx, "plan", "Plan", list) }
			var claim AttemptClaim
			run := func(ctx context.Context) error { var err error; claim, err = claimImportRun(ctx, s); return err }
			if first == "combine" {
				_, err := s.db.Exec(`UPDATE factory_jobs SET request_json=jsonb_set(request_json::jsonb,'{combine}','{}')::text`)
				noticeCheck(t, err)
				if err := begin(ctx); err == nil || err.Error() != projectsfolder.MoveUnfinished {
					t.Fatal(err)
				}
				return
			}
			if first == "claim" {
				gate := pauseNotes(t, s, "AFTER UPDATE ON factory_jobs", "NEW.status='running'")
				a := gate.mustPause(run)
				b := gate.start(2, begin)
				gate.open()
				noticeCheck(t, <-a)
				if err := <-b; err == nil || !strings.Contains(err.Error(), "agent") {
					t.Fatal(err)
				}
				noticeCheck(t, s.GuardWorkerWrite(ctx, "plan", func() {}))
				return
			}
			save := func(ctx context.Context) error { return s.GuardWorkerWrite(ctx, "plan", func() {}) }
			if first == "begin" {
				gate := pauseNotes(t, s, "AFTER INSERT ON factory_notebook_homes", "true")
				a := gate.mustPause(begin)
				b := gate.start(2, save)
				c := gate.start(3, run)
				gate.open()
				noticeCheck(t, <-a)
				wantError(t, <-b, ErrNotebookNotOnWorker)
				wantError(t, <-c, ErrNoQueuedJobs)
				return
			}
			if first == "save" {
				s.db.SetMaxOpenConns(4)
				var begun chan error
				noticeCheck(t, s.GuardWorkerWrite(ctx, "plan", func() {
					gate := notePause{t: t, store: s}
					noticeCheck(t, s.db.QueryRow(`SELECT pid FROM pg_locks WHERE relation='factory_notebook_homes'::regclass AND mode='ShareLock' AND granted`).Scan(&gate.pid))
					begun = gate.mustPause(begin)
				}))
				noticeCheck(t, <-begun)
				return
			}
			noticeCheck(t, s.SaveLivePageState("plan", importPage, 0, []byte(`{}`)))
			noticeCheck(t, begin(ctx))
			noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
			noticeCheck(t, s.FreezeNotebookImport(ctx, "plan"))
			wantError(t, run(ctx), ErrNoQueuedJobs)
			step := func(context.Context) error { return s.AppendLivePageStep("plan", importPage, 1, liveStep(1)) }
			finish := func(ctx context.Context) error { return s.SwitchNotebookImport(ctx, "plan", list, nil) }
			want := 0
			if first == "live" {
				gate := pauseNotes(t, s, "AFTER INSERT ON factory_live_page_steps", "NEW.page='pages/plan.md'")
				a := gate.mustPause(step)
				b := gate.start(2, finish)
				gate.open()
				noticeCheck(t, <-a)
				noticeCheck(t, <-b)
				want = 1
			} else {
				gate := pauseNotes(t, s, "AFTER UPDATE ON factory_notebook_homes", "NEW.home='database'")
				a := gate.mustPause(finish)
				b := gate.start(2, step)
				c := gate.start(3, run)
				d := gate.start(4, save)
				gate.open()
				noticeCheck(t, <-a)
				wantError(t, <-b, ErrNotebookNotOnWorker)
				noticeCheck(t, <-c)
				wantError(t, <-d, ErrNotebookNotOnWorker)
				if !claim.WorkingNotes {
					t.Fatal("claim used folder")
				}
			}
			id, err := s.MovedNote(ctx, "plan", importPage)
			noticeCheck(t, err)
			if page, ok, err := s.LoadLivePage("plan", "notes/"+id); err != nil || !ok || len(page.Steps) != want {
				t.Fatal(page, ok, err)
			}
			if _, ok, err := s.LoadLivePage("plan", importPage); err != nil || ok {
				t.Fatal(ok, err)
			}
		})
	}
}

// Nothing can take a notebook out of the database, so typing in it waits for no other change of the notebook.
func TestPostgresImportTyping(t *testing.T) {
	s := postgresTicketStore(t)
	s.db.SetMaxOpenConns(4)
	ctx := t.Context()
	list := importList(moveItem(importPage, "first"))
	importStart(t, s, list)
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	importFinish(t, s, list, nil)
	id, err := s.NoteID(ctx, "plan", importPage)
	noticeCheck(t, err)
	tx, err := s.db.BeginTx(ctx, nil)
	noticeCheck(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `LOCK TABLE factory_notebook_homes IN SHARE ROW EXCLUSIVE MODE`)
	noticeCheck(t, err)
	_, err = tx.ExecContext(ctx, `SELECT FROM factory_notebook_homes WHERE notebook='plan' FOR UPDATE`)
	noticeCheck(t, err)
	noticeCheck(t, s.SaveLivePageState("plan", "notes/"+id, 0, []byte(`{}`)))
	noticeCheck(t, s.AppendLivePageStep("plan", "notes/"+id, 1, liveStep(1)))
	wantError(t, s.SaveLivePageState("plan", "notes/gone", 1, []byte(`{}`)), ErrNotebookNotInDatabase)
	wantError(t, s.SaveLivePageComment("plan", "notes/gone", "late", []byte(`{"text":"lost"}`)), ErrNotebookNotInDatabase)
}
