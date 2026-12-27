package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSettledResultsNameTheRenamedPages(t *testing.T) {
	ctx := context.Background()
	rename := func(dir string) {
		if err := os.Rename(filepath.Join(dir, "pages", "welcome.md"), filepath.Join(dir, "pages", "Trip.md")); err != nil {
			t.Fatal(err)
		}
	}
	const kept = `{"done":true,"renamed":[{"from":"welcome.md","to":"Trip.md"}]}`
	for _, kind := range []string{"keep", "keep_supported"} {
		root := t.TempDir()
		name, dir := createRuntimeNotebook(t, root)
		publishRuntimeResult(t, dir, "1a2b3c4d", rename)
		args := map[string]string{"short_id": "1a2b3c4d", "request": "Rename"}
		if got := deliverNow(ctx, root, notebookCallFor(t, "k1", kind, name, args)); !got.OK || string(got.Data) != kept {
			t.Errorf("%s = %+v %s", kind, got, got.Data)
		}
		if got := deliverNow(ctx, root, notebookCallFor(t, "b1", "restore_before", name, args)); !got.OK || string(got.Data) != `{"done":true,"renamed":[{"from":"Trip.md","to":"welcome.md"}]}` {
			t.Errorf("restore_before after %s = %+v %s", kind, got, got.Data)
		}
	}
	for choice, want := range map[string]string{"factory": kept, "mine": `{"done":true}`} {
		root := t.TempDir()
		name, dir := createRuntimeNotebook(t, root)
		publishRuntimeResult(t, dir, "1a2b3c4d", rename)
		// The person's own edit of the page clashes with the rename.
		page := filepath.Join(dir, "pages", "welcome.md")
		text, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(page, append(text, "\nMine.\n"...), 0o644); err != nil {
			t.Fatal(err)
		}
		args := map[string]string{"short_id": "1a2b3c4d", "request": "Rename", "choice": choice}
		if got := deliverNow(ctx, root, notebookCallFor(t, "c1", "choose", name, args)); !got.OK || string(got.Data) != want {
			t.Errorf("choose %s = %+v %s", choice, got, got.Data)
		}
	}
}
