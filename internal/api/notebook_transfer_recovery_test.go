package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

type lostSwitch struct{ restjobs.NoteStore }

func (s lostSwitch) SwitchNotebookImport(ctx context.Context, name string, list projectsfolder.MoveList, keys map[int]string) error {
	if err := s.NoteStore.SwitchNotebookImport(ctx, name, list, keys); err != nil {
		return err
	}
	return s.NoteStore.SwitchNotebookImport(ctx, name, list, keys)
}
func TestPostgresNotebookTransferLostSwitch(t *testing.T) {
	x := newTransfer(t)
	x.handler.notes = lostSwitch{x.store}
	x.run("", "database", "")
	_, err := x.store.CreateNote(t.Context(), "plan", "pages/new.md", "after", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	x.check(err)
	x.run("/undo", "database", moveUndoRefused)
	x.saved("pages/new.md", "after")
}

type lostUndo struct{ restjobs.NoteStore }

func (s lostUndo) UndoNotebookImport(ctx context.Context, name string) ([]string, error) {
	if _, err := s.NoteStore.UndoNotebookImport(ctx, name); err != nil {
		return nil, err
	}
	return nil, errors.New("connection lost")
}

func TestPostgresNotebookTransferLostUndo(t *testing.T) {
	x := newTransfer(t)
	x.write("sources/menu.txt", "lunch")
	x.handler.notes = lostUndo{x.store}
	x.run("", "database", "")
	x.run("/undo", "folder", "")
	x.handler.notebooks.mu.Lock()
	retry := x.handler.notebooks.retry
	x.handler.notebooks.mu.Unlock()
	if retry == nil {
		t.Fatal("nothing will clean up after the undo")
	}
	retry.Stop()
	x.handler.recoverTransfers()
	x.run("", "database", "")
}

// endsMove lets a move end while a status request reads the home.
type endsMove struct {
	restjobs.NoteStore
	end func()
}

func (s endsMove) NotebookHomes(ctx context.Context, only ...string) ([]restjobs.NotebookHome, error) {
	homes, err := s.NoteStore.NotebookHomes(ctx, only...)
	s.end()
	return homes, err
}

func TestPostgresNotebookTransferStatusDuringUndo(t *testing.T) {
	x := newTransfer(t)
	x.run("", "database", "")
	x.handler.notebooks.setTransfer("plan", transferStatus{State: "undoing"})
	x.handler.notes = endsMove{x.store, func() { x.handler.notebooks.setTransfer("plan", transferStatus{State: "folder"}) }}
	if body := x.want(200, "", "GET", transferPath, ""); !strings.Contains(body, `"state":"undoing"`) {
		t.Fatalf("the old home is shown as the end of the undo: %s", body)
	}
}

type refusedUndo struct{ restjobs.NoteStore }

func (refusedUndo) UndoNotebookImport(context.Context, string) ([]string, error) {
	return nil, errors.New("connection refused")
}

func TestPostgresNotebookTransferFailedUndo(t *testing.T) {
	x := newTransfer(t)
	x.handler.notes = refusedUndo{x.store}
	x.run("", "database", "")
	x.run("/undo", "database", moveStopped)
	x.handler.notebooks.mu.Lock()
	retry := x.handler.notebooks.retry
	x.handler.notebooks.mu.Unlock()
	if retry == nil {
		t.Fatal("an undo that the database finishes later is never cleaned up")
	}
	retry.Stop()
	x.handler.recoverTransfers()
	x.handler.notes = x.store
	x.run("/undo", "folder", "")
}

// The database finishes the undo only after Factory looked for it.
func TestPostgresNotebookTransferLateUndo(t *testing.T) {
	x := newTransfer(t)
	x.write("sources/menu.txt", "lunch")
	x.run("", "database", "")
	x.handler.notes = refusedUndo{x.store}
	x.run("/undo", "database", moveStopped)
	cleanup := func() {
		t.Helper()
		n := x.handler.notebooks
		n.mu.Lock()
		retry := n.retry
		n.retry = nil
		n.mu.Unlock()
		if retry == nil {
			t.Fatal("no cleanup is planned")
		}
		retry.Stop()
		x.handler.recoverTransfers()
	}
	cleanup()
	_, err := x.store.UndoNotebookImport(t.Context(), "plan")
	x.check(err)
	x.run("", "folder", moveStopped)
	cleanup()
	x.run("", "database", "")
}

func TestPostgresNotebookTransferSkippedVersions(t *testing.T) {
	x := newTransfer(t)
	x.alter = func(page *projectsfolder.MoveList) {
		if page.Head != "" && len(page.Items) > 0 {
			page.Skipped = append(page.Skipped, page.Head+":pages/old.md")
		}
	}
	x.want(202, "", "POST", transferPath, "")
	x.handler.notebooks.move.Lock()
	x.handler.notebooks.move.Unlock()
	if body := x.want(200, "", "GET", transferPath, ""); !strings.Contains(body, `"state":"database"`) || !strings.Contains(body, `"skipped":1`) {
		t.Fatal(body)
	}
}

type moveFiles struct {
	filestore.Store
	reads   int
	failAt  int
	offline bool
}

func (f *moveFiles) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	f.reads++
	if f.reads == f.failAt {
		return io.NopCloser(strings.NewReader("wrong")), nil
	}
	return f.Store.Get(ctx, key)
}
func (f *moveFiles) Delete(ctx context.Context, key string) error {
	if f.offline {
		return errors.New("offline")
	}
	return f.Store.Delete(ctx, key)
}
func TestPostgresNotebookTransferFileFailure(t *testing.T) {
	for _, at := range []int{1, 2} {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			x := newTransfer(t)
			x.write("sources/menu.txt", "lunch")
			files := &moveFiles{Store: x.handler.config.FileStore, failAt: at, offline: true}
			x.handler.config.FileStore = files
			x.run("", "folder", moveFileError)
			x.check(x.store.GuardWorkerWrite(t.Context(), "plan", func() {}))
			var key string
			x.check(x.db.QueryRow(`SELECT object_key FROM factory_note_files`).Scan(&key))
			files.offline = false
			x.handler.recoverTransfers()
			if _, err := files.Get(t.Context(), key); err == nil {
				t.Fatal("orphaned object")
			}
			names, err := x.store.UnfinishedNotebookImports(t.Context())
			x.check(err)
			if len(names) != 0 {
				t.Fatal(names)
			}
		})
	}
}
func TestPostgresNotebookTransferRestart(t *testing.T) {
	for _, step := range []string{"begin", "reserve", "put", "batch", "freeze", "switch", "undo"} {
		t.Run(step, func(t *testing.T) {
			x := newTransfer(t)
			ctx := t.Context()
			files := x.handler.config.FileStore
			body := []byte("hello")
			key := filestore.NewKey()
			item := projectsfolder.MoveItem{Path: "sources/file.txt", SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Size: len(body)}
			list := projectsfolder.MoveList{Head: strings.Repeat("a", 40), Items: []projectsfolder.MoveItem{item}}
			keys := map[int]string{0: key}
			x.check(x.store.BeginNotebookImport(ctx, "plan", "Plan", list))
			if step != "begin" {
				x.check(x.store.ReserveImportFile(ctx, "plan", key, item))
			}
			if step != "begin" && step != "reserve" {
				x.check(files.Put(ctx, key, bytes.NewReader(body), int64(item.Size), item.SHA256))
			}
			switch step {
			case "undo", "switch", "freeze", "batch":
				x.check(x.store.ImportNotebookBatch(ctx, "plan", list, 0, keys))
			}
			switch step {
			case "undo", "switch", "freeze":
				x.check(x.store.FreezeNotebookImport(ctx, "plan"))
			}
			if step == "switch" || step == "undo" {
				x.check(x.store.SwitchNotebookImport(ctx, "plan", list, keys))
			}
			if step == "undo" {
				_, err := x.store.UndoNotebookImport(ctx, "plan")
				x.check(err)
			}
			h, err := New(x.store, x.handler.key, x.handler.config)
			x.check(err)
			names, err := h.notes.UnfinishedNotebookImports(ctx)
			x.check(err)
			if len(names) != 0 {
				t.Fatal(names)
			}
			if step == "switch" {
				data, err := h.readNoteFile(ctx, "plan", restjobs.NoteSource, "file.txt")
				x.check(err)
				if string(data) != "hello" {
					t.Fatal(string(data))
				}
				return
			}
			x.check(h.notes.GuardWorkerWrite(ctx, "plan", func() {}))
			if _, err := files.Get(ctx, key); err == nil {
				t.Fatal("orphaned file")
			}
		})
	}
}

func TestPostgresNotebookTransferBusy(t *testing.T) {
	x := newTransfer(t)
	ctx := t.Context()
	h := x.handler
	storage := h.config.FileStore
	h.config.FileStore = nil
	x.run("", "folder", moveStorage)
	h.config.FileStore = storage
	id := noteUploadID{"plan", restjobs.NoteSource, "alice", "one"}
	_, err := h.noteUploads.piece(id, notePieceInput{File: "a.txt", Data: []byte("a")})
	x.check(err)
	x.run("", "folder", projectsfolder.MoveUnfinished)
	_, err = h.noteUploads.piece(id, notePieceInput{Abort: true})
	x.check(err)
	d := restjobs.LiveDelegation{Notebook: "plan", Page: welcomePath, ID: "a", JobID: "b", Status: "queued", Delegation: []byte(`{}`)}
	x.check(x.store.SaveLiveDelegation(d))
	x.run("", "folder", projectsfolder.MoveUnfinished)
	d.Status = "done"
	x.check(x.store.SaveLiveDelegation(d))
	x.run("", "database", "")
	records, err := x.store.ListLiveDelegations()
	x.check(err)
	if len(records) != 1 || records[0].Status != "done" {
		t.Fatal(records)
	}
	x.run("/undo", "folder", "")
	x.check(x.store.GuardWorkerWrite(ctx, "plan", func() {}))
}

func TestPostgresNotebookTransferLateHandIn(t *testing.T) {
	x := newHandInTest(t)
	claim, _ := x.run()
	file := note("decision.md", "# Decision")
	patience := handInPatience
	handInPatience = 0
	defer func() { handInPatience = patience }()
	x.h.keepNotebooksIn(x.store)
	ctx := t.Context()
	list := projectsfolder.MoveList{Head: strings.Repeat("a", 40)}
	if err := x.store.BeginNotebookImport(ctx, "plan", "Plan", list); err != nil {
		t.Fatal(err)
	}
	if code, _ := x.finish(claim, "succeeded", file); code != 503 {
		t.Fatalf("finish during copy: %d", code)
	}
	if err := x.store.FreezeNotebookImport(ctx, "plan"); err != nil {
		t.Fatal(err)
	}
	if err := x.store.SwitchNotebookImport(ctx, "plan", list, nil); err != nil {
		t.Fatal(err)
	}
	if answer := x.finished(claim, file); !strings.Contains(answer, "Decision") {
		t.Fatal(answer)
	}
	notes, err := x.store.ListNotes(ctx, "plan")
	if err != nil || len(notes) != 1 {
		t.Fatal(notes, err)
	}
}
