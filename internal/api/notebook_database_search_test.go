package restapi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func TestPostgresSearchDatabaseAndTwoWorkers(t *testing.T) {
	s := newNoteServer(t)
	s.report("plan", openNotebook)
	s.want(200, "", "PUT", planPage, saveBody("# Paint", ""))
	s.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-one", Projects: []FolderProject{
		{Name: limitedNotebook, State: "ready", Kind: projectsfolder.NotebookKind},
	}})
	second := &leakWorker{}
	t.Cleanup(serveNamedNotebookWorker(s.handler, "worker-two", second.answer))
	got := s.search("paint")
	if len(got.Results) != 4 || got.Results[0].Notebook != "plan" || got.Results[1].Notebook != openNotebook || got.Results[2].Notebook != limitedNotebook || got.Results[3].Notebook != limitedNotebook {
		t.Fatalf("database and two Workers: %+v", got)
	}
}

func TestPostgresSearchLikeAFolder(t *testing.T) {
	s := newNoteServer(t)
	s.report("plan")
	ctx := t.Context()
	root := t.TempDir()
	f, err := projectsfolder.Open(root, projectsfolder.Limits{MaxProjects: 50, MaxFiles: 5000, MaxBytes: 200 << 20})
	s.check(err)
	s.check(f.NewNotebookNamed(ctx, "plan", "Plan", "blank"))
	long := strings.Repeat("w", 200)
	for file, body := range map[string]string{
		"a.md": "---\ntype: decision\n---\n# Blue paint\nSee [[b]].\n",
		"b.md": "# Walls\nBlue and **paint** [[Blue paint]] [again](a.md)\n- [ ] Finish @2026-12-29 11:00\n- [x] Buy @2026-12-28\n",
		"c.md": "# Paint\n```\n[[a]] Fake @2026-12-20\n```\n`[[b]]`\n" + long,
	} {
		_, err := f.SavePage(ctx, "plan", "pages/"+file, body, "", projectsfolder.ActorYou, "")
		s.check(err)
	}
	// Copy the template page too, and give both copies the same timestamps.
	pages, err := f.ListPages(ctx, "plan")
	s.check(err)
	for _, page := range pages.Pages {
		_, text, err := f.ReadPage(ctx, "plan", page.Path)
		s.check(err)
		note, err := s.store.CreateNote(ctx, "plan", page.Path, text, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
		s.check(err)
		s.check(os.Chtimes(filepath.Join(root, "plan", page.Path), note.UpdatedAt, note.UpdatedAt))
	}
	list, links, err := f.PagesWithLinks(ctx, "plan")
	s.check(err)
	var rows []notePage
	for _, page := range list.Pages {
		rows = append(rows, notePage{File: strings.TrimPrefix(page.Path, "pages/"), Title: page.Title, Type: page.Type, Hash: page.Hash, Size: page.Size, UpdatedAt: page.UpdatedAt, Links: links[page.Path]})
	}
	incoming, err := f.PageLinks(ctx, "plan", "pages/a.md")
	s.check(err)
	reminders, err := f.PageReminders(ctx, "plan")
	s.check(err)
	cases := []struct {
		kind, name string
		args, want any
	}{
		{"page_links", "plan", map[string]string{"path": "pages/a.md"}, map[string]any{"links": incoming}},
		{"list_pages", "plan", map[string]string{"links": "true"}, map[string]any{"pages": rows, "pictures": list.Pictures, "skipped": list.Skipped, "truncated": list.Truncated}},
		{"reminders", "plan", nil, reminders},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			got, err := s.handler.backend.callNotebook(ctx, tc.kind, tc.name, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(tc.want)
			if string(got) != string(want) {
				t.Errorf("database %s, folder %s", got, want)
			}
		})
	}
	for _, q := range []string{"PAINT", "blue paint", "decision", long, "missing"} {
		want, err := f.SearchPages(ctx, q, nil)
		s.check(err)
		raw, _ := json.Marshal(want)
		var expected projectsfolder.PageSearch
		s.check(json.Unmarshal(raw, &expected))
		if got := s.search(strings.ReplaceAll(q, " ", "+")); !reflect.DeepEqual(got, expected) {
			t.Errorf("%s: got %+v, want %+v", q, got, expected)
		}
	}
	s.noWorker()
}

func TestPostgresSearchWhileCopying(t *testing.T) {
	s := newNoteServer(t)
	s.report("plan", openNotebook)
	s.check(s.store.CreateNotebook(t.Context(), openNotebook, "Copy"))
	_, err := s.store.CreateNote(t.Context(), openNotebook, "pages/copy.md", "# Paint", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	s.check(err)
	_, err = s.db.Exec(`UPDATE factory_notebook_homes SET home='worker',state='copying' WHERE notebook=$1`, openNotebook)
	s.check(err)
	if got := s.search("paint"); len(got.Results) != 1 || got.Results[0].File != "open.md" || got.Truncated {
		t.Fatal(got)
	}
	if calls := s.worker.asked(""); len(calls) != 1 {
		t.Fatal(calls)
	}
}

func TestPostgresSearchLimitsAndFailures(t *testing.T) {
	s := newNoteServer(t)
	ctx := t.Context()
	change := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	s.report("plan", openNotebook)
	for i := range 20 {
		_, err := s.store.CreateNote(ctx, "plan", fmt.Sprintf("pages/%02d.md", i), "# Sample\npaint", change)
		s.check(err)
	}
	if got := s.search("paint"); len(got.Results) != 20 || !got.Truncated || got.Results[0].File != "19.md" || got.Results[19].File != "00.md" {
		t.Fatalf("combined limit: %+v", got)
	}
	// A second server has a folder report but no Worker taking calls.
	s.handler = newPostgresRemoteWorkerHandler(t, s.store)
	s.report("plan", openNotebook)
	if got := s.search("paint"); len(got.Results) != 20 || !got.Truncated {
		t.Fatalf("offline: %+v", got)
	}
	s.report("plan")
	if got := s.search("paint"); len(got.Results) != 20 || got.Truncated {
		t.Fatalf("database only: %+v", got)
	}
	for i := range 8 << 20 / projectsfolder.MaxPageBytes {
		_, err := s.store.CreateNote(ctx, "plan", fmt.Sprintf("pages/x%02d.md", i), strings.Repeat("x", projectsfolder.MaxPageBytes), change)
		s.check(err)
	}
	_, err := s.store.CreateNote(ctx, "plan", "pages/z.md", "# Beyond\nLast [link](00.md) @2026-12-29\n", change)
	s.check(err)
	if due, _ := s.handler.dueReminders(ctx, "2026-12-29"); len(due) != 1 || due[0].line.Page != "z.md" {
		t.Fatalf("a reminder beyond the byte limit: %+v", due)
	}
	if body := s.want(200, "", "GET", planPages+"?links=true", ""); !strings.Contains(body, `"z.md"`) || !strings.Contains(body, `"truncated":false`) {
		t.Fatalf("a full list of pages reads as cut: %s", body)
	}
	if got := s.search("beyond"); len(got.Results) != 0 || !got.Truncated {
		t.Fatalf("byte limit: %+v", got)
	}
	_, err = s.db.Exec(`ALTER TABLE factory_note_versions RENAME TO away`)
	s.check(err)
	for _, path := range []string{"/v1/folder/notebooks/search?q=paint", planPages + "?links=true", planPages + "/00.md/links"} {
		body := s.want(500, "notebook_failed", "GET", path, "")
		if strings.Contains(body, "factory_note_versions") || strings.Contains(body, "SQLSTATE") {
			t.Fatalf("raw error: %s", body)
		}
	}
}
