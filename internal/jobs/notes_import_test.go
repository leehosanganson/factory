package restjobs

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const importPage = "pages/plan.md"

func importList(items ...projectsfolder.MoveItem) projectsfolder.MoveList {
	return projectsfolder.MoveList{Head: strings.Repeat("a", 40), Items: items}
}
func moveItem(path, text string) projectsfolder.MoveItem {
	return projectsfolder.MoveItem{Path: path, Size: len(text), Data: []byte(text), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
}
func importStart(t *testing.T, s *PostgresStore, list projectsfolder.MoveList) {
	t.Helper()
	noticeCheck(t, s.BeginNotebookImport(t.Context(), "plan", "Plan", list))
}
func importFinish(t *testing.T, s *PostgresStore, list projectsfolder.MoveList, keys map[int]string) {
	t.Helper()
	ctx := t.Context()
	noticeCheck(t, s.FreezeNotebookImport(ctx, "plan"))
	noticeCheck(t, s.SwitchNotebookImport(ctx, "plan", list, keys))
}
func TestPostgresImportLong(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	list := importList()
	importStart(t, s, list)
	for i := range 2000 {
		list.Items = append(list.Items, moveItem(importPage, fmt.Sprint(i)))
		if len(list.Items)%50 == 0 {
			for range 2 {
				noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, len(list.Items)-50, nil))
			}
		}
		if i == 999 {
			moves, err := s.UnfinishedNotebookImports(ctx)
			if err != nil || !slices.Equal(moves, []string{"plan"}) {
				t.Fatal(moves, err)
			}
		}
	}
	importFinish(t, s, list, nil)
	n, text, err := s.ReadNote(ctx, "plan", importPage)
	if err != nil || text != "1999" || n.Version != 2000 {
		t.Fatal(n, text, err)
	}
	var count int
	noticeCheck(t, s.db.QueryRow(`SELECT count(*) FROM factory_note_versions WHERE note_id=$1`, n.ID).Scan(&count))
	if count != 2000 {
		t.Fatal(count)
	}
}

func TestPostgresImportHistory(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	old := "pages/" + strings.Repeat("x", 110) + ".md"
	picture := moveItem("pages/a.png", "image")
	first := moveItem(importPage, "![a](a.png)")
	first.Commit = strings.Repeat("b", 40)
	first.Version = &projectsfolder.Version{ID: first.Commit, Time: time.Unix(100, 0), Who: "Factory", Description: "First"}
	picture.Commit = first.Commit
	list := importList(first, picture,
		projectsfolder.MoveItem{Path: importPage, Removed: true}, moveItem(old, "again"),
		projectsfolder.MoveItem{Path: old, Removed: true}, projectsfolder.MoveItem{Path: picture.Path, Removed: true},
		moveItem(importPage, "again"), moveItem(importPage, "outside"), moveItem("sources/menu.txt", "source"))
	keys := map[int]string{1: "picture", 8: "source"}
	importStart(t, s, list)
	for i, key := range keys {
		noticeCheck(t, s.ReserveImportFile(ctx, "plan", key, list.Items[i]))
	}
	for range 2 {
		noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, keys))
	}
	noticeCheck(t, s.FreezeNotebookImport(ctx, "plan"))
	changed := list
	changed.Items = slices.Clone(list.Items)
	changed.Items[8].SHA256 = strings.Repeat("b", 64)
	if err := s.SwitchNotebookImport(ctx, "plan", changed, keys); err == nil || !strings.Contains(err.Error(), "menu.txt") {
		t.Fatal(err)
	}
	noticeCheck(t, s.SwitchNotebookImport(ctx, "plan", list, keys))
	var head string
	var stamp int64
	noticeCheck(t, s.db.QueryRow(`SELECT worker_head,changed_us FROM factory_notebook_homes WHERE notebook='plan' AND home='database' AND state='ready'`).Scan(&head, &stamp))
	if head != list.Head || stamp == 0 {
		t.Fatal(head, stamp)
	}
	n, body, err := s.ReadNote(ctx, "plan", importPage)
	if err != nil || body != "outside" || n.Version != 4 {
		t.Fatal(n, body, err)
	}
	history, _, err := s.NoteHistory(ctx, n.NoteRef)
	if err != nil || len(history) != 4 || history[0].Summary != "Edited outside Factory" || history[2].Kind != "remove" || history[3].Actor != projectsfolder.ActorFactory || history[3].CreatedAt.Unix() != 100 || history[3].Summary != "First" {
		t.Fatal(history, err)
	}
	var removed NoteRef
	removed.Notebook = "plan"
	noticeCheck(t, s.db.QueryRow(`SELECT id FROM factory_notes WHERE notebook='plan' AND path=$1 AND deleted_us IS NOT NULL`, old).Scan(&removed.ID))
	if _, text, err := s.ReadNoteVersion(ctx, removed, 1); err != nil || text != "again" || removed.ID == n.ID {
		t.Fatal(text, err)
	}
	if keys := readyKeys(t, s); !slices.Equal(keys, []string{"source"}) {
		t.Fatal(keys)
	}
	_, err = s.RestoreNote(ctx, n.NoteRef, 1, n.Hash, byYou)
	noticeCheck(t, err)
	if keys := readyKeys(t, s); len(keys) != 2 || !slices.Contains(keys, "picture") {
		t.Fatal(keys)
	}
}

func TestPostgresImportCompare(t *testing.T) {
	ctx := t.Context()
	s := postgresTicketStore(t)
	list := importList(moveItem(importPage, "real"))
	importStart(t, s, list)
	bad := importList(moveItem(importPage, "real"))
	bad.Items[0].Data = []byte("fake")
	if err := s.ImportNotebookBatch(ctx, "plan", bad, 0, nil); err == nil {
		t.Fatal("accepted corrupt Worker data")
	}
	noticeCheck(t, s.ImportNotebookBatch(ctx, "plan", list, 0, nil))
	noticeCheck(t, s.FreezeNotebookImport(ctx, "plan"))
	if err := s.SwitchNotebookImport(ctx, "plan", importList(), nil); err == nil {
		t.Fatal("extra version")
	}
	_, err := s.db.Exec(`UPDATE factory_note_versions SET body='fake'`)
	noticeCheck(t, err)
	if err := s.SwitchNotebookImport(ctx, "plan", list, nil); err == nil || !strings.Contains(err.Error(), importPage) {
		t.Fatal(err)
	}
	wantHomes(t, s, []NotebookHome{{Notebook: "plan", Title: "Plan", Copying: true}})
}

func TestPostgresImportGuards(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	begin := func(ctx context.Context) error { return s.BeginNotebookImport(ctx, "plan", "Plan", importList()) }
	for _, bad := range []projectsfolder.MoveList{{Waiting: []string{"run"}}, {Blockers: []string{projectsfolder.MoveUnfinished}}, {Unreadable: []string{importPage}}} {
		bad.Head = importList().Head
		if err := s.BeginNotebookImport(ctx, "plan", "Plan", bad); err == nil {
			t.Fatal(bad)
		}
	}
	gate := pauseNotes(t, s, "AFTER INSERT ON factory_notebook_homes", "true")
	one := gate.mustPause(begin)
	two := gate.start(2, begin)
	gate.open()
	noticeCheck(t, <-one)
	wantError(t, <-two, ErrNotebookExists)
	wantError(t, s.GuardWorkerWrite(ctx, "plan", func() { t.Fatal("queued") }), ErrNotebookNotOnWorker)
	wantError(t, s.SaveLivePageState("plan", importPage, 0, []byte("{}")), ErrNotebookNotOnWorker)
	importFinish(t, s, importList(), nil)
	wantError(t, begin(ctx), ErrNotebookExists)
}
