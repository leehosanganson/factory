package sandbox

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceStateKeepsTheOldStateWhenTheSwapFails(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "claude-session-id"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "state", "claude-session-id"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := Bundle{Dir: source, Files: []File{{Path: "state/claude-session-id", Kind: KindState, Size: 4}}}
	swapFailed := errors.New("swap failed")
	renameState = func(from, to string) error {
		if strings.HasPrefix(filepath.Base(from), ".state-new-") {
			return swapFailed
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { renameState = os.Rename })
	if err := ReplaceState(bundle, stateDir); !errors.Is(err, swapFailed) {
		t.Fatalf("ReplaceState = %v, want the swap failure", err)
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "claude-session-id"))
	if err != nil || string(data) != "old\n" {
		t.Fatalf("state after a failed swap = %q, %v; want the old state", data, err)
	}
	siblings, err := os.ReadDir(filepath.Dir(stateDir))
	if err != nil || len(siblings) != 1 {
		t.Fatalf("temporary state left beside the state: %v, %v", siblings, err)
	}
}

// keepProject is a project and state for KeepWork, all under one folder.
func keepProject(t *testing.T) (root, project, state, scratch string) {
	t.Helper()
	root = t.TempDir()
	project, state, scratch = filepath.Join(root, "project"), filepath.Join(root, "state"), filepath.Join(root, "scratch")
	for name, content := range map[string]string{
		"project/README.md": "old readme", "project/dir/only.txt": "alone", "project/old.txt": "remove me",
		"state/session": "old", "scratch/.keep": "",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, project, state, scratch
}

// keepBundle changes, adds, and deletes files and replaces the state, plus extra.
func keepBundle(t *testing.T, extra map[string]string) Bundle {
	t.Helper()
	bundle := Bundle{Dir: t.TempDir()}
	files := map[string]string{
		"patch/files/README.md": "new readme", "patch/files/added/deep/new.txt": "new", "patch/deleted.txt": "dir/only.txt\nold.txt\n",
		"state/session": "new",
	}
	for name, content := range extra {
		files[name] = content
	}
	for name, content := range files {
		path := filepath.Join(bundle.Dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		kind := KindPatch
		if strings.HasPrefix(name, "state/") {
			kind = KindState
		}
		bundle.Files = append(bundle.Files, File{Path: name, Kind: kind, Size: int64(len(content))})
	}
	return bundle
}

// tree lists every file under the given folders with its content and mode, and
// every folder.
func tree(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			found[path] = info.Mode().String()
			if !entry.IsDir() {
				data, err := os.ReadFile(path)
				found[path] += " " + string(data)
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func TestKeepWorkKeepsTheChangesAndTheState(t *testing.T) {
	_, project, state, scratch := keepProject(t)
	if err := KeepWork(keepBundle(t, nil), project, state, scratch); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{filepath.Join(project, "README.md"): "new readme", filepath.Join(project, "added/deep/new.txt"): "new", filepath.Join(state, "session"): "new"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Errorf("%s = %q, %v; want %q", path, data, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(project, "old.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old.txt was not deleted: %v", err)
	}
}

func TestKeepWorkLeavesEverythingAsItWasWhenAStepFails(t *testing.T) {
	t.Run("a file cannot be applied", func(t *testing.T) {
		_, project, state, scratch := keepProject(t)
		// A nested repository, which only applying the file finds.
		if err := os.MkdirAll(filepath.Join(project, "z", ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		before := tree(t, project, state)
		if err := KeepWork(keepBundle(t, map[string]string{"patch/files/z/new.txt": "x"}), project, state, scratch); err == nil {
			t.Fatal("a file in a nested repository was applied")
		}
		if after := tree(t, project, state); !maps.Equal(before, after) {
			t.Fatalf("before %v, after %v", before, after)
		}
	})
	t.Run("the state cannot be replaced", func(t *testing.T) {
		_, project, state, scratch := keepProject(t)
		before := tree(t, project, state)
		renameState = func(from, to string) error {
			if strings.HasPrefix(filepath.Base(from), ".state-new-") {
				return errors.New("swap failed")
			}
			return os.Rename(from, to)
		}
		t.Cleanup(func() { renameState = os.Rename })
		if err := KeepWork(keepBundle(t, nil), project, state, scratch); err == nil {
			t.Fatal("the failed swap was not reported")
		}
		if after := tree(t, project, state); !maps.Equal(before, after) {
			t.Fatalf("before %v, after %v", before, after)
		}
	})
}
