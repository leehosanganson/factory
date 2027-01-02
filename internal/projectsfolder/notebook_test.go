package projectsfolder

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// notebookWordings are the words a notebook message must never show a person.
var notebookWordings = regexp.MustCompile(`(?i)\b(chat|chatbot|assistant|repository|repo|branch|commit|merge|conflict|revert|diff|git|version control|pull request|ask (factory|the agent|an agent))\b`)

// folderNotebookForTest makes a notebook kept in the projects folder, as an older Factory made them, and returns its name.
func folderNotebookForTest(t *testing.T, folder *Folder, root, name, title string) string {
	t.Helper()
	if err := folder.NewEmpty(context.Background(), name); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(NotebookMeta{Kind: NotebookKind, Title: title, Template: "blank", Version: notebookVersion})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, name, notebookPagesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, name, ".factory"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, name, notebookMetaPath), string(meta))
	return name
}

// notesOf is a notebook as the database gives it: its pages in name order, and their text by path.
type notesOf struct {
	list     PageList
	contents map[string]string
}

func pagesOf(pages map[string]string) notesOf {
	notes := notesOf{contents: pages}
	for _, path := range slices.Sorted(maps.Keys(pages)) {
		notes.list.Pages = append(notes.list.Pages, DescribePage(path, pages[path], time.Unix(1, 0)))
	}
	return notes
}

// A folder notebook is known by its marker file alone. A broken one is reported as a plain project.
func TestAFolderNotebookIsKnownByItsMarkerFile(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := folderNotebookForTest(t, folder, root, "broken", "Broken")
	if meta, ok, err := folder.ReadNotebookMeta(name); err != nil || !ok || meta.Title != "Broken" {
		t.Fatalf("meta %+v ok=%v err=%v", meta, ok, err)
	}
	if project := stateOf(t, folder, name); project.Kind != NotebookKind || project.Title != "Broken" {
		t.Fatalf("scan: %+v", project)
	}
	meta := filepath.Join(root, name, notebookMetaPath)
	cases := map[string]string{
		"malformed":   "{not json",
		"wrong kind":  `{"kind":"project","title":"Broken","template":"blank","version":1}`,
		"wrong ver":   `{"kind":"notebook","title":"Broken","template":"blank","version":2}`,
		"empty title": `{"kind":"notebook","title":"","template":"blank","version":1}`,
		"oversize":    `{"kind":"notebook","title":"Broken","template":"blank","version":1,"pad":"` + strings.Repeat("x", 5000) + `"}`,
	}
	for label, content := range cases {
		writeFile(t, meta, content)
		_, ok, err := folder.ReadNotebookMeta(name)
		if err != nil || ok {
			t.Fatalf("%s: ok=%v err=%v, want not a notebook", label, ok, err)
		}
		if project := stateOf(t, folder, name); project.Kind != "" || project.Title != "" {
			t.Fatalf("%s: scan still reports a notebook: %+v", label, project)
		}
	}
	if err := os.Remove(meta); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, name, ".factory")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, name, ".factory")); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := folder.ReadNotebookMeta(name); err != nil || ok {
		t.Fatalf("linked marker folder: ok=%v err=%v", ok, err)
	}
}

func TestNotebookErrorsAndTemplatesUsePlainWords(t *testing.T) {
	for _, err := range append(NotebookErrors, ErrVersionNotFound) {
		if notebookWordings.MatchString(err.Error()) {
			t.Fatalf("notebook message %q uses a banned word", err.Error())
		}
	}
	for _, text := range []string{problemLarge, problemText, problemLink, problemFolder, problemPageName} {
		if notebookWordings.MatchString(text) {
			t.Fatalf("notebook message %q uses a banned word", text)
		}
	}
	for _, id := range NotebookTemplateIDs() {
		pages, err := NotebookTemplatePages(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, page := range pages {
			if notebookWordings.MatchString(page.Content) {
				t.Fatalf("template %s page %s uses a banned word", id, page.Path)
			}
		}
	}
}

// A notebook in the old folder format is never set up, run, published into or changed, even when a result for it was
// saved before it became one.
func TestAFolderNotebookIsNeverChangedAsAProject(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	dir := newProject(t, root, "notes")
	jobA, commitA := jobRepo(t, dir, "a.md")
	if err := folder.PublishFrom(ctx, "notes", jobA, commitA, "aaaa1111", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	jobB, commitB := jobRepo(t, dir, "b.md")
	if err := folder.PublishFrom(ctx, "notes", jobB, commitB, "bbbb2222", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(ctx, "notes", "aaaa1111"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, notebookMetaPath), `{"kind":"notebook","title":"Notes","template":"blank","version":1}`)
	// Ignored, so the project stays clean and only the marker can stop the steps below.
	writeFile(t, filepath.Join(dir, ".git", "info", "exclude"), ".factory/\n")
	head, refs := testGit(t, dir, "rev-parse", "HEAD"), testGit(t, dir, "show-ref")
	jobC, commitC := jobRepo(t, dir, "c.md")
	steps := map[string]error{
		"undo":    folder.Undo(ctx, "notes", "aaaa1111"),
		"apply":   folder.ApplyHere(ctx, "notes", "bbbb2222", "main"),
		"publish": folder.Publish(ctx, "notes", jobC, commitC, "cccc3333"),
		"set up":  folder.SetUp(ctx, "notes"),
	}
	for step, err := range steps {
		if !errors.Is(err, ErrFolderNotebook) {
			t.Errorf("%s: %v, want %v", step, err, ErrFolderNotebook)
		}
	}
	if _, err := folder.Ready(ctx, "notes"); err == nil {
		t.Error("a folder notebook is ready for a job")
	}
	if project := stateOf(t, folder, "notes"); project.State != StateUnsupported || project.Kind != NotebookKind || project.Title != "Notes" {
		t.Errorf("scan: %+v", project)
	}
	if testGit(t, dir, "rev-parse", "HEAD") != head || testGit(t, dir, "show-ref") != refs {
		t.Error("the notebook's history changed")
	}
}

// A notebook folder without version control is reported as unsupported, and setting it up does not make it a project.
func TestAFolderNotebookWithoutGitIsNeverSetUp(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	writeFile(t, filepath.Join(root, "notes", notebookMetaPath), `{"kind":"notebook","title":"Notes","template":"blank","version":1}`)
	writeFile(t, filepath.Join(root, "notes", notebookPagesDir, "plan.md"), "# Plan\n")
	if project := stateOf(t, folder, "notes"); project.State != StateUnsupported || project.Kind != NotebookKind {
		t.Fatalf("scan: %+v, want an unsupported notebook", project)
	}
	if err := folder.SetUp(context.Background(), "notes"); !errors.Is(err, ErrFolderNotebook) {
		t.Fatalf("set up: %v, want %v", err, ErrFolderNotebook)
	}
	if _, err := os.Lstat(filepath.Join(root, "notes", ".git")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("set up left version control behind: %v", err)
	}
}

// Notebook metadata that cannot be read is never taken for a plain project.
func TestUnreadableNotebookMetadataIsNotSafeToUse(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	marker := filepath.Join(root, "notes", ".factory")
	writeFile(t, filepath.Join(root, "notes", notebookMetaPath), `{"kind":"notebook","title":"Notes","template":"blank","version":1}`)
	if err := os.Chmod(marker, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(marker, 0o755) })
	if _, ok, err := folder.ReadNotebookMeta("notes"); err == nil {
		t.Fatalf("ok=%v with no error, want an error", ok)
	}
	if project := stateOf(t, folder, "notes"); project.State != StateUnsupported {
		t.Fatalf("scan: %+v, want unsupported", project)
	}
	if err := folder.SetUp(context.Background(), "notes"); !errors.Is(err, ErrFolderNotebook) {
		t.Fatalf("set up: %v, want %v", err, ErrFolderNotebook)
	}
	if _, err := os.Lstat(filepath.Join(root, "notes", ".git")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("set up made version control: %v", err)
	}
}
