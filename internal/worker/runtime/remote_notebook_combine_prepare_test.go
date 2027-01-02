package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// A combine whose preparation fails leaves no helper files in the workspace, so the agent never
// starts with a partial set. The notebook here has no result for the combine, so preparation fails.
func TestNotebookCombinePrepareFailureRemovesHelperFiles(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	workdir := t.TempDir()
	helpers := filepath.Join(workdir, projectsfolder.CombineDirName)
	if err := os.MkdirAll(helpers, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(helpers, "welcome.yours.md"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	combine := &remoteWorkerNotebookCombine{Result: notebookTestJobID, Request: "Draft the plan"}
	if err := prepareNotebookCombine(context.Background(), root, notebook, workdir, combine); err == nil {
		t.Fatal("prepare for a missing result succeeded")
	}
	if _, err := os.Stat(helpers); !os.IsNotExist(err) {
		t.Fatalf("helper files left after a failed prepare: %v", err)
	}
}
