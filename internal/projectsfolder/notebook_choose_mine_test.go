package projectsfolder

import (
	"context"
	"path/filepath"
	"testing"
)

// Keep mine writes no page changes, so it works on a result Factory cannot keep, such as one that
// changes a file outside the pages.
func TestChooseMineWorksOnAnUnsupportedResult(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, func() {
		writeFile(t, filepath.Join(dir, "outside.txt"), "not a page\n")
	})
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); err != ErrResultUnsupported {
		t.Fatalf("keep: got %v, want ErrResultUnsupported", err)
	}
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseMine, "Write the plan", ""); err != nil {
		t.Fatalf("mine on an unsupported result: %v", err)
	}
	assertCleanTree(t, dir)
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); err != ErrResultHandled {
		t.Fatalf("keep after mine: got %v, want ErrResultHandled", err)
	}
}
