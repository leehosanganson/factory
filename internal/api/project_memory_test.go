package restapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestProjectMemoryAddress(t *testing.T) {
	h := &Handler{gitLinks: &gitLinks{projects: []GitLinkProject{{Alias: "widget", URL: "https://example.org/Team/Shop.git"}}}}
	groups := []projectGroupView{{ID: "g1", Name: "Shop", Folders: []string{"widget"}}, {ID: "g2", Name: "Other", Folders: []string{"other"}}}
	for _, address := range []string{"git@example.org:TEAM/shop.git", "ssh://user@EXAMPLE.org:22/team/shop", "https://person:discard@example.org/team/Shop.git/", "HTTPS://EXAMPLE.ORG:443/team/shop"} {
		got, msg := h.memoryProject(groups, MemoryRequest{Repository: address}, "")
		if got == nil || got.ID != "g1" || msg != "" {
			t.Errorf("not resolved: %s", msg)
		}
	}
	h.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{PublicationPolicies: map[string]restjobs.RemotePublicationPolicy{"other": {Repository: "team/shop", BaseURL: "https://example.org"}}}
	got, msg := h.memoryProject(groups, MemoryRequest{Repository: "https://person:discard@example.org/team/shop"}, "")
	if got != nil || !strings.Contains(msg, "Shop") || !strings.Contains(msg, "Other") || strings.Contains(msg, "discard") {
		t.Error(msg)
	}
}

func TestSQLiteProjectMemoryAccess(t *testing.T)   { testProjectMemoryAccess(t) }
func TestPostgresProjectMemoryAccess(t *testing.T) { testProjectMemoryAccess(t) }
func testProjectMemoryAccess(t *testing.T) {
	w := newLeakWorld(t)
	group := w.group(bobHere, "Garden", "widget", openNotebook, limitedNotebook)
	w.group(bobHere, "Private garden", limitedProject)
	w.handler.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": {Repository: "team/garden"}, limitedProject: {Repository: "team/private"}}
	done, _ := w.run("bob", "widget", "Buy paint")
	w.finish(restjobs.StatusSucceeded, "open")
	w.must(leakCaller{"bob", false}, "POST", "/v1/threads/"+done+"/complete", "")
	w.todo("bob", "widget", "Unfinished paint")
	worker := &leakWorker{old: true, pages: map[string]string{openNotebook: "Open paint", limitedNotebook: leakMarker}}
	stop := serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind == "list_pages" {
			return map[string]any{"pages": []map[string]string{{"file": "open.md", "title": worker.pages[op.Notebook], "type": "decision", "updated_at": "2026-12-01T00:00:00Z"}}}, true
		}
		return worker.answer(op)
	})
	w.limit("alice")
	read := func(person string, a MemoryRequest) string {
		text, err := w.handler.AgentMemory(t.Context(), restserver.Principal{ID: person, Role: "submitter"}, ActingAgent{MemoryOnly: true, ReadOnly: true}, a)
		if err != nil {
			t.Error(err)
		}
		return text
	}
	hidden := w.assetID(restjobs.AssetPage, limitedNotebook+"/open.md")
	open := w.assetID(restjobs.AssetPage, openNotebook+"/open.md")
	req := MemoryRequest{Repository: "git@github.com:team/GARDEN.git"}
	var wg sync.WaitGroup
	for _, name := range []string{"alice", "bob"} {
		wg.Go(func() {
			text := read(name, req)
			if strings.Contains(text, leakMarker) != (name == "alice") || !strings.Contains(text, "Open paint") || !strings.Contains(text, "Buy paint") || strings.Contains(text, "Unfinished") || strings.Index(text, "Open paint") > strings.Index(text, "Buy paint") {
				t.Errorf("%s: %s", name, text)
			}
		})
	}
	wg.Wait()
	search := read("bob", MemoryRequest{Project: group, Query: "paint"})
	if !strings.Contains(search, "Open paint") || !strings.Contains(search, "Buy paint") || strings.Contains(search, leakMarker) || !strings.Contains(search, memoryWarning) {
		t.Error(search)
	}
	if text := read("bob", MemoryRequest{ID: hidden}); text != memoryMissing {
		t.Error(text)
	}
	if text := read("bob", MemoryRequest{ID: open}); !strings.Contains(text, "Open paint") {
		t.Error(text)
	}
	private := read("bob", MemoryRequest{Repository: "https://example:discard@github.com/team/private"})
	if private != read("bob", MemoryRequest{Repository: "git@github.com:team/missing"}) || strings.Contains(private, "Private") || !strings.Contains(private, "Garden") || !strings.Contains(private, "No project with this address") {
		t.Error(private)
	}
	stop()
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	if text := read("bob", req); !strings.Contains(text, memoryWarning) || !strings.Contains(text, "Buy paint") {
		t.Error(text)
	}
}

func TestSQLiteProjectMemoryReply(t *testing.T)   { testProjectMemoryReply(t) }
func TestPostgresProjectMemoryReply(t *testing.T) { testProjectMemoryReply(t) }

// A reply can repeat a request that only its author may read.
func testProjectMemoryReply(t *testing.T) {
	w := newLeakWorld(t)
	group := w.group(bobHere, "Garden", "widget")
	done, _ := w.run("bob", "widget", "Buy paint")
	w.finish(restjobs.StatusSucceeded, "turquoise")
	w.must(leakCaller{"bob", false}, "POST", "/v1/threads/"+done+"/complete", "")
	id := w.assetID(restjobs.AssetTicket, done)
	for _, person := range []restserver.Principal{{ID: "bob", Role: "submitter"}, {ID: "alice", Role: "submitter"}, {ID: "admin", Role: "operator"}} {
		read := func(request MemoryRequest) string {
			text, err := w.handler.AgentMemory(t.Context(), person, ActingAgent{MemoryOnly: true, ReadOnly: true}, request)
			if err != nil {
				t.Fatal(err)
			}
			return text
		}
		author := person.ID == "bob"
		if text := read(MemoryRequest{ID: id}); !strings.Contains(text, "Buy paint") || strings.Contains(text, "turquoise") != author {
			t.Errorf("%s reads: %s", person.ID, text)
		}
		if text := read(MemoryRequest{Project: group, Query: "turquoise"}); strings.Contains(text, id+" ") != author {
			t.Errorf("%s searches: %s", person.ID, text)
		}
		if text := read(MemoryRequest{Project: group, Query: "paint"}); !strings.Contains(text, id+" ") || strings.Contains(text, "turquoise") {
			t.Errorf("%s searches the title: %s", person.ID, text)
		}
	}
}

func TestMemoryOverviewLeavesOutReplacedDecisions(t *testing.T) {
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	items := []memoryItem{
		{id: "A-3", title: "Blue", kind: "decision", date: day.AddDate(0, 1, 0)}, // Edited after it was replaced.
		{id: "A-20", title: "Green (replaces A-3)", kind: "decision", date: day},
		{id: "A-100", title: "Red", kind: "decision", date: day},
	}
	text := memoryOverview("Garden", items, false, false, false)
	if strings.Contains(text, "Blue") || !strings.Contains(text, "Green") || strings.Index(text, "A-100 ") > strings.Index(text, "A-20 ") {
		t.Error(text)
	}
}

func TestSQLiteProjectMemoryLimit(t *testing.T)   { testProjectMemoryLimit(t) }
func TestPostgresProjectMemoryLimit(t *testing.T) { testProjectMemoryLimit(t) }
func testProjectMemoryLimit(t *testing.T) {
	w := newLeakWorld(t)
	group := w.group(bobHere, "Garden", openNotebook, limitedNotebook)
	w.limit("alice")
	old := w.assetID(restjobs.AssetPage, openNotebook+"/old.md")
	pages := []map[string]string{{"file": "old.md", "title": "Old choice", "type": "decision", "updated_at": "2025-01-01T00:00:00Z"}, {"file": "new.md", "title": "New choice (replaces " + old + ")", "type": "decision", "updated_at": "2025-02-01T00:00:00Z"}}
	for i := range 498 {
		pages = append(pages, map[string]string{"file": fmt.Sprintf("page%d.md", i), "title": strings.Repeat("木", 160), "type": "research", "updated_at": time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)})
	}
	t.Cleanup(serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) { return map[string]any{"pages": pages}, true }))
	answer, err := w.handler.AgentMemory(t.Context(), restserver.Principal{ID: "bob", Role: "submitter"}, ActingAgent{Project: group}, MemoryRequest{})
	n := strings.Count(answer, " research ")
	if err != nil || n < 10 || len(answer) > memoryBytes || !utf8.ValidString(answer) || !strings.Contains(answer, fmt.Sprintf("%d more.", 498-n)) || strings.Contains(answer, "Old choice") || !strings.Contains(answer, "decision New choice") || strings.Index(answer, "decision New choice") > strings.Index(answer, "research") {
		t.Fatalf("%v %s", err, answer)
	}
	t.Logf("500 notes, one replaced, %d shown, %d omitted, %d UTF-8 bytes", n+1, 498-n, len(answer))
}

func TestPostgresProjectMemoryHomes(t *testing.T) {
	s := newNoteServer(t)
	s.handler = newPostgresRemoteWorkerHandler(t, s.store)
	s.report("plan", openNotebook)
	t.Cleanup(serveNotebookWorker(s.handler, func(op notebookOpDeliver) (any, bool) {
		if op.Notebook == "plan" {
			t.Error("database notebook sent to Worker")
		}
		switch op.Kind {
		case "list_pages":
			return map[string]any{"pages": []map[string]string{{"file": "open.md", "title": "Open paint", "type": "research"}}}, true
		case "read_page":
			return map[string]string{"content": "Open paint"}, true
		default:
			return s.worker.answer(op)
		}
	}))
	s.want(200, "", "PUT", planPage, saveBody("# Database paint\n", ""))
	var group projectGroupView
	s.check(json.Unmarshal(s.ask("POST", groupsPath, `{"name":"Two homes","folder":"plan"}`).Body.Bytes(), &group))
	if group.ID == "" {
		t.Fatal("project not made")
	}
	s.want(200, "", "PUT", "/v1/project-folders/"+openNotebook, moveBody(group.ID, ""))
	read := func(a MemoryRequest) string {
		text, err := s.handler.AgentMemory(t.Context(), restserver.Principal{ID: "admin", Role: "operator"}, ActingAgent{Project: group.ID, MemoryOnly: true}, a)
		s.check(err)
		return text
	}
	id := s.handler.pageAssetID("plan", "a.md")
	if text := read(MemoryRequest{ID: id}); !strings.Contains(text, "Database paint") {
		t.Error(text)
	}
	for _, query := range []string{"", "paint"} {
		text := read(MemoryRequest{Query: query})
		if !strings.Contains(text, "Database paint") || !strings.Contains(text, "Open paint") || strings.Contains(text, memoryWarning) {
			t.Error(text)
		}
		t.Log(text)
	}
	if text := read(MemoryRequest{ID: s.handler.pageAssetID(openNotebook, "open.md")}); !strings.Contains(text, "Open paint") {
		t.Error(text)
	}
	s.report()
	for _, query := range []string{"", "paint"} {
		if text := read(MemoryRequest{Query: query}); !strings.Contains(text, "Database paint") || !strings.Contains(text, memoryWarning) {
			t.Error(text)
		}
	}
}
