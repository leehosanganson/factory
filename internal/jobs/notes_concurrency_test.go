package restjobs

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// These tests stop one change in the middle of its transaction, start a second one beside it, and let the first go on
// only when the second waits for it or is done. So each run takes the same order.

type notePause struct {
	t     *testing.T
	store *PostgresStore
	gate  *sql.Conn
	pid   int
}

// pauseNotes stops every change at the rows that the trigger names, such as "AFTER INSERT ON factory_notes", until open.
func pauseNotes(t *testing.T, store *PostgresStore, trigger, when string) *notePause {
	t.Helper()
	store.db.SetMaxOpenConns(6)
	// The name sorts after those of the foreign keys, so that their checks are done when the change stops.
	for _, statement := range []string{
		`CREATE FUNCTION note_pause() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock_shared(hashtext(TG_TABLE_SCHEMA)); RETURN NULL; END $$`,
		`CREATE TRIGGER zz_pause ` + trigger + ` FOR EACH ROW WHEN (` + when + `) EXECUTE FUNCTION note_pause()`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	gate, err := store.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gate.Close() })
	pause := &notePause{t: t, store: store, gate: gate}
	if err := gate.QueryRowContext(t.Context(), `SELECT pg_backend_pid() FROM pg_advisory_lock(hashtext(current_schema()))`).Scan(&pause.pid); err != nil {
		t.Fatal(err)
	}
	return pause
}

func (p *notePause) open() {
	p.t.Helper()
	if _, err := p.gate.ExecContext(p.t.Context(), `SELECT pg_advisory_unlock(hashtext(current_schema()))`); err != nil {
		p.t.Fatal(err)
	}
}

// start runs a change and returns when it waits for a lock or is done. Waiting is how many changes then wait for
// the gate or for each other, with this one.
func (p *notePause) start(waiting int, change func(context.Context) error) (done chan error) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), 30*time.Second)
	p.t.Cleanup(cancel)
	done = make(chan error, 1)
	go func() { done <- change(ctx) }()
	for {
		var found int
		if err := p.store.db.QueryRowContext(ctx, `WITH RECURSIVE held(pid) AS (SELECT $1::int UNION SELECT a.pid FROM pg_stat_activity a JOIN held h ON h.pid=ANY(pg_blocking_pids(a.pid))) SELECT count(*)-1 FROM held`, p.pid).Scan(&found); err != nil {
			p.t.Fatal(err)
		}
		if found >= waiting || len(done) > 0 {
			return done
		}
		time.Sleep(time.Millisecond)
	}
}

func (p *notePause) mustPause(change func(context.Context) error) chan error {
	p.t.Helper()
	done := p.start(1, change)
	if len(done) > 0 {
		p.t.Fatalf("the change did not stop: %v", <-done)
	}
	return done
}

func beginPicture(t *testing.T, store *PostgresStore, notebook, key, name string) {
	t.Helper()
	if err := store.BeginNoteFile(t.Context(), NoteFile{Key: key, Notebook: notebook, Kind: NotePicture, Name: name}); err != nil {
		t.Fatal(err)
	}
}

func readyKeys(t *testing.T, store *PostgresStore) []string {
	t.Helper()
	files, err := store.ReadyNoteFiles(t.Context(), "plan")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, file := range files {
		keys = append(keys, file.Key)
	}
	return keys
}

// cleanUp does what the cleanup will: retire the files whose time is over, and forget them once their bytes are gone.
func cleanUp(ctx context.Context, store *PostgresStore) ([]string, error) {
	keys, err := store.ExpiredNoteFiles(ctx, time.Now().Add(NoteFileKeep+time.Hour))
	for _, key := range keys {
		if err == nil {
			err = store.ForgetNoteFile(ctx, key)
		}
	}
	return keys, err
}

func TestPostgresNoteFileCleanupDuringPublish(t *testing.T) {
	store := postgresTicketStore(t)
	note := noteWithPicture(t, store)
	if _, err := store.SaveNote(t.Context(), note.NoteRef, "![](late.png)", note.Hash, byYou); err != nil {
		t.Fatal(err)
	}
	beginPicture(t, store, "plan", "late", "late.png")
	pause := pauseNotes(t, store, `AFTER INSERT ON factory_note_version_files`, `true`)
	publish := pause.mustPause(func(ctx context.Context) error { return store.PublishNoteFile(ctx, "late") })
	var removed []string
	cleanup := pause.start(2, func(ctx context.Context) (err error) { removed, err = cleanUp(ctx, store); return err })
	pause.open()
	if err := <-publish; err != nil {
		t.Fatal(err)
	}
	if err := <-cleanup; err != nil || len(removed) != 0 {
		t.Fatal(removed, err)
	}
	if got := readyKeys(t, store); !slices.Equal(got, []string{"shown", "late"}) {
		t.Fatal(got)
	}
}

func TestPostgresNoteFilePublishDuringCleanup(t *testing.T) {
	store := postgresTicketStore(t)
	noteWithPicture(t, store)
	beginPicture(t, store, "plan", "late", "late.png")
	pause := pauseNotes(t, store, `AFTER UPDATE ON factory_note_files`, `NEW.state='deleted'`)
	var removed []string
	cleanup := pause.mustPause(func(ctx context.Context) (err error) { removed, err = cleanUp(ctx, store); return err })
	publish := pause.start(2, func(ctx context.Context) error { return store.PublishNoteFile(ctx, "late") })
	pause.open()
	if err := <-cleanup; err != nil || !slices.Equal(removed, []string{"late"}) {
		t.Fatal(removed, err)
	}
	wantError(t, <-publish, errFileState)
	if got := readyKeys(t, store); !slices.Equal(got, []string{"shown"}) {
		t.Fatal(got)
	}
}

// Without the notebook's lock the cleanup does not see the picture that the save is about to show, and its bytes go.
func TestPostgresNoteFileForgottenDuringSave(t *testing.T) {
	store := postgresTicketStore(t)
	note := noteWithPicture(t, store)
	pause := pauseNotes(t, store, `AFTER INSERT ON factory_note_version_files`, `true`)
	save := pause.mustPause(func(ctx context.Context) error {
		_, err := store.SaveNote(ctx, note.NoteRef, "![](a.png)", note.Hash, byYou)
		return err
	})
	var removed []string
	cleanup := pause.start(2, func(ctx context.Context) (err error) {
		if err := store.DeleteNoteFile(ctx, "plan", "shown"); err != nil {
			return err
		}
		if removed, err = cleanUp(ctx, store); err != nil {
			return err
		}
		return store.ForgetNoteFile(ctx, "shown")
	})
	pause.open()
	if err := <-save; err != nil {
		t.Fatal(err)
	}
	if err := <-cleanup; err != nil || len(removed) != 0 {
		t.Fatalf("cleanup removed %v: %v", removed, err)
	}
	// The version still has its picture.
	saved, _, err := store.ReadNote(t.Context(), "plan", note.Path)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err = store.SaveNote(t.Context(), note.NoteRef, "none", saved.Hash, byYou); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RestoreNote(t.Context(), note.NoteRef, 2, saved.Hash, byYou); err != nil {
		t.Fatal(err)
	}
	if got := readyKeys(t, store); !slices.Equal(got, []string{"shown"}) {
		t.Fatal(got)
	}
}

func TestPostgresNoteFileCleanupsTogether(t *testing.T) {
	store := postgresTicketStore(t)
	note := noteWithPicture(t, store)
	if err := store.CreateNotebook(t.Context(), "zoo", "Zoo"); err != nil {
		t.Fatal(err)
	}
	beginPicture(t, store, "plan", "k1", "1.png")
	beginPicture(t, store, "zoo", "k2", "2.png")
	pause := pauseNotes(t, store, `AFTER UPDATE ON factory_note_files`, `NEW.notebook='zoo'`)
	var removed [2][]string
	clean := func(i int) func(context.Context) error {
		return func(ctx context.Context) (err error) { removed[i], err = cleanUp(ctx, store); return err }
	}
	first := pause.mustPause(clean(0))
	// It holds the notebook it is at, and none it is done with: two cleanups can never each hold what the other needs.
	saved := pause.start(2, func(ctx context.Context) error {
		_, err := store.SaveNote(ctx, note.NoteRef, "go on", note.Hash, byYou)
		return err
	})
	if len(saved) == 0 {
		t.Error("a cleanup in one notebook holds up a save in another")
	} else if err := <-saved; err != nil {
		t.Fatal(err)
	}
	second := pause.start(2, clean(1))
	pause.open()
	for i, done := range []chan error{first, second} {
		if err := <-done; err != nil || !slices.Equal(removed[i], []string{"k1", "k2"}) {
			t.Errorf("cleanup %d: %v %v", i, removed[i], err)
		}
	}
	if keys, err := cleanUp(t.Context(), store); err != nil || len(keys) != 0 {
		t.Fatal(keys, err)
	}
}

func TestPostgresNoteLimitWithTwoCreates(t *testing.T) {
	store := postgresTicketStore(t)
	noteWithPicture(t, store)
	for i := 2; i < projectsfolder.MaxNotebookPages; i++ {
		if _, err := store.CreateNote(t.Context(), "plan", fmt.Sprintf("pages/%d.md", i), "", byYou); err != nil {
			t.Fatal(err)
		}
	}
	pause := pauseNotes(t, store, `AFTER INSERT ON factory_notes`, `true`)
	create := func(path string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := store.CreateNote(ctx, "plan", path, "", byYou)
			return err
		}
	}
	first := pause.mustPause(create("pages/x.md"))
	second := pause.start(2, create("pages/y.md"))
	pause.open()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	wantError(t, <-second, projectsfolder.ErrNotebookFull)
	if notes, err := store.ListNotes(t.Context(), "plan"); err != nil || len(notes) != projectsfolder.MaxNotebookPages {
		t.Fatal(len(notes), err)
	}
}

func TestPostgresNoteFileTwoPublishesOfOneName(t *testing.T) {
	store := postgresTicketStore(t)
	noteWithPicture(t, store)
	beginPicture(t, store, "plan", "k1", "b.png")
	beginPicture(t, store, "plan", "k2", "B.png") // the same file on some computers, which the index does not know
	pause := pauseNotes(t, store, `AFTER UPDATE ON factory_note_files`, `NEW.state='ready'`)
	first := pause.mustPause(func(ctx context.Context) error { return store.PublishNoteFile(ctx, "k1") })
	second := pause.start(2, func(ctx context.Context) error { return store.PublishNoteFile(ctx, "k2") })
	pause.open()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	wantError(t, <-second, ErrNoteFileExists)
	if got := readyKeys(t, store); !slices.Equal(got, []string{"shown", "k1"}) {
		t.Fatal(got)
	}
}
