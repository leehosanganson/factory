package restapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Run another server's operation after the first server has read its routing answer.
type afterLookup struct {
	restjobs.NoteStore
	after func()
	calls int
}

func (s *afterLookup) NotebookHomes(ctx context.Context, only ...string) ([]restjobs.NotebookHome, error) {
	homes, err := s.NoteStore.NotebookHomes(ctx, only...)
	s.calls++
	if s.calls == 1 && err == nil {
		s.after()
	}
	return homes, err
}

func TestPostgresSwitchDuringWorkerWrite(t *testing.T) {
	for _, operation := range []string{"editor", "agent", "save", "restore"} {
		t.Run(operation, func(t *testing.T) {
			s := newMixedNoteServer(t)
			x := newFolderLiveHarness(t, "abc")
			if operation == "editor" {
				open := x.open("admin")
				x.mustStep("admin", open, 0, "first", `[3,[0,"d"]]`)
			}
			_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker' WHERE notebook='plan'`)
			s.check(err)
			store := &afterLookup{NoteStore: s.store, after: func() {
				_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='database' WHERE notebook='plan'`)
				s.check(err)
				s.want(200, "", "PUT", agentPagePath, saveBody("abc", ""))
			}}
			x.handler.keepNotebooksIn(store)
			t.Cleanup(serveNotebookWorker(x.handler, s.worker.answer))
			ctx := t.Context()
			switch operation {
			case "editor":
				live := x.handler.live.lookup("plan", "pages/welcome.md")
				_, err = x.handler.checkpointLive(ctx, live, false)
			case "agent":
				_, err = x.handler.newAgentPage(ctx, "plan", "pages/new.md", "late", "admin", testAgent)
			case "save":
				_, err = x.handler.pages.Save(ctx, "plan", "pages/welcome.md", "late", textHash("abc"), "")
			case "restore":
				_, err = x.handler.pages.Restore(ctx, "plan", "pages/welcome.md", noteVersionID(1), textHash("abc"), "")
			}
			if !refusedAs(err, "notebook_busy") || store.calls != 1 {
				t.Errorf("write: %v after %d lookups", err, store.calls)
			}
			if _, text, err := s.store.ReadNote(ctx, "plan", "pages/welcome.md"); err != nil || text != "abc" {
				t.Errorf("other server's copy: %q, %v", text, err)
			}
			if pages, err := s.store.ListNotes(ctx, "plan"); err != nil || len(pages) != 1 {
				t.Errorf("pages: %v, %v", pages, err)
			}
			s.noWorker()
		})
	}
}

func TestPostgresLocationUnknownKeepsPendingStart(t *testing.T) {
	s := newNoteServer(t)
	h := ownerControlHandler(t, s.store)
	h.keepNotebooksIn(s.store)
	testChoosableAgents(h, "codex")
	h.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}})
	create := func(key string) string {
		ticket, _, err := s.store.CreateTicketAs(key, "alice", restjobs.Ticket{Task: key, Repository: "site"})
		s.check(err)
		return ticket.Thread.ID
	}
	id, blocker := create("publish"), create("prepare")
	s.check(s.store.SetBlockerAs(id, blocker, "alice", false, true))
	_, err := s.store.AssignThreadAgentAs(id, "", "alice", false, "codex", true)
	s.check(err)
	_, err = s.store.CompleteThreadAs(blocker, "alice", false)
	s.check(err)
	_, err = s.db.Exec(`ALTER TABLE factory_notebook_homes RENAME TO away`)
	s.check(err)
	h.drainStarts(t.Context())
	if waiting, err := s.store.ReadyStarts(t.Context()); err != nil || len(waiting) != 1 {
		t.Errorf("waiting during outage: %v, %v", waiting, err)
	}
	if _, _, _, err := h.ProjectNames(restserver.Principal{ID: "alice", Role: "submitter"}); err == nil {
		t.Error("reported a complete project list during outage")
	}
	_, err = s.db.Exec(`ALTER TABLE away RENAME TO factory_notebook_homes`)
	s.check(err)
	h.drainStarts(t.Context())
	h.drainStarts(t.Context())
	thread, err := s.store.GetThread(id)
	s.check(err)
	if len(thread.Jobs) != 1 {
		t.Errorf("got %d runs after recovery", len(thread.Jobs))
	}
}

func TestPostgresConnectedAgentDatabaseReads(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", agentPagePath, saveBody("Hello", ""))
	x := &liveHarness{t: t, handler: s.handler}
	for _, c := range []struct {
		path   string
		status int
		want   string
	}{
		{"/v1/folder/notebooks", 200, `"Plan"`},
		{planPages, 200, "welcome.md"},
		{agentPagePath, 200, "Hello"},
		{agentPagePath + "/history", 403, "agent_not_allowed"},
		{planPages + "?links=true", 200, "welcome.md"},
	} {
		if status, data := x.sendAgent("GET", c.path, ""); status != c.status || !strings.Contains(string(data), c.want) {
			t.Errorf("%s: %d %s", c.path, status, data)
		}
	}
	if status, data := x.sendAgent("PUT", agentPagePath, pageBody("Change", textHash("Hello"))); status != 422 || !strings.Contains(string(data), "not_available") {
		t.Errorf("agent suggestion: %d %s", status, data)
	}
}

type missingHomes struct {
	restjobs.NoteStore
	failed   func()
	restored chan struct{}
}

func (s missingHomes) NotebookHomes(ctx context.Context, only ...string) ([]restjobs.NotebookHome, error) {
	select {
	case <-s.restored:
		return s.NoteStore.NotebookHomes(ctx, only...)
	default:
		s.failed()
	}
	return nil, errors.New("offline")
}

func TestPostgresLocationUnknownKeepsLateHandIn(t *testing.T) {
	x := newHandInTest(t)
	claim, _ := x.run()
	file := note("decision.md", "# Decision")
	x.h.notes = missingHomes{x.store, func() {}, nil}
	patience := handInPatience
	handInPatience = 0
	t.Cleanup(func() { handInPatience = patience })
	if code, _ := x.finish(claim, "succeeded", file); code != http.StatusServiceUnavailable {
		t.Fatalf("finish during outage: %d", code)
	}
	x.h.notes = x.store
	if answer := x.finished(claim, file); !strings.Contains(answer, "Decision") || len(x.notes.pages) != 1 {
		t.Fatalf("after recovery: %s", answer)
	}
}

type failFirstWriteGuard struct {
	restjobs.NoteStore
	attempts int
	onRetry  func()
}

func (s *failFirstWriteGuard) GuardWorkerWrite(ctx context.Context, notebook string, enqueue func()) error {
	s.attempts++
	if s.attempts == 1 {
		return errors.New("offline")
	}
	s.onRetry()
	return s.NoteStore.GuardWorkerWrite(ctx, notebook, enqueue)
}

func TestPostgresLocationUnknownDuringDelegationSave(t *testing.T) {
	s := newMixedNoteServer(t)
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker' WHERE notebook='plan'`)
	s.check(err)
	x := newFolderDelegationHarness(t, syncPage)
	admin := x.open("admin")
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Change to Tuesday."))
	claim := x.claim()
	x.mustStep("admin", admin, 0, "s1", `[[0,"Intro\n"],34]`)
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	jobID := x.job(created.ID).ID
	store := &failFirstWriteGuard{NoteStore: s.store, onRetry: func() {
		if x.results.wasDiscarded(jobID) {
			t.Error("discarded result before retrying the save")
		}
	}}
	x.handler.keepNotebooksIn(store)
	t.Cleanup(serveNotebookWorker(x.handler, s.worker.answer))
	x.finish(claim, restjobs.StatusSucceeded)
	x.await(created.ID, livepage.DelegationDone)
	if got := x.open("alice"); len(got.Suggestions) != 1 {
		t.Fatal(got.Suggestions)
	}
	s.worker.mu.Lock()
	defer s.worker.mu.Unlock()
	if got := s.worker.pages["plan"]; got != "Intro\n"+syncPage || store.attempts != 2 {
		t.Errorf("saved %q after %d attempts", got, store.attempts)
	}
}

func TestPostgresLocationUnknownKeepsDelegation(t *testing.T) {
	s := newMixedNoteServer(t)
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker' WHERE notebook='plan'`)
	s.check(err)
	x := newFolderDelegationHarness(t, syncPage)
	x.open("admin")
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Change to Tuesday."))
	claim := x.claim()
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	failed := make(chan struct{})
	var once sync.Once
	restored := make(chan struct{})
	x.handler.keepNotebooksIn(missingHomes{s.store, func() { once.Do(func() { close(failed) }) }, restored})
	x.handler.pages = x.pages
	x.finish(claim, restjobs.StatusSucceeded)
	select {
	case <-failed:
	case <-time.After(3 * time.Second):
		t.Fatal("no lookup")
	}
	close(restored)
	x.await(created.ID, livepage.DelegationDone)
	if got := x.open("alice"); len(got.Suggestions) != 1 {
		t.Fatal(got.Suggestions)
	}
}
