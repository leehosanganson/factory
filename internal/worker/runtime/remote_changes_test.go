package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworker "github.com/leehosanganson/factory/internal/worker"
)

func TestRemoteChangedFilesListsEveryChangeKindWithoutTouchingWorktree(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("keep.txt", "one\ntwo\n")
	write("gone.txt", "x\ny\n")
	write("old-name.txt", "same content\nacross rename\n")
	git("add", "-A")
	git("commit", "-q", "-m", "base")

	write("keep.txt", "one\ntwo\nthree\nfour\n")
	write("new.txt", "a\nb\nc\n")
	write("blob.bin", "\x00\x01binary\x00")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "old-name.txt"), filepath.Join(root, "renamed.txt")); err != nil {
		t.Fatal(err)
	}

	statusBefore := gitOutput(t, root, "status", "--porcelain")
	indexBefore, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}

	changes, truncated, err := remoteChangedFiles(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	want := []restjobs.ChangedFile{
		{Path: "blob.bin", Binary: true},
		{Path: "gone.txt", Deleted: 2, Preview: "@@ -1,2 +0,0 @@\n-x\n-y\n"},
		{Path: "keep.txt", Added: 2, Preview: "@@ -1,2 +1,4 @@\n one\n two\n+three\n+four\n"},
		{Path: "new.txt", Added: 3, Preview: "@@ -0,0 +1,3 @@\n+a\n+b\n+c\n"},
		// A pure rename changes no lines, so it has no preview.
		{Path: "renamed.txt"},
	}
	if truncated || !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes=%+v truncated=%t, want %+v", changes, truncated, want)
	}
	if got := gitOutput(t, root, "status", "--porcelain"); got != statusBefore {
		t.Fatalf("worktree status changed:\nbefore:\n%s\nafter:\n%s", statusBefore, got)
	}
	indexAfter, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil || !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf("real index changed: %v", err)
	}
}

func TestRemoteChangedFilesCapsAndSortsLargeListings(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitInit := exec.Command("git", "-C", root, "init", "-q")
	if out, err := gitInit.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	gitCommitEmpty := exec.Command("git", "-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "--allow-empty", "-m", "base")
	if out, err := gitCommitEmpty.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}
	for i := 0; i < restjobs.MaxChangedFiles+5; i++ {
		name := filepath.Join(root, fmt.Sprintf("file-%02d.txt", i))
		if err := os.WriteFile(name, []byte("line\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	changes, truncated, err := remoteChangedFiles(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(changes) != restjobs.MaxChangedFiles || changes[0].Path != "file-00.txt" || !restjobs.ValidChangedFiles(changes, truncated) {
		t.Fatalf("capped listing wrong: len=%d truncated=%t first=%+v", len(changes), truncated, changes[:1])
	}
}

func TestRemoteChangedFilesFailureYieldsNoListing(t *testing.T) {
	changes, truncated, err := remoteChangedFiles(context.Background(), t.TempDir())
	if err == nil || changes != nil || truncated {
		t.Fatalf("non-repository produced changes: %+v %t", changes, truncated)
	}
}

func TestParseRemoteNumstatRejectsMalformedRecords(t *testing.T) {
	for _, output := range []string{"1 0 a\x00", "x\t0\ta\x00", "1\t0\t\x00only-old\x00", "-1\t0\ta\x00"} {
		if _, err := parseRemoteNumstat([]byte(output)); err == nil {
			t.Errorf("accepted %q", output)
		}
	}
}

func gitOutput(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func TestRemoteChangedFilesIgnoresRepositoryLocalExecutableConfig(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	markers, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	marker := func(name string) string { return "sh -c 'touch " + filepath.Join(markers, name) + "; cat'" }
	git("init", "-q")
	write(".gitattributes", "* filter=evil diff=evil\n")
	write("keep.txt", "one\ntwo\n")
	write("gone.txt", "x\ny\n")
	git("add", "-A")
	git("commit", "-q", "-m", "base")

	git("config", "filter.evil.clean", marker("clean"))
	git("config", "filter.evil.smudge", marker("smudge"))
	git("config", "diff.evil.textconv", marker("textconv"))
	git("config", "core.fsmonitor", "sh -c 'touch "+filepath.Join(markers, "fsmonitor")+"; exit 1'")

	write("keep.txt", "one\ntwo\nthree\nfour\n")
	write("new.txt", "a\nb\nc\n")
	write("blob.bin", "\x00\x01binary\x00")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	// Status runs the repository's own filters and fsmonitor; clear anything it left
	// so only the change listing under test can create markers.
	gitOutput(t, root, "status", "--porcelain")
	if err := os.RemoveAll(markers); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(markers, 0700); err != nil {
		t.Fatal(err)
	}
	statusBefore := gitOutput(t, root, "status", "--porcelain")
	if err := os.RemoveAll(markers); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(markers, 0700); err != nil {
		t.Fatal(err)
	}
	countBefore := gitOutput(t, root, "count-objects", "-v")
	indexBefore, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}

	changes, truncated, err := remoteChangedFiles(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	want := []restjobs.ChangedFile{
		{Path: "blob.bin", Binary: true},
		{Path: "gone.txt", Deleted: 2, Preview: "@@ -1,2 +0,0 @@\n-x\n-y\n"},
		{Path: "keep.txt", Added: 2, Preview: "@@ -1,2 +1,4 @@\n one\n two\n+three\n+four\n"},
		{Path: "new.txt", Added: 3, Preview: "@@ -0,0 +1,3 @@\n+a\n+b\n+c\n"},
	}
	if truncated || !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes=%+v truncated=%t, want %+v", changes, truncated, want)
	}
	indexAfter, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil || !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf("real index changed: %v", err)
	}
	entries, err := os.ReadDir(markers)
	if err != nil || len(entries) != 0 {
		t.Fatalf("repository-local config executed: %v %v", entries, err)
	}
	if got := gitOutput(t, root, "count-objects", "-v"); got != countBefore {
		t.Fatalf("real object store changed:\nbefore:\n%s\nafter:\n%s", countBefore, got)
	}
	if got := gitOutput(t, root, "status", "--porcelain"); got != statusBefore {
		t.Fatalf("worktree status changed:\nbefore:\n%s\nafter:\n%s", statusBefore, got)
	}
}

func TestRemoteChangedFilesDropsOnlyInvalidEntries(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "--allow-empty", "-m", "base").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.txt"), []byte("a\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bad\x01name.txt"), []byte("b\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changes, truncated, err := remoteChangedFiles(context.Background(), root)
	if err != nil || truncated || !reflect.DeepEqual(changes, []restjobs.ChangedFile{{Path: "ok.txt", Added: 1, Preview: "@@ -0,0 +1 @@\n+a\n"}}) {
		t.Fatalf("invalid entry not dropped alone: %+v truncated=%t err=%v", changes, truncated, err)
	}
	for i := 0; i < restjobs.MaxChangedFiles+1; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("many-%02d.txt", i)), []byte("c\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	changes, truncated, err = remoteChangedFiles(context.Background(), root)
	if err != nil || !truncated || len(changes) != restjobs.MaxChangedFiles || !restjobs.ValidChangedFiles(changes, truncated) {
		t.Fatalf("truncation not computed over valid entries: len=%d truncated=%t err=%v", len(changes), truncated, err)
	}
}

func TestRemoteChangedFilesPreviewsAreBoundedAndHonest(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("moved.txt", "first\nsecond\nthird\nfourth\nfifth\n")
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	if err := os.Rename(filepath.Join(root, "moved.txt"), filepath.Join(root, "moved-and-edited.txt")); err != nil {
		t.Fatal(err)
	}
	write("moved-and-edited.txt", "first\nsecond\nthird\nfourth\nfifth\nsixth\n")
	write("big.txt", strings.Repeat("a line of the new file\n", 400))
	write("escape.txt", "colour \x1b[31mred\n")

	changes, _, err := remoteChangedFiles(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]restjobs.ChangedFile{}
	for _, change := range changes {
		byPath[change.Path] = change
	}
	big := byPath["big.txt"]
	if !big.PreviewTruncated || len(big.Preview) > restjobs.MaxChangedFilePreviewBytes || !strings.HasSuffix(big.Preview, "\n") || !strings.HasPrefix(big.Preview, "@@ -0,0 +1,400 @@\n") {
		t.Fatalf("big preview not cut at a line within the limit: truncated=%t len=%d", big.PreviewTruncated, len(big.Preview))
	}
	if moved := byPath["moved-and-edited.txt"]; moved.Added != 1 || moved.Preview != "" {
		t.Fatalf("renamed file preview disagrees with its counts: %+v", moved)
	}
	if escape := byPath["escape.txt"]; escape.Added != 1 || escape.Preview != "" {
		t.Fatalf("control characters reached a preview: %+v", escape)
	}
	if !restjobs.ValidChangedFiles(changes, false) {
		t.Fatalf("previews are not valid evidence: %+v", changes)
	}
}

// The Worker removes repositories an agent left before it lists changes. Should one be missed, it must not be handed
// over as a submodule.
func TestChangesRefuseARepositoryInPlaceOfAFile(t *testing.T) {
	// Git refuses to add a nested repository with another hash.
	t.Setenv("GIT_DEFAULT_HASH", "sha1")
	root := t.TempDir()
	initE2ERepository(t, root)
	readme := filepath.Join(root, "README.md")
	if err := os.Remove(readme); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(readme, "a"), "x\n", 0o600)
	testGit(t, readme, "init", "-q")
	testGit(t, readme, "add", "-A")
	testGit(t, readme, "-c", "user.name=A", "-c", "user.email=a@example.invalid", "commit", "-qm", "x")
	if _, _, err := remoteChangedFiles(context.Background(), root); !errors.Is(err, restworker.ErrRepositoryInChange) {
		t.Errorf("change list err = %v", err)
	}
	if _, err := remoteDownloadZip(context.Background(), root, "task"); !errors.Is(err, restworker.ErrRepositoryInChange) {
		t.Errorf("download err = %v", err)
	}
}
