package restworker_test

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
	restworker "github.com/leehosanganson/factory/internal/worker"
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

func mustWrite(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func reasonsOf(paths []sandbox.Skipped) map[string]sandbox.SkipReason {
	reasons := map[string]sandbox.SkipReason{}
	for _, path := range paths {
		reasons[path.Path] = path.Reason
	}
	return reasons
}

// A check must see a check each kind of change, or be told what it cannot see.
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

	review, err := restworker.ListReviewFiles(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var before, hidden []string
	for _, file := range review.Files {
		data, err := os.ReadFile(file.Path)
		if err != nil {
			t.Fatal(err)
		}
		if name, ok := strings.CutPrefix(file.Name, sandbox.JobBeforeDir+"/"); ok {
			before = append(before, name+"="+strings.TrimSpace(string(data)))
			continue
		}
		if file.Name != sandbox.JobChangedFile {
			hidden = append(hidden, file.Name+"="+strings.TrimSpace(string(data)))
			continue
		}
		changed := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
		slices.Sort(changed)
		if want := []string{":(top)odd*", "added.txt", "built.local", "built.log", "edited.txt", "gone-link", "gone.txt", "kind", "kind/inside.txt", "line\nbreak", "run.sh", "was-file"}; !slices.Equal(changed, want) {
			t.Errorf("%s = %q, want %q", file.Name, changed, want)
		}
	}
	slices.Sort(before)
	if want := []string{"edited.txt=old", "gone.txt=gone", "kind=a file", "run.sh=#!/bin/sh", "was-file=old"}; !slices.Equal(before, want) {
		t.Errorf("before = %q, want %q", before, want)
	}
	if missing := reasonsOf(review.Missing); len(missing) != 3 || missing["was-file"] != sandbox.SkipSymlink || missing["line\nbreak"] != sandbox.SkipUnsafeName || missing["nested"] != sandbox.SkipSubmodule {
		t.Errorf("missing = %+v", missing)
	}
	if old := reasonsOf(review.MissingBefore); !maps.Equal(old, map[string]sandbox.SkipReason{"gone-link": sandbox.SkipSymlink}) {
		t.Errorf("missing before = %+v", old)
	}
	// A snapshot has no file that an ignore rule matches, whether the rule is in the project or on the computer.
	slices.Sort(hidden)
	if want := []string{"built.local=built", "built.log=built"}; !slices.Equal(hidden, want) {
		t.Errorf("ignored files = %q, want %q", hidden, want)
	}
}

// A link cannot be sent, so whichever side of a replacement was a link, the check must be told about that side.
func TestReviewFilesSayWhenALinkIsReplaced(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	mustWrite(t, filepath.Join(dir, "file"), "text\n", 0o644)
	if err := os.Symlink("target", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "commit", "--quiet", "-m", "before")
	if err := errors.Join(os.Remove(filepath.Join(dir, "link")), os.Remove(filepath.Join(dir, "file")), os.Symlink("target", filepath.Join(dir, "file"))); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "link"), "now a file\n", 0o644)
	review, err := restworker.ListReviewFiles(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := reasonsOf(review.Missing), (map[string]sandbox.SkipReason{"file": sandbox.SkipSymlink}); !maps.Equal(got, want) {
		t.Errorf("missing = %v, want %v", got, want)
	}
	if got, want := reasonsOf(review.MissingBefore), (map[string]sandbox.SkipReason{"link": sandbox.SkipSymlink}); !maps.Equal(got, want) {
		t.Errorf("missing before = %v, want %v", got, want)
	}
}

// The build writes .gitattributes, so it must not choose which of the computer's filters run outside the sandbox.
func TestReviewFilesRunNoFilter(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	ran := filepath.Join(home, "ran")
	filter := "[filter \"note\"]\n\tclean = \"echo clean >> " + ran + "; cat\"\n\tsmudge = \"echo smudge >> " + ran + "; cat\"\n"
	mustWrite(t, filepath.Join(home, ".gitconfig"), filter, 0o644)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	gitRun(t, dir, "init", "--quiet")
	mustWrite(t, filepath.Join(dir, "page.txt"), "old\n", 0o644)
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "commit", "--quiet", "-m", "before")
	// The same filter in the settings of the copy itself.
	config, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.WriteString(filter); err != nil || config.Close() != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, ".gitattributes"), "* filter=note\n", 0o644)
	mustWrite(t, filepath.Join(dir, "page.txt"), "new\n", 0o644)
	mustWrite(t, filepath.Join(dir, "added.txt"), "new\n", 0o644)
	if _, err := restworker.ListReviewFiles(t.Context(), dir, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(ran); !os.IsNotExist(err) {
		t.Errorf("a filter ran: %q, %v", data, err)
	}
	// Plain Git does run it, or this test shows nothing.
	if out, err := exec.Command("git", "-C", dir, "diff", "--stat").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("the filter of this test cannot run: %v", err)
	}
}

func TestReviewFilesOfACleanCommit(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	mustWrite(t, filepath.Join(dir, "page.txt"), "text\n", 0o644)
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "commit", "--quiet", "-m", "built")
	review, err := restworker.ListReviewFiles(t.Context(), dir, t.TempDir())
	if err != nil || len(review.Missing)+len(review.MissingBefore) != 0 || len(review.Files) != 1 {
		t.Fatalf("%+v, %v", review, err)
	}
	if data, err := os.ReadFile(review.Files[0].Path); err != nil || len(data) != 0 {
		t.Errorf("changed = %q, %v", data, err)
	}
}
