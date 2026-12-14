package sandbox_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// project makes a Git project with a tracked file, an untracked file, an
// ignored secret, a tracked symlink, a gitlink, and a folder whose .git is a
// pointer file, as a worker's job worktree may have.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	mustWrite(t, filepath.Join(dir, "README.md"), "hello", 0o644)
	mustWrite(t, filepath.Join(dir, "scripts", "run.sh"), "#!/bin/sh\n", 0o755)
	mustWrite(t, filepath.Join(dir, ".gitignore"), ".env\nbuild/\n", 0o644)
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "passwd")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+"0123456789abcdef0123456789abcdef01234567,module")
	if err := os.Mkdir(filepath.Join(dir, "module"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "commit", "--quiet", "-m", "base")
	mustWrite(t, filepath.Join(dir, "notes.txt"), "untracked", 0o644)
	mustWrite(t, filepath.Join(dir, ".env"), "API_KEY=sk-real", 0o600)
	mustWrite(t, filepath.Join(dir, "build", "out.bin"), "binary", 0o644)
	mustWrite(t, filepath.Join(dir, "vendor", ".git"), "gitdir: /nowhere\n", 0o644)
	mustWrite(t, filepath.Join(dir, "vendor", "lib.go"), "package lib\n", 0o644)
	return dir
}

func names(files []sandbox.SourceFile) []string {
	var got []string
	for _, file := range files {
		got = append(got, file.Name)
	}
	slices.Sort(got)
	return got
}

func TestProjectFilesSendsWhatGitSeesAndListsWhatItSkips(t *testing.T) {
	dir := project(t)
	files, skipped, err := sandbox.ProjectFiles(context.Background(), dir)
	if err != nil {
		t.Fatalf("ProjectFiles: %v", err)
	}
	got := names(files)
	for _, want := range []string{".gitignore", "README.md", "notes.txt", "scripts/run.sh"} {
		if !slices.Contains(got, want) {
			t.Errorf("snapshot is missing %s: %v", want, got)
		}
	}
	for _, path := range got {
		switch {
		case path == ".env" || path == "build/out.bin":
			t.Errorf("snapshot sends ignored file %s", path)
		case path == "passwd":
			t.Errorf("snapshot sends a symlink")
		case path == "vendor/.git" || filepath.Base(path) == ".git":
			t.Errorf("snapshot sends Git metadata %s", path)
		}
	}
	reasons := map[string]sandbox.SkipReason{}
	for _, skip := range skipped {
		reasons[skip.Path] = skip.Reason
	}
	if reasons["passwd"] != sandbox.SkipSymlink || reasons["module"] != sandbox.SkipSubmodule {
		t.Fatalf("skipped = %+v, want the symlink and the submodule listed", skipped)
	}
	for _, file := range files {
		if file.Name == "README.md" && file.Path != filepath.Join(dir, "README.md") {
			t.Fatalf("README.md is read from %s", file.Path)
		}
	}
}

func TestProjectFilesSkipsFilesBehindASymlinkedFolder(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	mustWrite(t, filepath.Join(dir, "docs", "guide.md"), "guide", 0o644)
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "commit", "--quiet", "-m", "base")
	outside := t.TempDir()
	mustWrite(t, filepath.Join(outside, "guide.md"), "secret outside the project", 0o644)
	if err := os.RemoveAll(filepath.Join(dir, "docs")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "docs")); err != nil {
		t.Fatal(err)
	}
	files, _, err := sandbox.ProjectFiles(context.Background(), dir)
	if err != nil {
		t.Fatalf("ProjectFiles: %v", err)
	}
	if slices.Contains(names(files), "docs/guide.md") {
		t.Fatal("snapshot reads a tracked path through a symlinked folder")
	}
}

func TestProjectFilesRefusesAProjectUsingTheReservedJobFolder(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	mustWrite(t, filepath.Join(dir, ".Factory-Job", "job.json"), "{}", 0o644)
	if _, _, err := sandbox.ProjectFiles(context.Background(), dir); err == nil {
		t.Fatal("ProjectFiles accepted a project with its own job folder")
	}
}

func TestBuildSnapshotCarriesTheJobAndStateToTheHelper(t *testing.T) {
	dir := project(t)
	state := t.TempDir()
	mustWrite(t, filepath.Join(state, "claude-session-id"), "abc\n", 0o600)
	mustWrite(t, filepath.Join(state, "codex-home", "sessions", "s.jsonl"), "{}\n", 0o600)
	spec := agentSpec()
	snapshot, err := sandbox.BuildSnapshot(context.Background(), dir, spec, state, t.TempDir())
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	header := sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: testJobID, Generation: 1}
	var frame bytes.Buffer
	if err := sandbox.WriteFiles(&frame, header, snapshot.Files, sandbox.SnapshotLimits()); err != nil {
		t.Fatalf("WriteFiles: %v", err)
	}
	bundle, err := sandbox.ReadBundle(&frame, header, sandbox.SnapshotLimits(), t.TempDir())
	if err != nil {
		t.Fatalf("ReadBundle: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(bundle.Dir, ".factory-job", "job.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := sandbox.DecodeJobSpec(data)
	if err != nil || got.Prompt != spec.Prompt {
		t.Fatalf("job.json = %+v, %v", got, err)
	}
	if body, err := os.ReadFile(filepath.Join(bundle.Dir, ".factory-job", "state", "codex-home", "sessions", "s.jsonl")); err != nil || string(body) != "{}\n" {
		t.Fatalf("state did not travel: %q, %v", body, err)
	}
	if body, err := os.ReadFile(filepath.Join(bundle.Dir, "scripts", "run.sh")); err != nil || string(body) != "#!/bin/sh\n" {
		t.Fatalf("project file did not travel: %q, %v", body, err)
	}
	if len(snapshot.Skipped) == 0 {
		t.Fatal("snapshot does not report what it skipped")
	}
}

func TestBuildSnapshotRefusesAnInvalidJob(t *testing.T) {
	spec := agentSpec()
	spec.Adapter = "aider"
	if _, err := sandbox.BuildSnapshot(context.Background(), project(t), spec, "", t.TempDir()); err == nil {
		t.Fatal("BuildSnapshot accepted a job for an agent that cannot run in a sandbox")
	}
}
