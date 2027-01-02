package restapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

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
	if status, data := x.sendAgent("PUT", agentPagePath, pageBody("Change", textHash("Hello"))); status != 200 || !strings.Contains(string(data), `"suggested":1`) {
		t.Errorf("agent suggestion: %d %s", status, data)
	}
	if body := s.want(200, "", "GET", agentPagePath+"/live", ""); !strings.Contains(body, `"Change"`) {
		t.Errorf("live snapshot after suggestion: %s", body)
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
