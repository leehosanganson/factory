package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestKeptFilesNamesTheRenamedAndTheChangedFiles(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	mustAddPicture(t, folder, name, uploadOne, "Old.png", pngOf(100, "old"))
	publishTestResult(t, dir, testShortID, func() {
		for from, to := range map[string]string{"welcome.md": "Café – Plan.md", "Old.png": "New.png"} {
			if err := os.Rename(filepath.Join(dir, "pages", from), filepath.Join(dir, "pages", to)); err != nil {
				t.Fatal(err)
			}
		}
		// The page also changed a little. The page extra.md goes, and another with other text comes.
		writeFile(t, filepath.Join(dir, "pages", "Café – Plan.md"), "# Plan\n\none\ntwo\nthree\nfour\n")
		writeFile(t, filepath.Join(dir, "pages", "other.md"), "Nothing like the page that went away.\n")
		if err := os.Remove(filepath.Join(dir, "pages", "extra.md")); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := folder.KeptFiles(ctx, name, testShortID); !errors.Is(err, ErrResultNotKept) {
		t.Fatalf("before the keep: %v", err)
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Rename"); err != nil {
		t.Fatal(err)
	}
	want := []Rename{{From: "Old.png", To: "New.png"}, {From: "welcome.md", To: "Café – Plan.md"}}
	check := func() {
		t.Helper()
		kept, err := folder.KeptFiles(ctx, name, testShortID)
		got, changed := kept.Renamed, kept.Changed
		slices.SortFunc(got, func(a, b Rename) int { return len(a.From) - len(b.From) })
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("renames = %+v, %v, want %+v", got, err, want)
		}
		if !slices.Equal(changed, []string{"Café – Plan.md", "other.md"}) {
			t.Fatalf("changed = %q", changed)
		}
		if !slices.Equal(kept.Added, []string{"other.md"}) || !slices.Equal(kept.Removed, []string{"extra.md"}) {
			t.Fatalf("added = %q, removed = %q", kept.Added, kept.Removed)
		}
	}
	check()
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatal(err)
	}
	check()
}
