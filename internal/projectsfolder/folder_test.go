package projectsfolder

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// testGit runs git in dir for fixtures only. It uses a fixed identity and
// ignores global configuration, so the tests do not depend on the machine.
func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	// Without the last setting Git tidies up in the background after a commit, while a test reads the folder.
	full := append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "-c", "commit.gpgSign=false", "-c", "maintenance.auto=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = append(gitEnvironment(), "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func openFolder(t *testing.T, root string, limits Limits) *Folder {
	t.Helper()
	folder, err := Open(root, limits)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

// newProject makes root/<name> with one tracked file and a commit, so the
// project is already versioned.
func newProject(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	writeFile(t, filepath.Join(dir, "README.md"), "hello\n")
	testGit(t, dir, "init", "--quiet", "--initial-branch=main", ".")
	testGit(t, dir, "add", "--all")
	testGit(t, dir, "commit", "--quiet", "-m", "Initial")
	return dir
}

// jobRepo clones the project into a separate repository, as the Worker does
// for each job, and returns the clone's path and the commit made there.
func jobRepo(t *testing.T, project, edit string) (string, string) {
	t.Helper()
	job := filepath.Join(t.TempDir(), "job")
	testGit(t, filepath.Dir(job), "clone", "--quiet", project, job)
	writeFile(t, filepath.Join(job, edit), "from factory\n")
	// Force-add so a test can make the job's result touch an ignored path.
	testGit(t, job, "add", "--all", "--force")
	testGit(t, job, "commit", "--quiet", "-m", "Result")
	return job, testGit(t, job, "rev-parse", "HEAD")
}

func stateOf(t *testing.T, folder *Folder, name string) Project {
	t.Helper()
	projects, _, err := folder.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		if project.Name == name {
			return project
		}
	}
	t.Fatalf("project %s not listed", name)
	return Project{}
}

func plentyLimits() Limits { return Limits{MaxProjects: 50, MaxFiles: 5000, MaxBytes: 200 << 20} }

func TestOpenRejectsRelativeAndMissingRoots(t *testing.T) {
	if _, err := Open("relative/path", plentyLimits()); err != ErrRootInvalid {
		t.Fatalf("relative root: got %v", err)
	}
	if _, err := Open(filepath.Join(t.TempDir(), "missing"), plentyLimits()); err != ErrRootInvalid {
		t.Fatalf("missing root: got %v", err)
	}
}

func TestSetUpMakesProjectWithSecretIgnores(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "site", "index.html"), "<p>hi</p>\n")
	writeFile(t, filepath.Join(root, "site", ".env"), "TOKEN=secret\n")
	writeFile(t, filepath.Join(root, "site", "key.pem"), "secret\n")
	writeFile(t, filepath.Join(root, "site", "node_modules", "pkg", "index.js"), "x\n")
	folder := openFolder(t, root, plentyLimits())

	if got := stateOf(t, folder, "site").State; got != StateNeedsSetup {
		t.Fatalf("before set up: state %s", got)
	}
	if err := folder.SetUp(context.Background(), "site"); err != nil {
		t.Fatalf("SetUp: %v", err)
	}
	dir := filepath.Join(root, "site")
	if got := stateOf(t, folder, "site").State; got != StateReady {
		t.Fatalf("after set up: state %s", got)
	}
	if branch := testGit(t, dir, "symbolic-ref", "--short", "HEAD"); branch != "main" {
		t.Fatalf("branch = %q, want main", branch)
	}
	if subject := testGit(t, dir, "log", "--format=%s"); subject != "Starting point" {
		t.Fatalf("first commit subject = %q", subject)
	}
	tracked := testGit(t, dir, "ls-files")
	if !strings.Contains(tracked, "index.html") || strings.Contains(tracked, ".env") || strings.Contains(tracked, "key.pem") || strings.Contains(tracked, "node_modules") {
		t.Fatalf("tracked files = %q; secrets and dependencies must stay out", tracked)
	}
	ignore, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil || !strings.Contains(string(ignore), ".env\n") || !strings.Contains(string(ignore), "node_modules/") {
		t.Fatalf(".gitignore = %q, err %v", ignore, err)
	}
}

func TestSetUpKeepsExistingIgnoreLinesAndDoesNotRepeatThem(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "site", "a.txt"), "a\n")
	writeFile(t, filepath.Join(root, "site", ".gitignore"), "build/\n.env\n")
	folder := openFolder(t, root, plentyLimits())
	if err := folder.SetUp(context.Background(), "site"); err != nil {
		t.Fatal(err)
	}
	ignore, _ := os.ReadFile(filepath.Join(root, "site", ".gitignore"))
	if strings.Count(string(ignore), ".env\n") != 1 || !strings.HasPrefix(string(ignore), "build/\n") {
		t.Fatalf(".gitignore = %q", ignore)
	}
}

func TestSetUpLeavesVersionedProjectAlone(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	before := testGit(t, dir, "rev-parse", "HEAD")
	folder := openFolder(t, root, plentyLimits())
	if err := folder.SetUp(context.Background(), "site"); err != nil {
		t.Fatal(err)
	}
	if after := testGit(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatalf("HEAD changed from %s to %s", before, after)
	}
}

func TestNewEmptyCreatesProjectAndRefusesExisting(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	if err := folder.NewEmpty(context.Background(), "notes"); err != nil {
		t.Fatalf("NewEmpty: %v", err)
	}
	if got := stateOf(t, folder, "notes").State; got != StateReady {
		t.Fatalf("new project state %s", got)
	}
	if err := folder.NewEmpty(context.Background(), "notes"); err != ErrAlreadyExists {
		t.Fatalf("existing name: got %v", err)
	}
	if err := folder.NewEmpty(context.Background(), "Bad Name"); err != ErrBadName {
		t.Fatalf("bad name: got %v", err)
	}
}

func TestPublishStoresResultBranchWithoutTouchingCheckout(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	job, commit := jobRepo(t, dir, "result.txt")
	mainBefore := testGit(t, dir, "rev-parse", "main")

	// A hook in the project must never run. Publishing and applying are
	// Factory's own git calls, so they run with hooks disabled.
	marker := filepath.Join(t.TempDir(), "hook-ran")
	for _, hook := range []string{"reference-transaction", "post-merge"} {
		writeFile(t, filepath.Join(dir, ".git", "hooks", hook), "#!/bin/sh\necho ran > "+marker+"\n")
		if err := os.Chmod(filepath.Join(dir, ".git", "hooks", hook), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := folder.Publish(context.Background(), "site", job, commit, "ab12cd34"); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if got := testGit(t, dir, "rev-parse", "refs/heads/factory/ab12cd34"); got != commit {
		t.Fatalf("factory branch = %s, want %s", got, commit)
	}
	if got := testGit(t, dir, "rev-parse", "main"); got != mainBefore {
		t.Fatalf("main moved from %s to %s", mainBefore, got)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); !os.IsNotExist(err) {
		t.Fatalf("result leaked into the working tree: %v", err)
	}
	if err := folder.Publish(context.Background(), "site", job, commit, "ab12cd34"); err != nil {
		t.Fatalf("repeat publish of the same commit: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a project hook ran during publish")
	}
}

func TestPublishRefusesBadInputAndDifferentExistingResult(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	job, commit := jobRepo(t, dir, "a.txt")
	ctx := context.Background()
	if err := folder.Publish(ctx, "site", job, "--upload-pack=x", "ab12cd34"); err != ErrBadInput {
		t.Fatalf("option-like commit: got %v", err)
	}
	if err := folder.Publish(ctx, "site", "relative", commit, "ab12cd34"); err != ErrBadInput {
		t.Fatalf("relative source: got %v", err)
	}
	if err := folder.Publish(ctx, "site", job, commit, "../escape"); err != ErrBadInput {
		t.Fatalf("bad short id: got %v", err)
	}
	if err := folder.Publish(ctx, "site", job, commit, "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	other, otherCommit := jobRepo(t, dir, "b.txt")
	if err := folder.Publish(ctx, "site", other, otherCommit, "ab12cd34"); err != ErrBranchExists {
		t.Fatalf("different result under same id: got %v", err)
	}
}

func TestApplyMergesResultAndUndoRevertsIt(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if parents := strings.Fields(testGit(t, dir, "rev-list", "--parents", "--max-count=1", "HEAD")); len(parents) != 3 {
		t.Fatalf("HEAD is not a merge commit: %v", parents)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); err != nil {
		t.Fatalf("applied file missing: %v", err)
	}
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrAlreadyApplied {
		t.Fatalf("second apply: got %v", err)
	}
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); !os.IsNotExist(err) {
		t.Fatalf("undo did not remove the file: %v", err)
	}
}

func TestUndoRefusedAfterLaterCommit(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "later.txt"), "later\n")
	testGit(t, dir, "add", "--all")
	testGit(t, dir, "commit", "--quiet", "-m", "Later")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest {
		t.Fatalf("undo after a later commit: got %v", err)
	}
}

func TestApplyRefusedWhenDirtyAndNothingChanges(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	headBefore := testGit(t, dir, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(dir, "notes.txt"), "unsaved\n")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrDirty {
		t.Fatalf("dirty apply: got %v", err)
	}
	if got := testGit(t, dir, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("refused apply still moved HEAD")
	}
}

func TestApplyConflictIsAbortedAndChangesNothing(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "README.md")
	writeFile(t, filepath.Join(dir, "README.md"), "changed in project\n")
	testGit(t, dir, "commit", "--quiet", "-am", "Project edit")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "update-ref", "refs/factory/applied/ab12cd34", commit)
	headBefore := testGit(t, dir, "rev-parse", "HEAD")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrConflict {
		t.Fatalf("conflicting apply: got %v", err)
	}
	if got := testGit(t, dir, "rev-parse", "HEAD"); got != headBefore {
		t.Fatal("conflicting apply moved HEAD")
	}
	if got := testGit(t, dir, "rev-parse", "refs/factory/applied/ab12cd34"); got != commit {
		t.Fatal("conflict lost previous applied ref")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatal("merge was left in progress")
	}
}

func TestApplyRefusedOnDetachedHead(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", mainBranch(t, dir)); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "checkout", "--quiet", "--detach")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrDetached {
		t.Fatalf("detached apply: got %v", err)
	}
}

func TestRefusesSymlinksAndEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "outside\n")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	if err := folder.SetUp(ctx, "escape"); err != ErrUnsupportedLayout {
		t.Fatalf("set up through symlink: got %v", err)
	}
	projects, _, _ := folder.Scan(context.Background(), nil)
	if len(projects) != 1 || projects[0].State != StateUnsupported {
		t.Fatalf("symlink listed as %+v", projects)
	}

	// A project whose .git is a symlink must not be used, even when its target is inside a real folder.
	dir := newProject(t, root, "linked")
	gitTarget := filepath.Join(outside, "gitdir")
	testGit(t, outside, "init", "--quiet", "gitdir")
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gitTarget, filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, folder, "linked").State; got != StateUnsupported {
		t.Fatalf("symlinked .git state %s", got)
	}
	if err := folder.Apply(ctx, "linked", "ab12cd34"); err != ErrUnsupportedLayout {
		t.Fatalf("apply on symlinked .git: got %v", err)
	}

	// A .gitignore symlink must not let set-up write outside the project.
	writeFile(t, filepath.Join(root, "plain", "a.txt"), "a\n")
	outsideIgnore := filepath.Join(outside, "ignore-target")
	writeFile(t, outsideIgnore, "keep\n")
	if err := os.Symlink(outsideIgnore, filepath.Join(root, "plain", ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if err := folder.SetUp(ctx, "plain"); err != ErrUnsupportedLayout {
		t.Fatalf("set up with symlinked .gitignore: got %v", err)
	}
	if data, _ := os.ReadFile(outsideIgnore); string(data) != "keep\n" {
		t.Fatalf("file outside the root was written: %q", data)
	}
	if _, err := os.Stat(filepath.Join(root, "plain", ".git")); !os.IsNotExist(err) {
		t.Fatal("failed set up left a half-made repository behind")
	}
}

func TestSizeLimitFlagsLargeProjects(t *testing.T) {
	root := t.TempDir()
	limits := Limits{MaxProjects: 50, MaxFiles: 3, MaxBytes: 1 << 20}
	for i := 0; i < 4; i++ {
		writeFile(t, filepath.Join(root, "many", "f"+string(rune('a'+i))+".txt"), "x\n")
	}
	writeFile(t, filepath.Join(root, "many", "node_modules", "a.js"), "x\n")
	writeFile(t, filepath.Join(root, "big", "data.bin"), strings.Repeat("x", 2<<20))
	writeFile(t, filepath.Join(root, "small", "a.txt"), "x\n")
	folder := openFolder(t, root, limits)

	if got := stateOf(t, folder, "many").State; got != StateTooLarge {
		t.Fatalf("many files: state %s", got)
	}
	if got := stateOf(t, folder, "big").State; got != StateTooLarge {
		t.Fatalf("big file: state %s", got)
	}
	if got := stateOf(t, folder, "small").State; got != StateNeedsSetup {
		t.Fatalf("small project: state %s", got)
	}
	if err := folder.SetUp(context.Background(), "many"); err != ErrTooLarge {
		t.Fatalf("set up of a large project: got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "many", ".git")); !os.IsNotExist(err) {
		t.Fatal("large project was set up anyway")
	}
}

func TestScanCapsListAndHidesDotFolders(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"one", "two", "three", ".hidden"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	folder := openFolder(t, root, Limits{MaxProjects: 2, MaxFiles: 10, MaxBytes: 1 << 20})
	projects, truncated, err := folder.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 || !truncated || projects[0].Name != "one" {
		t.Fatalf("projects = %+v truncated=%v", projects, truncated)
	}
}

func TestScanFlagsAliasCollisionsAndBadNames(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"local", "my-site", "Bad Name"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	folder := openFolder(t, root, plentyLimits())
	taken := func(alias string) bool { return alias == "my-site" || alias == "local" }
	projects, _, err := folder.Scan(context.Background(), taken)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]State{}
	for _, project := range projects {
		states[project.Name] = project.State
	}
	if states["local"] != StateRename || states["my-site"] != StateRename || states["Bad Name"] != StateRename {
		t.Fatalf("states = %v", states)
	}
}
