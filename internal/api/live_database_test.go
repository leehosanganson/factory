package restapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const welcomePath = "pages/welcome.md"

func (s *noteServer) editor() *liveHarness {
	x := newLiveHarness(s.t, "")
	x.handler.keepNotebooksIn(s.store)
	x.handler.live.store = s.store
	return x
}

func (s *noteServer) welcome(text string) restjobs.Note {
	n, err := s.store.CreateNote(s.t.Context(), "plan", welcomePath, text, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	s.check(err)
	return n
}

func (s *noteServer) saved(path, want string) {
	s.t.Helper()
	_, got, err := s.store.ReadNote(s.t.Context(), "plan", path)
	s.check(err)
	if got != want {
		s.t.Fatalf("%s: saved %.100q, want %.100q", path, got, want)
	}
}

func TestPostgresLiveDatabaseTogether(t *testing.T) {
	s := newNoteServer(t)
	s.welcome("abc")
	x := s.editor()
	x.handler.config.People = []Person{{ID: "alice", Name: "Alice"}}
	a, b := x.open("alice"), x.open("admin")
	x.mustStep("alice", a, 0, "alice-1", `[3,[0,"!"]]`)
	status, data := x.step("admin", b, 0, "admin-1", `[[0,"?"],3]`)
	wantLiveError(t, status, data, 409, "stale_rev")
	x.mustStep("admin", b, 1, "admin-2", `[[0,"?"],4]`)
	x.save("alice", a, "both")
	s.saved(welcomePath, "?abc!")
	status, _, data = x.send("admin", "GET", agentPagePath+"/history", "", "")
	if status != 200 || !strings.Contains(string(data), "Alice and you") {
		t.Fatalf("history: %d %s", status, data)
	}
}

func TestPostgresLiveDatabaseConflict(t *testing.T) {
	s := newNoteServer(t)
	n := s.welcome("abc")
	x := s.editor()
	a := x.open("alice")
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	_, err := s.store.SaveNote(t.Context(), n.NoteRef, "?abc", n.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	s.check(err)
	x.save("alice", a, "merge")
	s.saved(welcomePath, "?abc!")
}

func TestPostgresLiveDatabaseRestart(t *testing.T) {
	s := newNoteServer(t)
	s.welcome("")
	x := s.editor()
	a := x.open("alice")
	x.mustStep("alice", a, 0, "first", `[[0,"hello"]]`)
	s.saved(welcomePath, "")
	x.server.Close()
	y := s.editor()
	if b := y.open("admin"); b.Epoch != a.Epoch || b.Text != "hello" {
		t.Fatalf("after restart: %+v", b)
	}
	y.clock.Advance(liveCheckpointIdle + time.Second)
	s.saved(welcomePath, "hello")
}

func TestPostgresLiveDatabaseWait(t *testing.T) {
	s := newNoteServer(t)
	s.welcome("abc")
	x := s.editor()
	a := x.open("alice")
	x.streamFor("alice", a)
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	restored := make(chan struct{})
	failed := false
	x.handler.keepNotebooksIn(missingHomes{NoteStore: s.store, restored: restored, failed: func() { failed = true }})
	x.clock.Advance(liveCheckpointIdle + time.Second)
	if !failed {
		t.Fatal("save did not check the home")
	}
	s.saved(welcomePath, "abc")
	close(restored)
	x.clock.Advance(liveCheckpointIdle + time.Second)
	s.saved(welcomePath, "abc!")
}

func TestPostgresLiveDatabaseAccess(t *testing.T) {
	s := newNoteServer(t)
	s.welcome("abc")
	x := newAccessHarness(t)
	x.handler.keepNotebooksIn(s.store)
	x.handler.live.ping = 20 * time.Millisecond
	bob := x.open("bob")
	stream := x.streamFor("bob", bob)
	x.limit("alice")
	stream.wantEndWithout("secret")
	x.refused("bob", bob)
}

func TestPostgresLiveDatabaseRestore(t *testing.T) {
	s := newNoteServer(t)
	s.welcome("abc")
	x := s.editor()
	a := x.open("alice")
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	restore := func(base string, want int) {
		status, _, data := x.send("admin", "POST", agentPagePath+"/history/"+noteVersionID(1)+"/restore", "", `{"base_hash":"`+textHash(base)+`"}`)
		if status != want {
			t.Fatalf("restore: %d %s", status, data)
		}
	}
	restore("abc", 409)
	s.saved(welcomePath, "abc!")
	stream := x.streamFor("admin", x.open("admin"))
	restore("abc!", 200)
	stepsOf(t, stream.next())
	if event := savedOf(t, stream.next()); event.Rev != 2 {
		t.Fatalf("restore: %+v", event)
	}
	s.saved(welcomePath, "abc")
	if status, _, data := x.send("admin", "PUT", agentPagePath, "", saveBody("plain", textHash("abc"))); status != 200 {
		t.Fatalf("plain save: %d %s", status, data)
	}
	if b := x.open("alice"); b.Text != "plain" {
		t.Fatalf("after save: %+v", b)
	}
}

func TestPostgresLiveDatabaseIdentity(t *testing.T) {
	s := newNoteServer(t)
	n := s.welcome("abc")
	x := s.editor()
	a := x.open("alice")
	x.mustStep("alice", a, 0, "first", `[3,[0,"!"]]`)
	s.rename("welcome.md", "next.md")
	if status, _, data := x.send("admin", "GET", planPages+"/next.md/live", "", ""); status != 200 || !strings.Contains(string(data), a.Epoch) {
		t.Fatalf("renamed: %d %s", status, data)
	}
	s.welcome("new")
	x.clock.Advance(liveCheckpointIdle + time.Second)
	s.saved("pages/next.md", "abc!")
	b := x.open("admin")
	if b.Epoch == a.Epoch || b.Text != "new" {
		t.Fatal("replacement inherited edits")
	}
	s.check(s.store.RemoveNote(t.Context(), n.NoteRef, textHash("abc!"), restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
	x.mustStep("admin", b, 0, "removed", `[3,[0,"!"]]`)
	replacement, _, err := s.store.ReadNote(t.Context(), "plan", welcomePath)
	s.check(err)
	s.check(s.store.RemoveNote(t.Context(), replacement.NoteRef, textHash("new"), restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
	s.welcome("another")
	x.clock.Advance(liveCheckpointIdle + time.Second)
	s.saved(welcomePath, "another")
	x.clock.Advance(liveDropAfter + time.Second)
	if x.handler.live.lookup("plan", liveNotePrefix+replacement.ID) != nil {
		t.Fatal("deleted page is still retrying saves")
	}
	if status, _, _ := x.send("admin", "GET", planPages+"/next.md/live", "", ""); status != 404 {
		t.Fatalf("removed: %d", status)
	}
	if _, _, err := s.store.ReadNote(t.Context(), "plan", "pages/next.md"); !errors.Is(err, projectsfolder.ErrPageNotFound) {
		t.Fatalf("removed note: %v", err)
	}
}

func TestPostgresLiveDatabaseSize(t *testing.T) {
	s := newNoteServer(t)
	const size = projectsfolder.MaxPageBytes
	text := strings.Repeat("x", size-1)
	s.welcome(text)
	x := s.editor()
	a := x.open("alice")
	x.mustStep("alice", a, 0, "first", fmt.Sprintf(`[%d,[0,"!"]]`, size-1))
	status, data := x.step("alice", a, 1, "second", fmt.Sprintf(`[%d,[0,"!"]]`, size))
	wantLiveError(t, status, data, 413, "page_too_large")
	x.save("alice", a, "full")
	s.saved(welcomePath, text+"!")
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

func TestPostgresLiveNoteRenamedAndRemoved(t *testing.T) {
	s := newNoteServer(t)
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
