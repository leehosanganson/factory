package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The earlier change reaches the follow-up's workspace as a patch, and the notebook keeps its own version.
func TestPrepareFollowupWritesTheEarlierChangeAsAPatch(t *testing.T) {
	folder, name, dir := resultFixture(t)
	headBefore := testGit(t, dir, "rev-parse", "HEAD")
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))

	dest := t.TempDir()
	if err := folder.PrepareFollowup(context.Background(), name, testShortID, dest); err != nil {
		t.Fatal(err)
	}
	patch, err := os.ReadFile(filepath.Join(dest, FollowupDirName, "previous.diff"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"+TWO", "+FOUR", "pages/new.md", "-# Extra"} {
		if !strings.Contains(string(patch), want) {
			t.Fatalf("patch lacks %q:\n%s", want, patch)
		}
	}
	if got := testGit(t, dir, "rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("notebook moved from %s to %s", headBefore, got)
	}
	if err := folder.PrepareFollowup(context.Background(), name, "ffffffff", t.TempDir()); !errors.Is(err, ErrResultMissing) {
		t.Fatalf("missing result err = %v", err)
	}
}

// Only results nobody has settled count as waiting, so a kept or discarded result leaves the list.
func TestWaitingResultsListsOnlyUnsettledResults(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, "aaaaaaaa", editWelcomeAndAddNew(t, dir))
	publishTestResult(t, dir, "bbbbbbbb", func() {
		writeFile(t, filepath.Join(dir, "pages", "other.md"), "# Other\n")
	})
	waiting, err := folder.WaitingResults(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(waiting, []string{"aaaaaaaa", "bbbbbbbb"}) {
		t.Fatalf("waiting = %v", waiting)
	}
	if err := folder.KeepResult(ctx, name, "aaaaaaaa", "Plan changes"); err != nil {
		t.Fatal(err)
	}
	if err := folder.DiscardResult(ctx, name, "bbbbbbbb"); err != nil {
		t.Fatal(err)
	}
	publishTestResult(t, dir, "cccccccc", func() {
		writeFile(t, filepath.Join(dir, "pages", "third.md"), "# Third\n")
	})
	waiting, err = folder.WaitingResults(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(waiting, []string{"cccccccc"}) {
		t.Fatalf("after keep and discard, waiting = %v", waiting)
	}
}
