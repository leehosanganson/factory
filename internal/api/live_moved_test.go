package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (s *noteServer) home(home, state string) {
	s.t.Helper()
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home=$1,state=$2,changed_us=$3 WHERE notebook='plan'`, home, state, time.Now().UnixMicro())
	s.check(err)
}

// folder is an editor of the notebook while it is still in a Worker's folder, with text in its page. home("database",
// "ready") is then the end of its move, and the copied note has the same text.
func (s *noteServer) folder(text string) (*liveHarness, restjobs.Note) {
	note := s.welcome(text)
	s.home("worker", "ready")
	s.worker.pages["plan"] = text
	x := s.editor()
	x.handler.live.ping = 20 * time.Millisecond
	s.t.Cleanup(serveNotebookWorker(x.handler, s.worker.answer))
	return x, note
}

func (s *noteServer) wantResync(stream *liveStream, reason string) {
	s.t.Helper()
	frame := stream.next()
	var event livepage.ResyncEvent
	decodeStrict(s.t, frame.data, &event)
	if frame.event != livepage.EventResync || event.Reason != reason || frame.id != "" || !stream.ended() {
		s.t.Fatalf("event %s %s, want a resync and the end", frame.event, frame.data)
	}
}

func (s *noteServer) wantNoSession(x *liveHarness, page string) {
	s.t.Helper()
	if x.handler.live.lookup("plan", page) != nil {
		s.t.Errorf("%s still has its session", page)
	}
}

// A move keeps everything that people wrote on the open page, and the tab opens it again at the same place.
func TestPostgresLiveMovedOpenTab(t *testing.T) {
	s := newMixedNoteServer(t)
	x, note := s.folder("abc")
	a := x.open("alice")
	stream := x.streamFor("alice", a)
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	stepsOf(t, stream.next())
	comment := x.postComment("alice", commentsPath, "c1", commentBody(a.Epoch, 1, 0, 3, "Why?"), http.StatusCreated)
	commentOf(t, stream.next())
	s.home("database", "ready")
	s.wantResync(stream, "moved")
	s.wantNoSession(x, welcomePath)
	s.saved(welcomePath, "abc!")
	status, data := x.step("alice", a, 1, "late", `[4,[0,"?"]]`)
	wantLiveError(t, status, data, 404, "not_found")
	b := x.open("alice")
	if b.Epoch != a.Epoch || b.Rev != 1 || b.Text != "abc!" || len(b.Comments) != 1 || b.Comments[0].ID != comment.ID {
		t.Fatalf("after the move: %+v", b)
	}
	// The step that the move refused is sent once more, as the tab does.
	x.mustStep("alice", b, 1, "late", `[4,[0,"?"]]`)
	x.save("alice", b, "save")
	s.saved(welcomePath, "abc!?")
	if kept, found, err := s.store.LoadLivePage("plan", welcomePath); err != nil || found {
		t.Fatalf("the old session is still kept: %+v %v", kept, err)
	}
	if x.handler.live.lookup("plan", liveNotePrefix+note.ID) == nil {
		t.Fatal("the note has no session")
	}
}

// Nobody has the page open, so only its own timers can bring the last words along.
func TestPostgresLiveMovedNobodyThere(t *testing.T) {
	s := newMixedNoteServer(t)
	x, _ := s.folder("abc")
	a := x.open("alice")
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	s.home("worker", "copying")
	x.clock.Advance(liveCheckpointIdle + liveDropAfter + time.Second)
	s.untouched("abc")
	status, _, data := x.send("alice", "GET", livePath, "", "")
	wantLiveError(t, status, data, 409, "notebook_busy")
	s.home("database", "ready")
	for range 4 {
		x.clock.Advance(liveDropAfter + time.Second)
	}
	s.saved(welcomePath, "abc!")
	s.wantNoSession(x, welcomePath)
	x.clock.mu.Lock()
	timers := len(x.clock.timers)
	x.clock.mu.Unlock()
	if timers != 0 {
		t.Errorf("%d timers are still waiting", timers)
	}
}

func (s *noteServer) untouched(want string) {
	s.t.Helper()
	s.worker.mu.Lock()
	defer s.worker.mu.Unlock()
	var text string
	s.check(s.db.QueryRow(`SELECT count(*)::text FROM factory_note_versions`).Scan(&text))
	if s.worker.pages["plan"] != want || text != "1" {
		s.t.Errorf("a page was saved while it was copied: %q, %s versions", s.worker.pages["plan"], text)
	}
}

// The server stopped with words not saved yet, and the notebook moved before anyone opened the page again.
func TestPostgresLiveMovedRestart(t *testing.T) {
	s := newMixedNoteServer(t)
	x, note := s.folder("abc")
	a := x.open("alice")
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	x.server.Close()
	s.home("database", "ready")
	_, err := s.store.SaveNote(t.Context(), note.NoteRef, "?abc", note.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	s.check(err)
	y := s.editor()
	b := y.open("admin")
	if b.Epoch != a.Epoch || b.Text != "?abc!" {
		t.Fatalf("after the restart: %+v", b)
	}
	y.clock.Advance(liveCheckpointIdle + time.Second)
	s.saved(welcomePath, "?abc!")
}

// The note is gone when the move is noticed. The words stay in the store, and nothing tries to save for ever.
func TestPostgresLiveMovedNoteRemoved(t *testing.T) {
	s := newMixedNoteServer(t)
	x, note := s.folder("abc")
	a := x.open("alice")
	stream := x.streamFor("alice", a)
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	stepsOf(t, stream.next())
	_, err := s.db.Exec(`UPDATE factory_notes SET deleted_us=1 WHERE id=$1`, note.ID)
	s.check(err)
	s.home("database", "ready")
	s.wantResync(stream, "moved")
	s.wantNoSession(x, welcomePath)
	if kept, found, err := s.store.LoadLivePage("plan", welcomePath); err != nil || !found || len(kept.Steps) != 1 {
		t.Fatalf("the words are not kept: %t %v", found, err)
	}
}

// After the move another note took the page's name. What the page kept goes to its own note, and the other starts empty.
func TestPostgresLiveMovedNameTaken(t *testing.T) {
	for _, test := range []struct {
		name                     string
		removed, nobody, newName bool
	}{{name: "the old name is opened first"}, {name: "the new name is opened first", newName: true}, {name: "nobody opens them", nobody: true}, {name: "the note was removed", removed: true}} {
		t.Run(test.name, func(t *testing.T) {
			s := newMixedNoteServer(t)
			x, note := s.folder("abc")
			a := x.open("alice")
			x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
			comment := x.postComment("alice", commentsPath, "c1", commentBody(a.Epoch, 1, 0, 3, "Why?"), http.StatusCreated)
			s.home("database", "ready")
			if test.removed {
				s.check(s.store.RemoveNote(t.Context(), note.NoteRef, note.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
			} else {
				s.rename("welcome.md", "next.md")
			}
			_, err := s.store.CreateNote(t.Context(), "plan", welcomePath, "abc", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
			s.check(err)
			own := func() {
				status, _, data := x.send("alice", "GET", planPages+"/next.md/live", "", "")
				var b livepage.Snapshot
				if s.check(json.Unmarshal(data, &b)); status != 200 || b.Epoch != a.Epoch || b.Text != "abc!" || len(b.Comments) != 1 || b.Comments[0].ID != comment.ID {
					t.Errorf("the note itself: %d %s", status, data)
				}
			}
			if test.newName {
				own()
			}
			if test.nobody {
				for range 6 {
					x.clock.Advance(liveCheckpointIdle + time.Second)
				}
				s.saved("pages/next.md", "abc!")
				s.saved(welcomePath, "abc")
				s.wantNoSession(x, welcomePath)
			}
			if b := x.open("bob"); b.Epoch == a.Epoch || b.Text != "abc" || len(b.Comments) != 0 {
				t.Errorf("the other note got what the page kept: %+v", b)
			}
			if !test.removed {
				own()
			} else if kept, found, err := s.store.LoadLivePage("plan", welcomePath); err != nil || !found || len(kept.Steps) != 1 {
				t.Errorf("the words are not kept: %t %v", found, err)
			}
		})
	}
}

// Once its notebook is in the database, the store keeps nothing more under the folder's name, whoever asks: it would be
// answered with success and never be seen again. A write that meets the switch waits for it.
func TestPostgresLiveMovedRetiredKey(t *testing.T) {
	s := newMixedNoteServer(t)
	x, _ := s.folder("abc")
	a := x.open("alice")
	comment := x.postComment("alice", commentsPath, "c1", commentBody(a.Epoch, 0, 0, 3, "Why?"), http.StatusCreated)
	writes := map[string]func() error{
		"step":            func() error { return s.store.AppendLivePageStep("plan", welcomePath, 1, json.RawMessage(`{}`)) },
		"state":           func() error { return s.store.SaveLivePageState("plan", welcomePath, 0, json.RawMessage(`{}`)) },
		"comment":         func() error { return s.store.SaveLivePageComment("plan", welcomePath, "pc-9", json.RawMessage(`{}`)) },
		"deleted comment": func() error { return s.store.DeleteLivePageComment("plan", welcomePath, comment.ID) },
	}
	tx, err := s.db.Begin()
	s.check(err)
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE factory_notebook_homes SET home='database',state='ready',changed_us=$1 WHERE notebook='plan'`, time.Now().UnixMicro())
	s.check(err)
	meets := make(chan error, 1)
	go func() { meets <- writes["comment"]() }()
	select {
	case err := <-meets:
		t.Errorf("a comment did not wait for the switch: %v", err)
		meets <- err
	case <-time.After(300 * time.Millisecond):
	}
	s.check(tx.Commit())
	if err := <-meets; err == nil {
		t.Error("a comment that met the switch was accepted")
	}
	for name, write := range writes {
		if write() == nil {
			t.Errorf("before the carry: a %s was accepted", name)
		}
	}
	if b := x.open("alice"); b.Epoch != a.Epoch || len(b.Comments) != 1 {
		t.Fatalf("after the move: %+v", b)
	}
	for name, write := range writes {
		if write() == nil {
			t.Errorf("after the carry: a %s was accepted", name)
		}
	}
}

// A tab that only reads hears of a new name, or that the note is gone, without typing.
func TestPostgresLiveNoteRenamedAndRemoved(t *testing.T) {
	s := newMixedNoteServer(t)
	note := s.welcome("abc")
	x := s.editor()
	x.handler.live.ping = 20 * time.Millisecond
	a := x.open("alice")
	stream := x.streamFor("alice", a)
	s.rename("welcome.md", "next.md")
	s.wantResync(stream, "moved")
	status, _, data := x.send("alice", "GET", livePath, "", "")
	wantLiveError(t, status, data, 404, "not_found")
	status, _, data = x.send("alice", "GET", planPages+"/next.md/live", "", "")
	var b livepage.Snapshot
	if s.check(json.Unmarshal(data, &b)); status != 200 || b.Epoch != a.Epoch {
		t.Fatalf("renamed: %d %s", status, data)
	}
	s.rename("next.md", "welcome.md")
	b = x.open("alice")
	stream = x.streamFor("alice", b)
	s.check(s.store.RemoveNote(t.Context(), note.NoteRef, note.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
	s.wantResync(stream, "moved")
}

// failingHomes is a database that cannot say where a notebook is while fail is set.
type failingHomes struct {
	restjobs.NoteStore
	fail   atomic.Bool
	failed atomic.Int32
}

func (f *failingHomes) NotebookHomes(ctx context.Context, only ...string) ([]restjobs.NotebookHome, error) {
	if f.fail.Load() {
		f.failed.Add(1)
		return nil, errors.New("offline")
	}
	return f.NoteStore.NotebookHomes(ctx, only...)
}

// While the database cannot say where the note is, the page stays open.
func TestPostgresLiveMovedUnknown(t *testing.T) {
	s := newMixedNoteServer(t)
	s.welcome("abc")
	x := s.editor()
	x.handler.live.ping = 20 * time.Millisecond
	notes := &failingHomes{NoteStore: s.store}
	x.handler.keepNotebooksIn(notes)
	stream := x.streamFor("alice", x.open("alice"))
	notes.fail.Store(true)
	for deadline := time.Now().Add(5 * time.Second); notes.failed.Load() < 3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stream never asks where the note is")
		}
	}
	for range 3 {
		if frame, ok := stream.nextAny(); !ok || frame.event == livepage.EventResync {
			t.Fatalf("the page was closed: %t %s", ok, frame.event)
		}
	}
}
