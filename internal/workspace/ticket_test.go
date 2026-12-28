package restworkspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A Worker can stop at any moment. Until the new copy is whole, nothing may have the ticket's name.
func TestCreateAgainShowsOnlyAWholeCopy(t *testing.T) {
	now := time.Now()
	var copyPath string
	steps, fail := 0, true
	manager, _, root := testManager(t, &now, func(ctx context.Context, dir string, args ...string) error {
		steps++
		if _, err := os.Lstat(copyPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the ticket's name is taken before git %v: %v", args, err)
		}
		if fail && steps == 3 {
			return errors.New("stopped")
		}
		return runGit(ctx, dir, args...)
	})
	copyPath = filepath.Join(root, testJobID)
	if _, err := manager.CreateAgain(t.Context(), testJobID); err == nil || steps != 3 {
		t.Fatalf("a stopped copy counts as made after %d steps: %v", steps, err)
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 0 {
		t.Fatalf("left behind: %v %v", left, err)
	}
	fail = false
	made, err := manager.CreateAgain(t.Context(), testJobID)
	if err != nil || made.WorktreePath != filepath.Join(copyPath, "worktree") {
		t.Fatalf("new copy: %+v %v", made, err)
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 1 {
		t.Fatalf("left behind: %v %v", left, err)
	}
	if _, err := manager.CreateAgain(t.Context(), testJobID); err == nil {
		t.Fatal("replaced a copy that is there")
	}
}
