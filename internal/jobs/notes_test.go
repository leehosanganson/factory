package restjobs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/leehosanganson/factory/internal/postgrestest"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

var byYou = NoteChange{Actor: projectsfolder.ActorYou}

func wantError(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("error = %v, want %v", got, want)
	}
}

func TestPostgresNotes(t *testing.T) {
	open := func(t *testing.T) NoteStore {
		postgres := postgresTicketStore(t)
		postgres.db.SetMaxOpenConns(4)
		store, err := Notes(postgres)
		if err != nil {
			t.Fatal(err)
		}
		for _, notebook := range []string{"plan", "other"} {
			if err := store.CreateNotebook(t.Context(), notebook, "Our "+notebook); err != nil {
				t.Fatal(err)
			}
		}
		return store
	}
	create := func(t *testing.T, store NoteStore, path, text string) Note {
		t.Helper()
		note, err := store.CreateNote(t.Context(), "plan", path, text, byYou)
		if err != nil {
			t.Fatal(err)
		}
		return note
	}
	save := func(t *testing.T, store NoteStore, note Note, text string) Note {
		t.Helper()
		saved, err := store.SaveNote(t.Context(), note.NoteRef, text, note.Hash, byYou)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	kinds := func(t *testing.T, store NoteStore, ref NoteRef) string {
		t.Helper()
		versions, more, err := store.NoteHistory(t.Context(), ref)
		if err != nil || more {
			t.Fatal(more, err)
		}
		var out []string
		for _, version := range versions {
			out = append(out, fmt.Sprintf("%d %s %s", version.Version, version.Kind, version.Path))
		}
		return strings.Join(out, ", ")
	}

	t.Run("a notebook has one home", func(t *testing.T) {
		store := open(t)
		wantError(t, store.CreateNotebook(t.Context(), "plan", "Again"), ErrNotebookExists)
		wantError(t, store.CreateNotebook(t.Context(), "new", ""), projectsfolder.ErrBadInput)
		first := projectsfolder.NotebookTemplatePage{Path: "pages/Welcome.md", Content: "# Welcome\n"}
		wantError(t, store.CreateNotebook(t.Context(), "pages", "Pages", first, projectsfolder.NotebookTemplatePage{Path: "pages/welcome.md", Content: "again"}), projectsfolder.ErrPageExists)
		if homes, err := store.NotebookHomes(t.Context(), "pages"); err != nil || len(homes) != 0 {
			t.Errorf("half a notebook is there: %+v, %v", homes, err)
		}
		if err := store.CreateNotebook(t.Context(), "pages", "Pages", first); err != nil {
			t.Fatal(err)
		}
		welcome, text, err := store.ReadNote(t.Context(), "pages", first.Path)
		if err != nil || text != first.Content || welcome.Title != "Welcome" {
			t.Errorf("first page = %+v %q %v", welcome, text, err)
		}
		if versions, _, err := store.NoteHistory(t.Context(), welcome.NoteRef); err != nil || len(versions) != 1 || versions[0].Actor != projectsfolder.ActorFactory || versions[0].Kind != "create" {
			t.Errorf("history = %+v %v", versions, err)
		}
		// Somebody else's notebook keeps its access when its name is tried again, and a failure stores none.
		mine := ProjectAccessChange{Alias: "mine", Limited: true, Members: []string{"bob"}, ChangedBy: "bob"}
		if err := store.CreateLimitedNotebook(t.Context(), "Mine", mine, first); err != nil {
			t.Fatal(err)
		}
		theirs := mine
		theirs.Members, theirs.ChangedBy = []string{"alice"}, "alice"
		wantError(t, store.CreateLimitedNotebook(t.Context(), "Mine", theirs), ErrNotebookExists)
		theirs.Alias = "plan"
		wantError(t, store.CreateLimitedNotebook(t.Context(), "Plan", theirs), ErrNotebookExists)
		if access, err := store.(ProjectAccessStore).ProjectAccess(t.Context()); err != nil || !slices.Equal(access.Projects["mine"].Members, []string{"bob"}) || access.Projects["plan"].Limited {
			t.Errorf("access = %+v, %v", access, err)
		}
		for _, bad := range []string{"", "New", "a/b", "../new", strings.Repeat("n", 40)} {
			wantError(t, store.CreateNotebook(t.Context(), bad, "New"), projectsfolder.ErrBadName)
		}
		if err := store.CreateNotebook(t.Context(), strings.Repeat("n", 39), "Long name"); err != nil {
			t.Fatal(err)
		}
		if title, ok, err := store.NotebookTitle(t.Context(), "plan"); err != nil || !ok || title != "Our plan" {
			t.Fatal(title, ok, err)
		}
		if _, ok, err := store.NotebookTitle(t.Context(), "on-a-worker"); err != nil || ok {
			t.Fatal(ok, err)
		}
		_, err = store.CreateNote(t.Context(), "on-a-worker", "pages/a.md", "a", byYou)
		wantError(t, err, ErrNotebookNotInDatabase)
	})

	t.Run("save, list, read and history", func(t *testing.T) {
		store := open(t)
		text := "---\ntype: decision\n---\n# Garden\n\nGrüße 🌱\n"
		first := create(t, store, "pages/garden.md", text)
		want := projectsfolder.DescribePage("pages/garden.md", text, first.UpdatedAt)
		if first.Page != want || first.Title != "Garden" || first.Type != "decision" || first.Version != 1 || first.ID == "" || first.UpdatedAt.IsZero() {
			t.Fatalf("created %+v", first)
		}
		create(t, store, "pages/Zoo.md", "")
		credits := projectsfolder.EncodeContributors([]projectsfolder.Contribution{{Person: "mira", Name: "Mira", Agent: "claude"}})
		change := NoteChange{Actor: projectsfolder.ActorFactory, Credits: credits, RunID: "job-1", Summary: "Add\nbeds"}
		second, err := store.SaveNote(t.Context(), first.NoteRef, "# Garden 2", first.Hash, change)
		if err != nil || second.Version != 2 || second.NoteRef != first.NoteRef || second.Type != "note" {
			t.Fatal(second, err)
		}
		note, got, err := store.ReadNote(t.Context(), "plan", "pages/garden.md")
		if err != nil || got != "# Garden 2" || note != second {
			t.Fatalf("read %+v %q %v, want %+v", note, got, err, second)
		}
		notes, err := store.ListNotes(t.Context(), "plan")
		if err != nil || len(notes) != 2 || notes[0].Title != "Zoo" || notes[1] != second {
			t.Fatal(notes, err)
		}
		if notes, err := store.ListNotes(t.Context(), "other"); err != nil || len(notes) != 0 {
			t.Fatal(notes, err)
		}
		change.Summary = "Add beds"
		versions, _, err := store.NoteHistory(t.Context(), first.NoteRef)
		if err != nil || len(versions) != 2 || versions[0] != (NoteVersion{Version: 2, Path: "pages/garden.md", Hash: second.Hash, Kind: "save", NoteChange: change, CreatedAt: second.UpdatedAt}) || versions[1].Summary != "Edited Garden" {
			t.Fatalf("history %+v %v", versions, err)
		}
		if version, got, err := store.ReadNoteVersion(t.Context(), first.NoteRef, 1); err != nil || got != text || version != versions[1] {
			t.Fatal(version, got, err)
		}
		_, _, err = store.ReadNoteVersion(t.Context(), first.NoteRef, 3)
		wantError(t, err, projectsfolder.ErrVersionNotFound)

		// The ID alone does not open a note of another notebook.
		stranger := NoteRef{"other", first.ID}
		_, err = store.SaveNote(t.Context(), stranger, "x", second.Hash, byYou)
		wantError(t, err, projectsfolder.ErrPageNotFound)
		_, _, err = store.NoteHistory(t.Context(), stranger)
		wantError(t, err, projectsfolder.ErrPageNotFound)
		_, _, err = store.ReadNoteVersion(t.Context(), stranger, 1)
		wantError(t, err, projectsfolder.ErrVersionNotFound)
		_, err = store.RestoreNote(t.Context(), stranger, 1, second.Hash, byYou)
		wantError(t, err, projectsfolder.ErrVersionNotFound)
	})

	t.Run("two people save the same base", func(t *testing.T) {
		store := open(t)
		first := create(t, store, "pages/a.md", "start")
		errs := make([]error, 4)
		var wait sync.WaitGroup
		for i := range errs {
			wait.Go(func() {
				_, errs[i] = store.SaveNote(t.Context(), first.NoteRef, fmt.Sprintf("text %d", i), first.Hash, byYou)
			})
		}
		wait.Wait()
		winner := -1
		for i, err := range errs {
			if err == nil && winner < 0 {
				winner = i
			} else {
				wantError(t, err, projectsfolder.ErrPageChanged)
			}
		}
		if winner < 0 {
			t.Fatal("no save went through")
		}
		// A retry of the save that went through is not refused, and adds nothing.
		again, err := store.SaveNote(t.Context(), first.NoteRef, fmt.Sprintf("text %d", winner), first.Hash, byYou)
		if err != nil || again.Version != 2 {
			t.Fatal(again, err)
		}
		if again, err = store.CreateNote(t.Context(), "plan", "pages/a.md", fmt.Sprintf("text %d", winner), byYou); err != nil || again.ID != first.ID || again.Version != 2 {
			t.Fatal(again, err)
		}
	})

	t.Run("names in any script", func(t *testing.T) {
		store := open(t)
		cafe := create(t, store, "pages/Café 計画.md", "one")
		// The accent of the last name is written apart, as some computers do.
		for path, want := range map[string]error{"pages/CAFÉ 計画.md": projectsfolder.ErrPageExists, "pages/Cafe\u0301 計画.md": projectsfolder.ErrBadPageName} {
			_, err := store.CreateNote(t.Context(), "plan", path, "two", byYou)
			wantError(t, err, want)
		}
		if note, _, err := store.ReadNote(t.Context(), "plan", cafe.Path); err != nil || note != cafe {
			t.Fatal(note, err)
		}
		// A notebook copied from a Worker can hold a name that a new note may not have.
		if _, err := store.(*PostgresStore).db.ExecContext(t.Context(), `UPDATE factory_notes SET path='pages/con.md' WHERE id=$1`, cafe.ID); err != nil {
			t.Fatal(err)
		}
		old, _, err := store.ReadNote(t.Context(), "plan", "pages/con.md")
		if err != nil {
			t.Fatal(err)
		}
		if saved := save(t, store, old, "three"); saved.Path != "pages/con.md" || saved.Version != 2 {
			t.Fatal(saved)
		}
	})

	t.Run("a text that comes back is a new version", func(t *testing.T) {
		store := open(t)
		note := create(t, store, "pages/a.md", "one")
		save(t, store, save(t, store, note, "two"), "one")
		if got := kinds(t, store, note.NoteRef); got != "3 save pages/a.md, 2 save pages/a.md, 1 create pages/a.md" {
			t.Fatal(got)
		}
		for i, want := range []string{"one", "two", "one"} {
			if _, text, err := store.ReadNoteVersion(t.Context(), note.NoteRef, int64(i+1)); err != nil || text != want {
				t.Fatalf("version %d = %q (%v), want %q", i+1, text, err, want)
			}
		}
	})

	t.Run("restore adds a version", func(t *testing.T) {
		store := open(t)
		first := create(t, store, "pages/a.md", "# One")
		second := save(t, store, first, "# Two")
		_, err := store.RestoreNote(t.Context(), first.NoteRef, 1, first.Hash, byYou)
		wantError(t, err, projectsfolder.ErrPageChanged)
		third, err := store.RestoreNote(t.Context(), first.NoteRef, 1, second.Hash, byYou)
		if err != nil || third.Version != 3 || third.Hash != first.Hash {
			t.Fatal(third, err)
		}
		if got := kinds(t, store, first.NoteRef); got != "3 restore pages/a.md, 2 save pages/a.md, 1 create pages/a.md" {
			t.Fatal(got)
		}
		if version, _, err := store.ReadNoteVersion(t.Context(), first.NoteRef, 3); err != nil || version.RestoredFrom != 1 || version.Summary != "Restored an earlier version of One" {
			t.Fatal(version, err)
		}
	})

	t.Run("rename keeps the ID and the history", func(t *testing.T) {
		store := open(t)
		first := create(t, store, "pages/a.md", "text")
		create(t, store, "pages/b.md", "")
		_, err := store.RenameNote(t.Context(), first.NoteRef, "pages/B.md", byYou)
		wantError(t, err, projectsfolder.ErrPageExists)
		_, err = store.RenameNote(t.Context(), first.NoteRef, "a.md", byYou)
		wantError(t, err, projectsfolder.ErrBadPageName)
		renamed, err := store.RenameNote(t.Context(), first.NoteRef, "pages/A.md", byYou)
		if err != nil || renamed.ID != first.ID || renamed.Title != "A" || renamed.Hash != first.Hash {
			t.Fatal(renamed, err)
		}
		if same, err := store.RenameNote(t.Context(), first.NoteRef, "pages/A.md", byYou); err != nil || same != renamed {
			t.Fatal(same, err)
		}
		if note, text, err := store.ReadNote(t.Context(), "plan", "pages/A.md"); err != nil || text != "text" || note != renamed {
			t.Fatal(note, text, err)
		}
		_, _, err = store.ReadNote(t.Context(), "plan", "pages/a.md")
		wantError(t, err, projectsfolder.ErrPageNotFound)
		// Somebody who still has the old name open can save, since the text is the one they started from.
		save(t, store, first, "more")
		if got := kinds(t, store, first.NoteRef); got != "3 save pages/A.md, 2 rename pages/A.md, 1 create pages/a.md" {
			t.Fatal(got)
		}
	})

	t.Run("remove frees the name", func(t *testing.T) {
		store := open(t)
		first := create(t, store, "pages/a.md", "old")
		second := save(t, store, first, "newer")
		wantError(t, store.RemoveNote(t.Context(), first.NoteRef, first.Hash, byYou), projectsfolder.ErrPageChanged)
		if err := store.RemoveNote(t.Context(), first.NoteRef, second.Hash, byYou); err != nil {
			t.Fatal(err)
		}
		wantError(t, store.RemoveNote(t.Context(), first.NoteRef, second.Hash, byYou), projectsfolder.ErrPageNotFound)
		_, err := store.SaveNote(t.Context(), first.NoteRef, "x", second.Hash, byYou)
		wantError(t, err, projectsfolder.ErrPageNotFound)
		next := create(t, store, "pages/a.md", "another note")
		if next.ID == first.ID || kinds(t, store, next.NoteRef) != "1 create pages/a.md" {
			t.Fatal(next)
		}
		if got := kinds(t, store, first.NoteRef); got != "3 remove pages/a.md, 2 save pages/a.md, 1 create pages/a.md" {
			t.Fatal(got)
		}
		if version, text, err := store.ReadNoteVersion(t.Context(), first.NoteRef, 3); err != nil || text != "newer" || version.Hash != second.Hash {
			t.Fatal(version, text, err)
		}
		if notes, err := store.ListNotes(t.Context(), "plan"); err != nil || len(notes) != 1 || notes[0] != next {
			t.Fatal(notes, err)
		}
	})

	t.Run("renames, removals and restores in a row keep every text once", func(t *testing.T) {
		store := open(t)
		note := create(t, store, "pages/a.md", "one")
		rename := func(path string) {
			t.Helper()
			var err error
			if note, err = store.RenameNote(t.Context(), note.NoteRef, path, byYou); err != nil {
				t.Fatal(err)
			}
		}
		rename("pages/b.md")
		rename("pages/c.md")
		note = save(t, store, note, "two")
		rename("pages/d.md")
		restored, err := store.RestoreNote(t.Context(), note.NoteRef, 3, note.Hash, byYou)
		if err != nil || restored.Version != 6 || restored.Path != "pages/d.md" {
			t.Fatal(restored, err)
		}
		note = restored
		rename("pages/e.md")
		if _, text, err := store.ReadNote(t.Context(), "plan", "pages/e.md"); err != nil || text != "one" {
			t.Fatal(text, err)
		}
		if err := store.RemoveNote(t.Context(), note.NoteRef, note.Hash, byYou); err != nil {
			t.Fatal(err)
		}
		// A removed note stays removed, and its text stays readable.
		_, err = store.RestoreNote(t.Context(), note.NoteRef, 8, note.Hash, byYou)
		wantError(t, err, projectsfolder.ErrPageNotFound)
		var texts []string
		for number := int64(1); number <= 8; number++ {
			version, text, err := store.ReadNoteVersion(t.Context(), note.NoteRef, number)
			if err != nil {
				t.Fatal(number, err)
			}
			if version.Hash != projectsfolder.DescribePage(version.Path, text, time.Time{}).Hash {
				t.Fatalf("version %d has the hash of another text", number)
			}
			texts = append(texts, version.Kind+" "+text)
		}
		if got := strings.Join(texts, ", "); got != "create one, rename one, rename one, save two, rename two, restore one, rename one, remove one" {
			t.Fatal(got)
		}
		var kept string
		if err := store.(*PostgresStore).db.QueryRowContext(t.Context(), `SELECT string_agg(version::text,' ' ORDER BY version) FROM factory_note_versions WHERE note_id=$1 AND body IS NOT NULL`, note.ID).Scan(&kept); err != nil || kept != "1 4 6" {
			t.Fatal(kept, err)
		}
	})

	t.Run("limits", func(t *testing.T) {
		store := open(t)
		full := create(t, store, "pages/full.md", strings.Repeat("x", projectsfolder.MaxPageBytes))
		for _, bad := range []struct {
			path, text string
			change     NoteChange
			want       error
		}{
			{"pages/a.md", strings.Repeat("x", projectsfolder.MaxPageBytes+1), byYou, projectsfolder.ErrPageTooLarge},
			{"pages/a.md", "a\x00b", byYou, projectsfolder.ErrPageUnsupported},
			{"pages/a.md", "\xff", byYou, projectsfolder.ErrPageUnsupported},
			{"pages/../a.md", "a", byYou, projectsfolder.ErrBadPageName},
			{"pages/FULL.md", "a", byYou, projectsfolder.ErrPageExists},
			{"pages/con.md", "a", byYou, projectsfolder.ErrBadPageName},
			{"pages/a.md", "a", NoteChange{}, projectsfolder.ErrBadInput},
			{"pages/a.md", "a", NoteChange{Actor: projectsfolder.ActorYou, Credits: "forged"}, projectsfolder.ErrBadInput},
		} {
			_, err := store.CreateNote(t.Context(), "plan", bad.path, bad.text, bad.change)
			wantError(t, err, bad.want)
		}
		_, err := store.SaveNote(t.Context(), full.NoteRef, strings.Repeat("y", projectsfolder.MaxPageBytes+1), full.Hash, byYou)
		wantError(t, err, projectsfolder.ErrPageTooLarge)
		for i := 1; i < projectsfolder.MaxNotebookPages; i++ {
			create(t, store, fmt.Sprintf("pages/%d.md", i), "")
		}
		_, err = store.CreateNote(t.Context(), "plan", "pages/last.md", "", byYou)
		wantError(t, err, projectsfolder.ErrNotebookFull)
		if notes, err := store.ListNotes(t.Context(), "plan"); err != nil || len(notes) != projectsfolder.MaxNotebookPages {
			t.Fatal("a refused note was kept", len(notes), err)
		}
		if got := kinds(t, store, full.NoteRef); got != "1 create pages/full.md" {
			t.Fatal(got)
		}
		// A full notebook still takes changes.
		for i := range projectsfolder.MaxHistoryVersions - 1 {
			full = save(t, store, full, fmt.Sprint(i))
		}
		if full, err = store.RenameNote(t.Context(), full.NoteRef, "pages/last.md", byYou); err != nil {
			t.Fatal(err)
		}
		if versions, more, err := store.NoteHistory(t.Context(), full.NoteRef); err != nil || !more || len(versions) != projectsfolder.MaxHistoryVersions || versions[0].Version != full.Version {
			t.Fatal(len(versions), more, err)
		}
	})

	begin := func(t *testing.T, store NoteStore, key, name string) {
		t.Helper()
		if err := store.BeginNoteFile(t.Context(), NoteFile{Key: key, Notebook: "plan", Kind: NotePicture, Name: name, MediaType: "image/png", SHA256: "sum", Size: 42}); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(t *testing.T, store NoteStore, key, name string) {
		t.Helper()
		begin(t, store, key, name)
		if err := store.PublishNoteFile(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	ready := func(t *testing.T, store NoteStore) string {
		t.Helper()
		files, err := store.ReadyNoteFiles(t.Context(), "plan")
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, file := range files {
			keys = append(keys, file.Key)
		}
		return strings.Join(keys, " ")
	}
	expired := func(t *testing.T, store NoteStore, days int) string {
		t.Helper()
		keys, err := store.ExpiredNoteFiles(t.Context(), time.Now().Add(time.Duration(days)*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(keys)
		return strings.Join(keys, " ")
	}

	t.Run("a file is pending, ready, then deleted", func(t *testing.T) {
		store := open(t)
		begin(t, store, "k1", "a.png")
		if got := ready(t, store); got != "" {
			t.Fatal(got)
		}
		if err := store.PublishNoteFile(t.Context(), "k1"); err != nil {
			t.Fatal(err)
		}
		files, err := store.ReadyNoteFiles(t.Context(), "plan")
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
		if file := files[0]; file.CreatedAt.IsZero() || file.ChangedAt.Before(file.CreatedAt) || file.Name != "a.png" || file.Kind != NotePicture || file.MediaType != "image/png" || file.SHA256 != "sum" || file.Size != 42 {
			t.Fatalf("%+v", file)
		}
		wantError(t, store.PublishNoteFile(t.Context(), "k1"), errFileState)
		wantError(t, store.PublishNoteFile(t.Context(), "missing"), errFileState)
		good := NoteFile{Key: "k2", Notebook: "plan", Kind: NotePicture, Name: "b.png"}
		for _, bad := range []struct {
			change func(*NoteFile)
			want   error
		}{
			{func(f *NoteFile) { f.Key = "k1" }, errFileState},
			{func(f *NoteFile) { f.Name = "A.png" }, ErrNoteFileExists},
			{func(f *NoteFile) { f.Name = "a.pdf" }, projectsfolder.ErrBadPictureName},
			{func(f *NoteFile) { f.Size = projectsfolder.MaxPictureBytes + 1 }, projectsfolder.ErrPictureTooLarge},
			{func(f *NoteFile) { f.Kind = NoteSource }, projectsfolder.ErrBadSourceName},
			{func(f *NoteFile) { f.Kind = "else" }, projectsfolder.ErrBadInput},
			{func(f *NoteFile) { f.Notebook = "on-a-worker" }, ErrNotebookNotInDatabase},
		} {
			file := good
			bad.change(&file)
			wantError(t, store.BeginNoteFile(t.Context(), file), bad.want)
		}
		// The key alone does not reach a file of another notebook.
		wantError(t, store.DeleteNoteFile(t.Context(), "other", "k1"), errFileState)
		if got := ready(t, store); got != "k1" {
			t.Fatal(got)
		}
		for range 2 {
			if err := store.DeleteNoteFile(t.Context(), "plan", "k1"); err != nil {
				t.Fatal(err)
			}
		}
		publish(t, store, "k3", "a.png")
		if got := ready(t, store); got != "k3" {
			t.Fatal(got)
		}
		if early, late := expired(t, store, 6), expired(t, store, 8); early != "" || late != "k1" {
			t.Fatalf("%q %q", early, late)
		}
	})

	t.Run("a notebook takes only so many pictures", func(t *testing.T) {
		store := open(t)
		for i := 1; i < projectsfolder.MaxNotebookPictures; i++ {
			publish(t, store, fmt.Sprint("k", i), fmt.Sprintf("%d.png", i))
		}
		begin(t, store, "last", "last.png")
		begin(t, store, "late", "late.png")
		if err := store.PublishNoteFile(t.Context(), "last"); err != nil {
			t.Fatal(err)
		}
		wantError(t, store.PublishNoteFile(t.Context(), "late"), projectsfolder.ErrPicturesFull)
		wantError(t, store.BeginNoteFile(t.Context(), NoteFile{Key: "more", Notebook: "plan", Kind: NotePicture, Name: "more.png"}), projectsfolder.ErrPicturesFull)
		// The limit is for pictures only.
		source := NoteFile{Key: "source", Notebook: "plan", Kind: NoteSource, Name: "report.pdf", Size: projectsfolder.MaxSourceBytes + 1}
		wantError(t, store.BeginNoteFile(t.Context(), source), projectsfolder.ErrSourceUploadTooLarge)
		source.Size--
		if err := store.BeginNoteFile(t.Context(), source); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an interrupted upload does not hold its name", func(t *testing.T) {
		store := open(t)
		begin(t, store, "lost", "a.png")
		begin(t, store, "slow", "a.png")
		publish(t, store, "again", "a.png")
		wantError(t, store.PublishNoteFile(t.Context(), "slow"), ErrNoteFileExists)
		if got := expired(t, store, 6); got != "" {
			t.Fatal(got)
		}
		if got := expired(t, store, 8); got != "lost slow" {
			t.Fatal(got)
		}
		wantError(t, store.PublishNoteFile(t.Context(), "lost"), errFileState)
		for range 2 {
			if err := store.ForgetNoteFile(t.Context(), "lost"); err != nil {
				t.Fatal(err)
			}
		}
		// Bytes that could not be removed are offered again.
		if got := expired(t, store, 8); got != "slow" {
			t.Fatal(got)
		}
	})

	t.Run("cleanup keeps the files of kept versions", func(t *testing.T) {
		store := open(t)
		publish(t, store, "shown", "my plan.png")
		publish(t, store, "loose", "loose.png")
		note := create(t, store, "pages/a.md", "![](my%20plan.png) ![](later.png) `![](loose.png)`")
		publish(t, store, "later", "later.png") // the note named it first
		save(t, store, note, "no pictures")
		for _, key := range []string{"shown", "later", "loose"} {
			if err := store.DeleteNoteFile(t.Context(), "plan", key); err != nil {
				t.Fatal(err)
			}
		}
		if got := ready(t, store); got != "" {
			t.Fatal(got)
		}
		if got := expired(t, store, 1000); got != "loose" {
			t.Fatalf("cleanup would remove %q", got)
		}
		if err := store.ForgetNoteFile(t.Context(), "shown"); err != nil {
			t.Fatal(err)
		}
		// The name is free, and the earlier version keeps its own picture.
		publish(t, store, "new", "my plan.png")
	})

	t.Run("restore brings back the pictures of the version", func(t *testing.T) {
		store := open(t)
		remove := func(key string) {
			t.Helper()
			if err := store.DeleteNoteFile(t.Context(), "plan", key); err != nil {
				t.Fatal(err)
			}
		}
		publish(t, store, "gone", "gone.png")
		publish(t, store, "old", "same.png")
		publish(t, store, "never", "never.png")
		first := create(t, store, "pages/a.md", "![](gone.png) ![](same.png)")
		present := save(t, store, first, "no pictures")
		for _, key := range []string{"gone", "old", "never"} {
			remove(key)
		}
		publish(t, store, "new", "Same.png") // the same file on some computers
		_, err := store.RestoreNote(t.Context(), first.NoteRef, 1, first.Hash, byYou)
		wantError(t, err, projectsfolder.ErrPageChanged)
		if got := ready(t, store); got != "new" {
			t.Fatalf("a refused restore left %q", got)
		}
		if _, err := store.RestoreNote(t.Context(), first.NoteRef, 1, present.Hash, byYou); err != nil {
			t.Fatal(err)
		}
		if got := ready(t, store); got != "new gone" {
			t.Fatal(got)
		}
		// Also when the text is the present one, and only the picture is missing. Of two deleted pictures the last wins.
		remove("gone")
		publish(t, store, "later", "gone.png")
		remove("later")
		if again, err := store.RestoreNote(t.Context(), first.NoteRef, 3, first.Hash, byYou); err != nil || again.Version != 3 {
			t.Fatal(again, err)
		}
		if got := ready(t, store); got != "new later" {
			t.Fatal(got)
		}
		if got := expired(t, store, 1000); got != "never" {
			t.Fatalf("cleanup would remove %q", got)
		}
	})
}

func TestNotesNeedPostgres(t *testing.T) {
	memory := testManager(t, testConfig())
	t.Cleanup(memory.Close)
	for _, store := range []any{memory, &SQLiteStore{}} {
		if _, err := Notes(store); !errors.Is(err, ErrNotesUnsupported) {
			t.Fatalf("%T: %v", store, err)
		}
	}
}

func TestPostgresNoteChangeIsWholeOrNothing(t *testing.T) {
	store := postgresTicketStore(t)
	if err := store.CreateNotebook(t.Context(), "plan", "Plan"); err != nil {
		t.Fatal(err)
	}
	first, err := store.CreateNote(t.Context(), "plan", "pages/a.md", "start", byYou)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ALTER TABLE factory_note_versions ADD CHECK (summary<>'stop here')`); err != nil {
		t.Fatal(err)
	}
	change := byYou
	change.Summary = "stop here"
	if _, err := store.SaveNote(t.Context(), first.NoteRef, "half", first.Hash, change); err == nil {
		t.Fatal("the save went through")
	}
	if note, text, err := store.ReadNote(t.Context(), "plan", "pages/a.md"); err != nil || note != first || text != "start" {
		t.Fatal(note, text, err)
	}
}

func TestPostgresNotesAfterARestart(t *testing.T) {
	store := postgresTicketStore(t)
	note := noteWithPicture(t, store)
	change := NoteChange{Actor: projectsfolder.ActorFactory, RunID: "job-1", Summary: "Add beds",
		Credits: projectsfolder.EncodeContributors([]projectsfolder.Contribution{{Person: "mira", Name: "Mira", Agent: "claude"}})}
	saved, err := store.SaveNote(t.Context(), note.NoteRef, "![](a.png)", note.Hash, change)
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := store.NoteHistory(t.Context(), note.NoteRef)
	if err != nil {
		t.Fatal(err)
	}
	db := postgresDBForSchema(t, postgrestest.URL(t), currentTestSchema(t, store.db))
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	_, _, err = store.ReadNote(t.Context(), "plan", note.Path)
	wantError(t, err, ErrManagerClosed)
	_, err = store.SaveNote(t.Context(), note.NoteRef, "late", saved.Hash, byYou)
	wantError(t, err, ErrManagerClosed)

	store, err = NewPostgresStore(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	if got, text, err := store.ReadNote(t.Context(), "plan", note.Path); err != nil || got != saved || text != "![](a.png)" {
		t.Fatal(got, text, err)
	}
	scan, cut, err := store.ScanNotes(t.Context(), []string{"plan"}, projectsfolder.MaxSearchBytes)
	if err != nil || cut || len(scan) != 1 || scan[0].Note != saved || scan[0].Text == nil || *scan[0].Text != "![](a.png)" {
		t.Fatalf("scan after restart: %+v, truncated %v, %v", scan, cut, err)
	}
	after, more, err := store.NoteHistory(t.Context(), note.NoteRef)
	if err != nil || more || !slices.Equal(after, before) || after[0].NoteChange != change {
		t.Fatalf("history %+v, want %+v: %v", after, before, err)
	}
	if got := readyKeys(t, store); !slices.Equal(got, []string{"shown"}) {
		t.Fatal(got)
	}
	if next, err := store.SaveNote(t.Context(), note.NoteRef, "on", saved.Hash, byYou); err != nil || next.Version != 3 {
		t.Fatal(next, err)
	}
}

func TestPostgresNotesReportCanceledAndFailedQueries(t *testing.T) {
	store := postgresTicketStore(t)
	note := noteWithPicture(t, store)
	calls := func(ctx context.Context) map[string]error {
		_, _, read := store.ReadNote(ctx, "plan", note.Path)
		_, list := store.ListNotes(ctx, "plan")
		_, _, history := store.NoteHistory(ctx, note.NoteRef)
		_, _, title := store.NotebookTitle(ctx, "plan")
		_, homes := store.NotebookHomes(ctx, "plan")
		_, create := store.CreateNote(ctx, "plan", "pages/b.md", "b", byYou)
		_, save := store.SaveNote(ctx, note.NoteRef, "late", note.Hash, byYou)
		_, restore := store.RestoreNote(ctx, note.NoteRef, 1, note.Hash, byYou)
		return map[string]error{"read": read, "list": list, "history": history, "title": title, "homes": homes, "create": create, "save": save, "restore": restore}
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	for name, err := range calls(stopped) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s of a request that ended: %v", name, err)
		}
	}
	if _, err := store.db.Exec(`ALTER TABLE factory_notebook_homes RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	// A failure is never told as a note or a notebook that is not there.
	for name, err := range calls(t.Context()) {
		// 42P01 is PostgreSQL's code for a table that does not exist.
		if failed := (*pgconn.PgError)(nil); !errors.As(err, &failed) || failed.Code != "42P01" {
			t.Errorf("%s without the database: %v", name, err)
		}
	}
	if _, err := store.db.Exec(`ALTER TABLE away RENAME TO factory_notebook_homes`); err != nil {
		t.Fatal(err)
	}
	if notes, err := store.ListNotes(t.Context(), "plan"); err != nil || len(notes) != 1 || notes[0] != note {
		t.Fatal("a failed change was kept", notes, err)
	}
}

func TestPostgresNotesAnswerOnlyInTheirHome(t *testing.T) {
	store := postgresTicketStore(t)
	note := noteWithPicture(t, store)
	ctx := t.Context()
	file := NoteFile{Key: "waiting", Notebook: "plan", Kind: NotePicture, Name: "b.png"}
	if err := store.BeginNoteFile(ctx, file); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(NoteFileKeep + time.Hour)
	for _, state := range []string{"copying", "frozen", "ready"} {
		if _, err := store.db.Exec(`UPDATE factory_notebook_homes SET home='worker',state=$1 WHERE notebook='plan'`, state); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := store.NotebookTitle(ctx, "plan"); err != nil || ok {
			t.Fatal(ok, err)
		}
		var moving []NotebookHome
		if state != "ready" {
			moving = []NotebookHome{{Notebook: "plan", Title: "Plan", Copying: true}}
		}
		wantHomes(t, store, moving)
		for name, call := range map[string]func() error{
			"list":    func() error { _, err := store.ListNotes(ctx, "plan"); return err },
			"read":    func() error { _, _, err := store.ReadNote(ctx, "plan", note.Path); return err },
			"history": func() error { _, _, err := store.NoteHistory(ctx, note.NoteRef); return err },
			"version": func() error { _, _, err := store.ReadNoteVersion(ctx, note.NoteRef, 1); return err },
			"files":   func() error { _, err := store.ReadyNoteFiles(ctx, "plan"); return err },
			"create":  func() error { _, err := store.CreateNote(ctx, "plan", "pages/b.md", "b", byYou); return err },
			"save":    func() error { _, err := store.SaveNote(ctx, note.NoteRef, "b", note.Hash, byYou); return err },
			"restore": func() error { _, err := store.RestoreNote(ctx, note.NoteRef, 1, note.Hash, byYou); return err },
			"publish": func() error { return store.PublishNoteFile(ctx, "waiting") },
			"delete":  func() error { return store.DeleteNoteFile(ctx, "plan", "shown") },
			"forget":  func() error { return store.ForgetNoteFile(ctx, "waiting") },
		} {
			if err := call(); !errors.Is(err, ErrNotebookNotInDatabase) {
				t.Errorf("%s while %s on a Worker: %v", name, state, err)
			}
		}
		if keys, err := store.ExpiredNoteFiles(ctx, later); err != nil || len(keys) != 0 {
			t.Fatalf("cleanup while %s on a Worker: %v %v", state, keys, err)
		}
	}
	if _, err := store.db.Exec(`UPDATE factory_notebook_homes SET home='database' WHERE notebook='plan'`); err != nil {
		t.Fatal(err)
	}
	if keys, err := store.ExpiredNoteFiles(ctx, later); err != nil || !slices.Equal(keys, []string{"waiting"}) {
		t.Fatal(keys, err)
	}
	wantHomes(t, store, []NotebookHome{{Notebook: "plan", Title: "Plan"}})
	if err := store.CreateNotebook(ctx, "a-list", "A list"); err != nil {
		t.Fatal(err)
	}
	wantHomes(t, store, []NotebookHome{{Notebook: "plan", Title: "Plan"}}, "plan", "unknown")
	wantHomes(t, store, nil, "unknown")
	wantHomes(t, store, []NotebookHome{{Notebook: "a-list", Title: "A list"}, {Notebook: "plan", Title: "Plan"}})
}

func wantHomes(t *testing.T, store *PostgresStore, want []NotebookHome, only ...string) {
	t.Helper()
	if homes, err := store.NotebookHomes(t.Context(), only...); err != nil || !slices.Equal(homes, want) {
		t.Errorf("homes of %q = %+v %v, want %+v", only, homes, err, want)
	}
}

// noteWithPicture makes the notebook "plan" with one note, and the ready picture a.png with the key "shown", which the
// note does not show yet.
func noteWithPicture(t *testing.T, store *PostgresStore) Note {
	t.Helper()
	if err := store.CreateNotebook(t.Context(), "plan", "Plan"); err != nil {
		t.Fatal(err)
	}
	if err := store.BeginNoteFile(t.Context(), NoteFile{Key: "shown", Notebook: "plan", Kind: NotePicture, Name: "a.png"}); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishNoteFile(t.Context(), "shown"); err != nil {
		t.Fatal(err)
	}
	note, err := store.CreateNote(t.Context(), "plan", "pages/a.md", "start", byYou)
	if err != nil {
		t.Fatal(err)
	}
	return note
}
