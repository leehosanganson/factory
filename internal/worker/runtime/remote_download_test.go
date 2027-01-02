package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newDownloadTestRepo commits a base with a kept, a deleted, and a renamed file,
// and returns the repository root with a helper that runs git in it.
func newDownloadTestRepo(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.test"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	run("init", "-q")
	for name, content := range map[string]string{"keep.txt": "one\ntwo\n", "gone.txt": "x\ny\n", "old-name.txt": "same content\nacross rename\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("commit", "-q", "-m", "base")
	return root, run
}

func readDownloadZip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("invalid zip: %v", err)
	}
	files := map[string]string{}
	for _, file := range reader.File {
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = string(content)
	}
	return files
}

func TestDownloadKeepsExistingExample(t *testing.T) {
	root, git := newDownloadTestRepo(t)
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(token + "\nold\n")
	git("commit", "-qam", "example")
	write(token + "\nupdated\n")
	var info copyInfo
	data, err := buildDownload(t.Context(), root, "update", &info)
	if err != nil || info.LeftOut != 0 || readDownloadZip(t, data)["files/keep.txt"] != token+"\nupdated\n" {
		t.Error("omitted a safe edit to an existing example")
	}
	write(token + "\nupdated\n" + token)
	if _, err = buildDownload(t.Context(), root, "update", &info); err != nil || info.LeftOut != 1 {
		t.Error("included a new finding")
	}
	other := strings.Join([]string{"ghp_", "Zq3Lm8Rt5Xw2Nc7Vb4Kj9Hg6Fd1Sa0PoYuIe"}, "")
	info = copyInfo{}
	write(other + "\nold\n")
	if _, err = buildDownload(t.Context(), root, "update", &info); err != nil || info.LeftOut != 1 {
		t.Error("included a replaced finding")
	}
	write(token + "\nold\n")
	git("mv", "keep.txt", "moved.txt")
	info = copyInfo{}
	data, err = buildDownload(t.Context(), root, "update", &info)
	if err != nil || info.LeftOut != 0 || readDownloadZip(t, data)["files/moved.txt"] != token+"\nold\n" {
		t.Error("omitted a moved example")
	}
	git("rm", "-qf", "moved.txt")
	info = copyInfo{}
	if data, err = buildDownload(t.Context(), root, "update", &info); err != nil || info.LeftOut != 0 || data == nil {
		t.Error("omitted a removed example")
	}
	write(strings.Repeat("x", 100))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if data, err = buildDownload(ctx, root, "update", &info); err == nil && data != nil {
		t.Error("made a copy without a finished check")
	}
}

func TestRemoteDownloadZipPacksEveryChangeKind(t *testing.T) {
	root, run := newDownloadTestRepo(t)
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("one\ntwo\nthree\nfour\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("a\nb\nc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "blob.bin"), []byte("\x00\x01binary\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "old-name.txt"), filepath.Join(root, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("keep.txt", filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}

	statusBefore := run("status", "--porcelain")
	indexBefore, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}

	data, err := remoteDownloadZip(context.Background(), root, "Add notes\nfor the team\x00")
	if err != nil || data == nil {
		t.Fatalf("zip=%d bytes err=%v", len(data), err)
	}
	again, err := remoteDownloadZip(context.Background(), root, "Add notes\nfor the team\x00")
	if err != nil || !bytes.Equal(data, again) {
		t.Fatalf("zip is not deterministic: err=%v", err)
	}

	files := readDownloadZip(t, data)
	wantFiles := map[string]string{
		"files/blob.bin":    "\x00\x01binary\x00",
		"files/keep.txt":    "one\ntwo\nthree\nfour\n",
		"files/new.txt":     "a\nb\nc\n",
		"files/renamed.txt": "same content\nacross rename\n",
	}
	for name, want := range wantFiles {
		if got, ok := files[name]; !ok || got != want {
			t.Errorf("%s = %q (present %t), want %q", name, got, ok, want)
		}
	}
	for _, name := range []string{"files/gone.txt", "files/link.txt", "files/old-name.txt"} {
		if _, ok := files[name]; ok {
			t.Errorf("%s should not be in the zip", name)
		}
	}
	readme := files["READ-ME.txt"]
	if !strings.HasPrefix(readme, "Factory change: Add notes for the team\n") {
		t.Errorf("READ-ME title line wrong: %q", readme)
	}
	for _, want := range []string{"gone.txt", "old-name.txt", "link.txt", "Not included", "git apply changes.patch", "If this project is a website: upload each file"} {
		if !strings.Contains(readme, want) {
			t.Errorf("READ-ME missing %q:\n%s", want, readme)
		}
	}
	if strings.Contains(readme, "\x00") {
		t.Error("READ-ME contains NUL")
	}

	patchPath := filepath.Join(t.TempDir(), "changes.patch")
	if err := os.WriteFile(patchPath, []byte(files["changes.patch"]), 0600); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(t.TempDir(), "clone")
	if out, err := exec.Command("git", "clone", "-q", root, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", clone, "apply", "--check", patchPath).CombinedOutput(); err != nil {
		t.Fatalf("git apply --check: %v %s", err, out)
	}

	if got := run("status", "--porcelain"); got != statusBefore {
		t.Fatalf("worktree status changed:\nbefore:\n%s\nafter:\n%s", statusBefore, got)
	}
	indexAfter, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil || !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf("real index changed: %v", err)
	}
	if out, err := exec.Command("git", "-C", root, "diff", "--cached", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("real index has staged changes: %v %s", err, out)
	}
}

func TestRemoteDownloadZipIgnoresRepositoryFiltersAndTextconv(t *testing.T) {
	root, run := newDownloadTestRepo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "run.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\ncat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt diff=marker filter=mark\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("config", "diff.marker.textconv", script)
	run("config", "filter.mark.clean", script)
	run("config", "filter.mark.smudge", script)
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}

	data, err := remoteDownloadZip(context.Background(), root, "Filter check")
	if err != nil || data == nil {
		t.Fatalf("zip=%d bytes err=%v", len(data), err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("repository-local filter or textconv was executed")
	}
	if got := readDownloadZip(t, data)["files/keep.txt"]; got != "changed\n" {
		t.Fatalf("files/keep.txt = %q, want raw contents", got)
	}
}

func TestRemoteDownloadZipAppliesOnBaseCommit(t *testing.T) {
	root, _ := newDownloadTestRepo(t)
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("new line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := remoteDownloadZip(context.Background(), root, "Patch check")
	if err != nil || data == nil {
		t.Fatalf("zip=%d bytes err=%v", len(data), err)
	}
	patchPath := filepath.Join(t.TempDir(), "changes.patch")
	if err := os.WriteFile(patchPath, []byte(readDownloadZip(t, data)["changes.patch"]), 0600); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(t.TempDir(), "clone")
	if out, err := exec.Command("git", "clone", "-q", root, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", clone, "apply", "--check", patchPath).CombinedOutput(); err != nil {
		t.Fatalf("git apply --check: %v %s", err, out)
	}
}

func TestPrivateBundle(t *testing.T) {
	for _, test := range []struct{ secret, deleted bool }{{}, {secret: true}, {secret: true, deleted: true}} {
		secret := test.secret
		root, git := newDownloadTestRepo(t)
		base := strings.TrimSpace(git("rev-parse", "HEAD"))
		clone := filepath.Join(t.TempDir(), "clone")
		git("clone", "-q", "--no-local", root, clone)
		if secret {
			if err := os.WriteFile(filepath.Join(root, ".env"), []byte("excluded"), 0600); err != nil {
				t.Fatal(err)
			}
			git("add", ".")
			git("commit", "-qm", "secret")
		}
		if err := os.WriteFile(filepath.Join(root, "old"), []byte("from an earlier run"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-qm", "work of an earlier run")
		if err := os.Remove(filepath.Join(root, "old")); err != nil {
			t.Fatal(err)
		}
		// The copy still counts a secret that a later commit deleted.
		if test.deleted {
			if err := os.Remove(filepath.Join(root, ".env")); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "new"), []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-qm", "work")
		commit := strings.TrimSpace(git("rev-parse", "HEAD"))
		tree := git("rev-parse", "HEAD^{tree}")
		meta := copyInfo{Base: base, Commit: commit}
		data, err := buildDownload(t.Context(), root, "change", &meta)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.RemoveAll(root); err != nil {
			t.Fatal(err)
		}
		files := readDownloadZip(t, data)
		if files["files/new"] != "ok" || strings.Contains(files["changes.patch"], "excluded") || files["files/.env"] != "" || secret != (meta.LeftOut == 1) {
			t.Fatal("wrong filtered copy", meta)
		}
		if err = os.WriteFile(filepath.Join(clone, "change.bundle"), []byte(files["change.bundle"]), 0600); err != nil {
			t.Fatal(err)
		}
		run := func(args ...string) string {
			// Without this, Git may still tidy up in the background when the test removes the folder.
			out, err := exec.Command("git", append([]string{"-C", clone, "-c", "maintenance.auto=false"}, args...)...).CombinedOutput()
			if err != nil {
				t.Fatal(err, string(out))
			}
			return string(out)
		}
		run("fetch", "change.bundle", "factory-change")
		if run("rev-list", "--count", "FETCH_HEAD", "^"+base) != "1\n" || strings.Contains(run("log", "-p", "FETCH_HEAD", "^"+base), "earlier run") {
			t.Fatal("earlier commits copied")
		}
		if secret {
			if strings.Contains(run("log", "--name-only", "FETCH_HEAD", "^"+base), ".env") {
				t.Fatal("secret copied")
			}
		} else if run("rev-parse", "FETCH_HEAD^{tree}") != tree {
			t.Fatal("tree changed")
		}
	}
}

func TestRemoteDownloadZipWithoutChangesReturnsNil(t *testing.T) {
	root, _ := newDownloadTestRepo(t)
	data, err := remoteDownloadZip(context.Background(), root, "Nothing")
	if err != nil || data != nil {
		t.Fatalf("zip=%d bytes err=%v, want nil, nil", len(data), err)
	}
}

func TestRemoteDownloadZipOversizedChangeReturnsNil(t *testing.T) {
	root, _ := newDownloadTestRepo(t)
	big := make([]byte, 9<<20)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "big.bin"), big, 0600); err != nil {
		t.Fatal(err)
	}
	var info copyInfo
	data, err := buildDownload(context.Background(), root, "Too big", &info)
	if err != nil || data != nil || !info.TooLarge {
		t.Fatalf("zip=%d bytes err=%v, want nil, nil", len(data), err)
	}
}

func TestRemoteDownloadTitleIsOneLineOfAtMost80Characters(t *testing.T) {
	if got := remoteDownloadTitle("  a\x1b[0m\nb\u2028c  "); got != "a[0m b c" {
		t.Fatalf("title = %q", got)
	}
	if got := remoteDownloadTitle(strings.Repeat("é", 100)); len([]rune(got)) != 80 {
		t.Fatalf("long title has %d runes", len([]rune(got)))
	}
	if got := remoteDownloadTitle("\x00\n"); got != "(untitled)" {
		t.Fatalf("empty title = %q", got)
	}
}
