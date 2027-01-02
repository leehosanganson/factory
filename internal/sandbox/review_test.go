package sandbox_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// ReviewFiles must show a check each kind of change, or name what it cannot show.
func TestReviewFilesListsWhatTheBuildChanged(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	for name, content := range map[string]string{"edited.txt": "old\n", "gone.txt": "gone\n", "kind": "a file\n", "same.txt": "same\n", ".gitignore": "*.log\n"} {
		mustWrite(t, filepath.Join(dir, name), content, 0o644)
	}
	mustWrite(t, filepath.Join(dir, "run.sh"), "#!/bin/sh\n", 0o644)
	mustWrite(t, filepath.Join(dir, "was-file"), "old\n", 0o644)
	if err := os.Symlink("same.txt", filepath.Join(dir, "gone-link")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "commit", "--quiet", "-m", "before")
	// The Worker's own settings must not hide a built file.
	rules := filepath.Join(t.TempDir(), "rules")
	mustWrite(t, rules, "*.local\n", 0o644)
	gitRun(t, dir, "config", "core.excludesFile", rules)

	mustWrite(t, filepath.Join(dir, "edited.txt"), "new\n", 0o644)
	for _, name := range []string{"gone.txt", "kind", "was-file", "gone-link"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, filepath.Join(dir, "kind", "inside.txt"), "now a folder\n", 0o644)
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("same.txt", filepath.Join(dir, "was-file")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"added.txt", "built.log", "built.local", ":(top)odd*", "line\nbreak"} {
		mustWrite(t, filepath.Join(dir, name), "built\n", 0o644)
	}
	gitRun(t, dir, "init", "--quiet", "nested")

	files, missing, err := sandbox.ReviewFiles(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var before []string
	for _, file := range files {
		data, err := os.ReadFile(file.Path)
		if err != nil {
			t.Fatal(err)
		}
		if name, ok := strings.CutPrefix(file.Name, sandbox.JobBeforeDir+"/"); ok {
			before = append(before, name+"="+strings.TrimSpace(string(data)))
			continue
		}
		changed := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
		slices.Sort(changed)
		if want := []string{":(top)odd*", "added.txt", "built.local", "built.log", "edited.txt", "gone-link", "gone.txt", "kind", "kind/inside.txt", "line\nbreak", "run.sh", "was-file"}; file.Name != sandbox.JobChangedFile || !slices.Equal(changed, want) {
			t.Errorf("%s = %q, want %q", file.Name, changed, want)
		}
	}
	slices.Sort(before)
	if want := []string{"edited.txt=old", "gone.txt=gone", "kind=a file", "run.sh=#!/bin/sh", "was-file=old"}; !slices.Equal(before, want) {
		t.Errorf("before = %q, want %q", before, want)
	}
	reasons := map[string]sandbox.SkipReason{}
	for _, path := range missing {
		reasons[path.Path] = path.Reason
	}
	if len(missing) != 4 || reasons["gone-link"] != sandbox.SkipSymlink || reasons["was-file"] != sandbox.SkipSymlink || reasons["line\nbreak"] != sandbox.SkipUnsafeName || reasons["nested"] == "" {
		t.Errorf("missing = %+v", missing)
	}
	// The snapshot then holds the built files that an ignore rule matches.
	sent, _, err := sandbox.ProjectFiles(t.Context(), dir)
	if got := names(sent); err != nil || !slices.Contains(got, "built.log") || !slices.Contains(got, "built.local") {
		t.Errorf("sent %q, %v", got, err)
	}
}

func TestReviewFilesOfACleanCommit(t *testing.T) {
	dir := agentProject(t)
	files, missing, err := sandbox.ReviewFiles(t.Context(), dir, t.TempDir())
	if err != nil || len(missing) != 0 || len(files) != 1 {
		t.Fatalf("files %v, missing %v, %v", files, missing, err)
	}
	if data, err := os.ReadFile(files[0].Path); err != nil || len(data) != 0 {
		t.Errorf("changed = %q, %v", data, err)
	}
}
