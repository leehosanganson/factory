package restapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func TestPostgresSearchLinksAndReminders(t *testing.T) {
	s := newNoteServer(t)
	ctx := t.Context()
	long := strings.Repeat("w", 200)
	change := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	for _, page := range []struct{ file, body string }{
		{"a.md", "---\ntype: decision\n---\n# Blue paint\nSee [[b]].\n"},
		{"b.md", "# Walls\nBlue and **paint** [[Blue paint]] [again](a.md)\n- [ ] Finish @2026-12-29 11:00\n- [x] Buy @2026-12-28\n"},
		{"c.md", "# Paint\n```\n[[a]] Fake @2026-12-20\n```\n`[[b]]`\n" + long},
	} {
		_, err := s.store.CreateNote(ctx, "plan", "pages/"+page.file, page.body, change)
		s.check(err)
	}

	raw, err := s.handler.backend.callNotebook(ctx, "page_links", "plan", map[string]string{"path": "pages/a.md"})
	s.check(err)
	var incoming struct {
		Links []struct {
			File  string `json:"file"`
			Title string `json:"title"`
		} `json:"links"`
	}
	s.check(json.Unmarshal(raw, &incoming))
	if len(incoming.Links) != 1 || incoming.Links[0].File != "b.md" || incoming.Links[0].Title != "Walls" {
		t.Errorf("page_links = %+v", incoming.Links)
	}

	raw, err = s.handler.backend.callNotebook(ctx, "list_pages", "plan", map[string]string{"links": "true"})
	s.check(err)
	var listed struct {
		Pages     []notePage `json:"pages"`
		Truncated bool       `json:"truncated"`
	}
	s.check(json.Unmarshal(raw, &listed))
	if listed.Truncated || len(listed.Pages) != 3 {
		t.Fatalf("list_pages = %+v", listed)
	}
	byFile := map[string]notePage{}
	for _, p := range listed.Pages {
		byFile[p.File] = p
	}
	if byFile["a.md"].Title != "Blue paint" || byFile["a.md"].Type != "decision" || !slices.Equal(byFile["a.md"].Links, []string{"b.md"}) {
		t.Errorf("a.md = %+v", byFile["a.md"])
	}
	if byFile["b.md"].Title != "Walls" || !slices.Equal(byFile["b.md"].Links, []string{"a.md"}) {
		t.Errorf("b.md = %+v", byFile["b.md"])
	}
	if byFile["c.md"].Title != "Paint" || len(byFile["c.md"].Links) != 0 {
		t.Errorf("c.md = %+v", byFile["c.md"])
	}

	raw, err = s.handler.backend.callNotebook(ctx, "reminders", "plan", nil)
	s.check(err)
	var reminders struct {
		Reminders []struct {
			Page string `json:"page"`
			Date string `json:"date"`
			Time string `json:"time"`
			Text string `json:"text"`
		} `json:"reminders"`
		Truncated bool `json:"truncated"`
	}
	s.check(json.Unmarshal(raw, &reminders))
	if reminders.Truncated || len(reminders.Reminders) != 1 || reminders.Reminders[0].Page != "b.md" || reminders.Reminders[0].Date != "2026-12-29" || reminders.Reminders[0].Time != "11:00" || reminders.Reminders[0].Text != "Finish" {
		t.Errorf("reminders = %+v", reminders)
	}

	for _, tc := range []struct {
		query string
		files []string
	}{
		{"PAINT", []string{"c.md", "a.md", "b.md"}},
		{"blue+paint", []string{"a.md", "b.md"}},
		{"decision", []string{}},
		{long, []string{"c.md"}},
		{"missing", []string{}},
	} {
		got := s.search(tc.query)
		files := []string{}
		for _, r := range got.Results {
			files = append(files, r.File)
		}
		if got.Truncated || !slices.Equal(files, tc.files) {
			t.Errorf("search %q = %v (truncated=%t), want %v", tc.query, files, got.Truncated, tc.files)
		}
	}
}

func TestPostgresSearchLimitsAndFailures(t *testing.T) {
	s := newNoteServer(t)
	ctx := t.Context()
	change := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	for i := range 20 {
		_, err := s.store.CreateNote(ctx, "plan", fmt.Sprintf("pages/%02d.md", i), "# Sample\npaint", change)
		s.check(err)
	}
	if got := s.search("paint"); len(got.Results) != 20 || got.Truncated || got.Results[0].File != "19.md" || got.Results[19].File != "00.md" {
		t.Fatalf("limit: %+v", got)
	}
	_, err := s.store.CreateNote(ctx, "plan", "pages/20.md", "# Sample\npaint", change)
	s.check(err)
	if got := s.search("paint"); len(got.Results) != 20 || !got.Truncated || got.Results[0].File != "20.md" {
		t.Fatalf("past the limit: %+v", got)
	}
	for i := range 8 << 20 / projectsfolder.MaxPageBytes {
		_, err := s.store.CreateNote(ctx, "plan", fmt.Sprintf("pages/x%02d.md", i), strings.Repeat("x", projectsfolder.MaxPageBytes), change)
		s.check(err)
	}
	_, err = s.store.CreateNote(ctx, "plan", "pages/z.md", "# Beyond\nLast [link](00.md) @2026-12-29\n", change)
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
