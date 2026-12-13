package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportPagesReturnsTheListedPagesWithTheirText(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Export", "blank")
	dir := notebookDirFor(root, name)
	if err := os.RemoveAll(filepath.Join(dir, "pages")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "pages"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "pages", "plan.md"), "# Plan\n\nKitchen first.\n")
	writeFile(t, filepath.Join(dir, "pages", "a.md"), "# A\n")
	writeFile(t, filepath.Join(dir, "pages", "notes.txt"), "not a page")
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeFile(t, outside, "# Outside\n")
	if err := os.Symlink(outside, filepath.Join(dir, "pages", "link.md")); err != nil {
		t.Fatal(err)
	}

	pages, err := folder.ExportPages(ctx, name)
	if err != nil {
		t.Fatalf("ExportPages: %v", err)
	}
	want := []PageText{{File: "a.md", Content: "# A\n"}, {File: "plan.md", Content: "# Plan\n\nKitchen first.\n"}}
	if len(pages) != len(want) {
		t.Fatalf("pages = %+v, want %+v", pages, want)
	}
	for i := range want {
		if pages[i] != want[i] {
			t.Fatalf("pages[%d] = %+v, want %+v", i, pages[i], want[i])
		}
	}
}

func TestExportPagesRefusesANotebookTooLargeForOneFile(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Big", "blank")
	dir := notebookDirFor(root, name)
	if err := os.RemoveAll(filepath.Join(dir, "pages")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "pages"), 0o755); err != nil {
		t.Fatal(err)
	}
	page := strings.Repeat("a", 250<<10)
	for _, file := range []string{"one.md", "two.md", "three.md", "four.md"} {
		writeFile(t, filepath.Join(dir, "pages", file), page)
	}
	if _, err := folder.ExportPages(ctx, name); !errors.Is(err, ErrNotebookTooLarge) {
		t.Fatalf("ExportPages of 1000 KB: err = %v, want ErrNotebookTooLarge", err)
	}
}
