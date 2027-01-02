package projectsfolder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestValidSourceName(t *testing.T) {
	for _, name := range []string{"paper.pdf", "Smith 2021 (draft).PDF", "prices.csv", "notes.txt", "notes.md", "a_b-c.d.pdf", "Budget.docx", "Plan.DOCX"} {
		if !ValidSourceName(name) {
			t.Errorf("ValidSourceName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "../paper.pdf", "a/b.pdf", `a\b.pdf`, ".hidden.pdf", "run.sh", "paper", "old.doc", "Budget.docx.text", "paper.pdf ", "paper.pdf\n", "id_rsa.txt", "my.env.txt", "key.pem.txt", strings.Repeat("a", 76) + ".pdf"} {
		if ValidSourceName(name) {
			t.Errorf("ValidSourceName(%q) = true, want false", name)
		}
	}
}

// sourcesFixture makes a notebook with a sources folder holding the given files.
func sourcesFixture(t *testing.T, files map[string]string) (*Folder, string, string) {
	t.Helper()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Thesis", "blank")
	dir := filepath.Join(notebookDirFor(root, name), SourcesDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, content := range files {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return folder, name, dir
}

func TestListSourcesListsUsableFilesAndSkipsTheRest(t *testing.T) {
	folder, name, dir := sourcesFixture(t, map[string]string{
		"paper.pdf": "%PDF-1.7\nbody", "prices.csv": "a,b\n1,2\n", "fake.pdf": "not a pdf", "run.sh": "echo hi", "blob.txt": "a\x00b", "-draft.pdf": "%PDF-1.7\n",
	})
	if err := os.Mkdir(filepath.Join(dir, "folder.pdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	big, err := os.Create(filepath.Join(dir, "big.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(MaxSourceBytes + 1); err != nil {
		t.Fatal(err)
	}
	big.Close()

	list, err := folder.ListSources(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Sources) != 2 || list.Sources[0] != (Source{File: "paper.pdf", Size: 13}) || list.Sources[1].File != "prices.csv" {
		t.Fatalf("sources = %+v", list.Sources)
	}
	problems := map[string]string{}
	for _, skipped := range list.Skipped {
		problems[skipped.File] = skipped.Problem
	}
	want := map[string]string{"fake.pdf": problemSourceType, "blob.txt": problemSourceType, "run.sh": problemSourceKind, "-draft.pdf": problemSourceName, "folder.pdf": problemFolder, "link.txt": problemLink, "big.txt": problemSourceSize}
	for file, problem := range want {
		if problems[file] != problem {
			t.Errorf("skipped %s = %q, want %q", file, problems[file], problem)
		}
	}
}

func TestListSourcesWithoutAFolderIsEmptyAndRefusesALinkedFolder(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Empty", "blank")
	list, err := folder.ListSources(context.Background(), name)
	if err != nil || len(list.Sources) != 0 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(notebookDirFor(root, name), SourcesDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.ListSources(context.Background(), name); !errors.Is(err, ErrSourceUnsupported) {
		t.Fatalf("linked sources folder: got %v, want ErrSourceUnsupported", err)
	}
}

func TestSourcesNeverBlockASave(t *testing.T) {
	folder, name, _ := sourcesFixture(t, map[string]string{"paper.pdf": "%PDF-1.7\n"})
	ctx := context.Background()
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\nChanged.\n", welcome.Hash, ActorYou, ""); err != nil {
		t.Fatalf("save with a sources folder: %v", err)
	}
}

func TestPrepareSourcesCopiesTheNamedFiles(t *testing.T) {
	folder, name, _ := sourcesFixture(t, map[string]string{"paper.pdf": "%PDF-1.7\nbody", "prices.csv": "a,b\n", "other.txt": "skip"})
	dest := t.TempDir()
	if err := folder.PrepareSources(context.Background(), name, dest, []string{"paper.pdf", "prices.csv"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dest, SourcesWorkDirName))
	if err != nil || len(entries) != 2 {
		t.Fatalf("copied = %v, %v", entries, err)
	}
	data, err := os.ReadFile(filepath.Join(dest, SourcesWorkDirName, "paper.pdf"))
	if err != nil || string(data) != "%PDF-1.7\nbody" {
		t.Fatalf("paper.pdf = %q, %v", data, err)
	}
}

func TestPrepareSourcesReplacesExistingDirectory(t *testing.T) {
	folder, name, _ := sourcesFixture(t, map[string]string{"prices.csv": "a,b"})
	dest := t.TempDir()
	dir := filepath.Join(dest, SourcesWorkDirName)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := folder.PrepareSources(context.Background(), name, dest, []string{"prices.csv"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale source: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "prices.csv")); err != nil || string(data) != "a,b" {
		t.Fatalf("uploaded source: %q, %v", data, err)
	}
}

func TestPrepareResearchSourcesPreservesExistingDirectory(t *testing.T) {
	folder, name, _ := sourcesFixture(t, map[string]string{"prices.csv": "a,b"})
	dest := t.TempDir()
	dir := filepath.Join(dest, SourcesWorkDirName)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := folder.PrepareResearchSources(context.Background(), name, dest, []string{"prices.csv"}); !errors.Is(err, ErrUnsupportedLayout) {
		t.Fatalf("existing directory: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "keep.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("existing file: %q, %v", data, err)
	}
}

func TestPrepareSourcesRefusesUnsafeOrMissingFiles(t *testing.T) {
	folder, name, dir := sourcesFixture(t, map[string]string{"paper.pdf": "%PDF-1.7\n", "fake.pdf": "nope"})
	if err := os.Symlink("/etc/hostname", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	big, err := os.Create(filepath.Join(dir, "big.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(MaxSourceBytes + 1); err != nil {
		t.Fatal(err)
	}
	big.Close()
	tooMany := make([]string, MaxHandOffSources+1)
	for i := range tooMany {
		tooMany[i] = "f" + strings.Repeat("x", i) + ".txt"
	}
	cases := []struct {
		files []string
		want  error
	}{
		{[]string{"../paper.pdf"}, ErrBadSourceName},
		{[]string{"../../../etc/passwd.txt"}, ErrBadSourceName},
		{[]string{"missing.pdf"}, ErrSourceMissing},
		{[]string{"paper.pdf", "missing.pdf"}, ErrSourceMissing},
		{[]string{"fake.pdf"}, ErrSourceUnsupported},
		{[]string{"link.txt"}, ErrSourceUnsupported},
		{[]string{"big.txt"}, ErrSourceTooLarge},
		{[]string{"paper.pdf", "paper.pdf"}, ErrBadInput},
		{tooMany, ErrBadInput},
		{nil, ErrBadInput},
	}
	for _, tc := range cases {
		dest := t.TempDir()
		err := folder.PrepareSources(context.Background(), name, dest, tc.files)
		if !errors.Is(err, tc.want) {
			t.Errorf("PrepareSources(%v) = %v, want %v", tc.files, err, tc.want)
		}
		if _, statErr := os.Stat(filepath.Join(dest, SourcesWorkDirName)); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("PrepareSources(%v) left %s behind", tc.files, SourcesWorkDirName)
		}
	}
}

// The list looks at no more than MaxListedSources entries, usable or not, and says when there are more.
func TestListSourcesCapsWhatItLooksAt(t *testing.T) {
	files := map[string]string{}
	for i := range MaxListedSources + 5 {
		files[fmt.Sprintf("script-%03d.sh", i)] = "echo"
	}
	files["paper.pdf"] = "%PDF-1.7\n"
	folder, name, _ := sourcesFixture(t, files)
	list, err := folder.ListSources(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if !list.Truncated || len(list.Sources)+len(list.Skipped) != MaxListedSources {
		t.Fatalf("listed %d sources and %d skipped, truncated=%v; want %d in all and truncated", len(list.Sources), len(list.Skipped), list.Truncated, MaxListedSources)
	}
	// The folder gives its entries in any order, so which ones are left out is not fixed.
	if !slices.IsSortedFunc(list.Skipped, func(a, b SkippedPage) int { return strings.Compare(a.File, b.File) }) {
		t.Fatalf("skipped = %v; want name order", list.Skipped)
	}
}

// A pipe or other special file with a source name is refused at once: the open does not wait for a writer.
func TestSourcesRefuseAPipeWithoutWaiting(t *testing.T) {
	folder, name, dir := sourcesFixture(t, map[string]string{"paper.pdf": "%PDF-1.7\n"})
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() {
		_, err := folder.ListSources(context.Background(), name)
		done <- err
		done <- folder.PrepareSources(context.Background(), name, t.TempDir(), []string{"pipe.txt"})
	}()
	for _, want := range []error{nil, ErrSourceUnsupported} {
		select {
		case err := <-done:
			if !errors.Is(err, want) && err != want {
				t.Fatalf("got %v, want %v", err, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a pipe source blocked the open")
		}
	}
}

// The sources folder swapped for a link after the notebook was set up is refused on every read.
func TestSourcesRefuseAFolderSwappedForALink(t *testing.T) {
	folder, name, dir := sourcesFixture(t, map[string]string{"paper.pdf": "%PDF-1.7\n"})
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "paper.pdf"), []byte("%PDF-1.7\nsecret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := folder.PrepareSources(context.Background(), name, dest, []string{"paper.pdf"}); !errors.Is(err, ErrSourceUnsupported) {
		t.Fatalf("PrepareSources through a linked folder = %v, want ErrSourceUnsupported", err)
	}
	if _, err := os.Stat(filepath.Join(dest, SourcesWorkDirName, "paper.pdf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a file from outside the notebook was copied")
	}
}
