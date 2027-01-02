package restapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// noteStoreAnswers runs one sequence of note calls and writes down what a caller of the store can see: each error, and
// the path, title, hash, version and kinds of what comes back. Time stamps and IDs differ between the two stores.
func noteStoreAnswers(ctx context.Context, store restjobs.NoteStore) []string {
	var seen []string
	say := func(step string, err error, what ...any) {
		seen = append(seen, fmt.Sprintf("%s: %v %v", step, errorName(err), what))
	}
	sayNote := func(step string, note restjobs.Note, err error) {
		say(step, err, note.Path, note.Title, note.Hash, note.Version)
	}
	change := restjobs.NoteChange{Actor: projectsfolder.ActorYou}
	say("create notebook", store.CreateNotebook(ctx, "garden", "Garden"))
	say("create it again", store.CreateNotebook(ctx, "garden", "Other"))
	title, ok, err := store.NotebookTitle(ctx, "garden")
	say("title", err, title, ok)
	_, ok, err = store.NotebookTitle(ctx, "missing")
	say("no title", err, ok)

	first, err := store.CreateNote(ctx, "garden", "pages/Beds.md", "# Beds\n", change)
	sayNote("create", first, err)
	note, err := store.CreateNote(ctx, "garden", "pages/Beds.md", "# Beds\n", change)
	sayNote("create the same again", note, err)
	note, err = store.CreateNote(ctx, "garden", "pages/Beds.md", "# Other\n", change)
	say("create another text under the name", err, note.Path)
	note, err = store.CreateNote(ctx, "garden", "pages/beds.md", "# Beds\n", change)
	say("create a name that differs in capitals", err, note.Path)
	note, err = store.CreateNote(ctx, "garden", "pages/../x.md", "x", change)
	say("create a bad name", err, note.Path)
	note, err = store.CreateNote(ctx, "garden", "pages/Big.md", string(make([]byte, projectsfolder.MaxPageBytes+1)), change)
	say("create too much text", err, note.Path)
	_, _, err = store.ReadNote(ctx, "garden", "pages/Gone.md")
	say("read a missing page", err)

	note, err = store.SaveNote(ctx, first.NoteRef, "# Beds\n\nTwo.\n", first.Hash, change)
	sayNote("save", note, err)
	stale, err := store.SaveNote(ctx, first.NoteRef, "# Beds\n\nThree.\n", first.Hash, change)
	say("save on an old base", err, stale.Version)
	same, err := store.SaveNote(ctx, first.NoteRef, "# Beds\n\nTwo.\n", first.Hash, change)
	sayNote("save the text it has", same, err)
	restored, err := store.RestoreNote(ctx, first.NoteRef, 1, note.Hash, change)
	sayNote("restore", restored, err)
	_, err = store.RestoreNote(ctx, first.NoteRef, 1, note.Hash, change)
	say("restore the text it has", err)
	_, err = store.RestoreNote(ctx, first.NoteRef, 2, note.Hash, change)
	say("restore on an old base", err)
	_, err = store.RestoreNote(ctx, first.NoteRef, 9, restored.Hash, change)
	say("restore a missing version", err)
	_, text, err := store.ReadNote(ctx, "garden", "pages/Beds.md")
	say("read", err, text)

	history, truncated, err := store.NoteHistory(ctx, first.NoteRef)
	var versions []string
	for _, version := range history {
		versions = append(versions, fmt.Sprint(version.Version, " ", version.Path, " ", version.Kind, " ", version.Actor))
	}
	say("history", err, versions, truncated)
	version, text, err := store.ReadNoteVersion(ctx, first.NoteRef, 2)
	say("read version 2", err, version.Version, version.Kind, text)
	_, _, err = store.ReadNoteVersion(ctx, first.NoteRef, 4)
	say("read a missing version", err)

	for i := 1; ; i++ {
		if _, err := store.CreateNote(ctx, "garden", fmt.Sprintf("pages/Page %d.md", i), "", change); err != nil {
			say("fill the notebook", err, i)
			break
		}
	}
	list, err := store.ListNotes(ctx, "garden")
	say("list", err, len(list), slices.ContainsFunc(list, func(n restjobs.Note) bool { return n.Path == "pages/Beds.md" }))
	return seen
}

// errorName names an error of the store the way a handler tells them apart.
func errorName(err error) string {
	for _, known := range []error{restjobs.ErrNotebookExists, projectsfolder.ErrPageExists, projectsfolder.ErrBadPageName, projectsfolder.ErrPageTooLarge,
		projectsfolder.ErrPageNotFound, projectsfolder.ErrPageChanged, projectsfolder.ErrVersionNotFound, projectsfolder.ErrNotebookFull} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return "ok"
}

func TestPostgresMemoryNotesAnswerLikeTheDatabase(t *testing.T) {
	store, _ := newPostgresAPIDatabase(t, 4, restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	database, memory := noteStoreAnswers(t.Context(), store), noteStoreAnswers(t.Context(), newMemoryNotes(nil))
	for i := range max(len(database), len(memory)) {
		var d, m string
		if i < len(database) {
			d = database[i]
		}
		if i < len(memory) {
			m = memory[i]
		}
		if d != m {
			t.Errorf("the database answers %q\n  memoryNotes answers %q", d, m)
		}
	}
}
