package projectsfolder

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	uploadOne   = "0123456789abcdef0123456789abcdef"
	uploadTwo   = "fedcba9876543210fedcba9876543210"
	uploadThree = "00000000000000000000000000000003"
	uploadFour  = "00000000000000000000000000000004"
)

// addInChunks adds content as file in pieces of size bytes, and returns the last answer.
func addInChunks(t *testing.T, folder *Folder, name, upload, file string, content []byte, size int) (Source, error) {
	t.Helper()
	var offset int
	for {
		end := min(offset+size, len(content))
		source, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: upload, File: file, Offset: int64(offset), Data: content[offset:end], Done: end == len(content)})
		if err != nil || end == len(content) {
			return source, err
		}
		offset = end
	}
}

// pdfOf is a PDF header followed by filler, size bytes in all.
func pdfOf(size int) []byte {
	return append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("x"), size-9)...)
}

func uploadLeftovers(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			left = append(left, entry.Name())
		}
	}
	return left
}

func TestAddSourceWritesTheFileInPiecesAndListsIt(t *testing.T) {
	folder, name, _ := sourcesFixture(t, nil)
	dir := filepath.Join(notebookDirFor(folder.root, name), SourcesDir)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	content := pdfOf(MaxSourceChunkBytes*2 + 100)
	source, err := addInChunks(t, folder, name, uploadOne, "Survey 2026.pdf", content, MaxSourceChunkBytes)
	if err != nil {
		t.Fatal(err)
	}
	if source != (Source{File: "Survey 2026.pdf", Size: int64(len(content))}) {
		t.Fatalf("source = %+v", source)
	}
	written, err := os.ReadFile(filepath.Join(dir, "Survey 2026.pdf"))
	if err != nil || !bytes.Equal(written, content) {
		t.Fatalf("written file differs: err=%v len=%d", err, len(written))
	}
	info, err := os.Stat(filepath.Join(dir, "Survey 2026.pdf"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v err = %v, want 0600", info.Mode().Perm(), err)
	}
	if left := uploadLeftovers(t, dir); len(left) != 0 {
		t.Fatalf("leftover files %v", left)
	}
	list, err := folder.ListSources(context.Background(), name)
	if err != nil || len(list.Sources) != 1 || list.Sources[0].File != "Survey 2026.pdf" {
		t.Fatalf("list = %+v err = %v", list, err)
	}
}

func TestAddSourceInProgressIsNotListedAndARetriedPieceIsKeptOnce(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	content := []byte(strings.Repeat("plain notes\n", 3000))
	first := SourceChunk{Upload: uploadOne, File: "notes.txt", Offset: 0, Data: content[:sourceSniffBytes*2]}
	for range 2 {
		// The same piece sent again, as after a lost answer, is written once.
		if _, err := folder.AddSource(context.Background(), name, first); err != nil {
			t.Fatal(err)
		}
	}
	list, err := folder.ListSources(context.Background(), name)
	if err != nil || len(list.Sources) != 0 || len(list.Skipped) != 0 {
		t.Fatalf("a file being added is listed: %+v err = %v", list, err)
	}
	rest := SourceChunk{Upload: uploadOne, File: "notes.txt", Offset: int64(len(first.Data)), Data: content[len(first.Data):], Done: true}
	if _, err := folder.AddSource(context.Background(), name, rest); err != nil {
		t.Fatal(err)
	}
	if written, err := os.ReadFile(filepath.Join(dir, "notes.txt")); err != nil || !bytes.Equal(written, content) {
		t.Fatalf("written = %d bytes, err = %v", len(written), err)
	}
}

func TestAddSourceOutOfStepPieceDropsThePartialFile(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	content := pdfOf(sourceSniffBytes * 4)
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "a.pdf", Data: content[:sourceSniffBytes*2]}); err != nil {
		t.Fatal(err)
	}
	_, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "a.pdf", Offset: int64(sourceSniffBytes * 3), Data: content[sourceSniffBytes*3:], Done: true})
	if !errors.Is(err, ErrSourceUploadLost) {
		t.Fatalf("err = %v, want ErrSourceUploadLost", err)
	}
	if left := uploadLeftovers(t, dir); len(left) != 0 {
		t.Fatalf("leftover files %v", left)
	}
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadTwo, File: "a.pdf", Offset: 10, Data: []byte("x"), Done: true}); !errors.Is(err, ErrSourceUploadLost) {
		t.Fatalf("a piece of an unknown file: err = %v, want ErrSourceUploadLost", err)
	}
}

func TestAbortSourceRemovesThePartialFile(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "a.pdf", Data: pdfOf(sourceSniffBytes * 2)}); err != nil {
		t.Fatal(err)
	}
	if left := uploadLeftovers(t, dir); len(left) != 1 {
		t.Fatalf("partial files = %v, want one", left)
	}
	for range 2 {
		if err := folder.AbortSource(context.Background(), name, uploadOne); err != nil {
			t.Fatal(err)
		}
	}
	if left := uploadLeftovers(t, dir); len(left) != 0 {
		t.Fatalf("leftover files %v", left)
	}
	if err := folder.AbortSource(context.Background(), name, "../x"); !errors.Is(err, ErrBadInput) {
		t.Fatalf("bad upload id: err = %v", err)
	}
}

func TestAddSourceCapsTheSizeWhileWriting(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	content := pdfOf(MaxSourceBytes + 1)
	_, err := addInChunks(t, folder, name, uploadOne, "big.pdf", content, MaxSourceChunkBytes)
	if !errors.Is(err, ErrSourceUploadTooLarge) {
		t.Fatalf("err = %v, want ErrSourceUploadTooLarge", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("files left = %v", left)
	}
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "a.pdf", Data: bytes.Repeat([]byte("x"), MaxSourceChunkBytes+1)}); !errors.Is(err, ErrBadInput) {
		t.Fatalf("oversize piece: err = %v, want ErrBadInput", err)
	}
}

func TestAddSourceRefusesTheWrongKindAndBadNames(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	cases := []struct {
		file    string
		content []byte
		want    error
	}{
		{"fake.pdf", []byte("not a pdf at all"), ErrSourceKindMismatch},
		{"blob.txt", []byte("a\x00b"), ErrSourceKindMismatch},
		{"run.sh", []byte("echo hi"), ErrBadSourceName},
		{"../escape.txt", []byte("hi"), ErrBadSourceName},
		{"a/b.txt", []byte("hi"), ErrBadSourceName},
		{".hidden.txt", []byte("hi"), ErrBadSourceName},
		{"my.env.txt", []byte("hi"), ErrBadSourceName},
	}
	for _, tc := range cases {
		if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: tc.file, Data: tc.content, Done: true}); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.file, err, tc.want)
		}
	}
	// A first piece too short to check the kind is refused unless it is the whole file.
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "a.txt", Data: []byte("short")}); !errors.Is(err, ErrBadInput) {
		t.Errorf("short first piece: err = %v, want ErrBadInput", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("files left = %v", left)
	}
	if _, err := os.Stat(filepath.Join(notebookDirFor(folder.root, name), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("a file was written outside sources: %v", err)
	}
}

func TestAddSourceRefusesAnExistingName(t *testing.T) {
	folder, name, dir := sourcesFixture(t, map[string]string{"paper.pdf": "%PDF-1.7\nold"})
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "paper.pdf", Data: []byte("%PDF-1.7\nnew"), Done: true}); !errors.Is(err, ErrSourceExists) || err.Error() != "You already have a file called paper.pdf. Rename your copy and add it again." {
		t.Fatalf("err = %v, want ErrSourceExists naming paper.pdf", err)
	}
	// A file put in the folder while the upload ran is not replaced either.
	content := pdfOf(sourceSniffBytes * 2)
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadTwo, File: "late.pdf", Data: content[:sourceSniffBytes]}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "late.pdf"), []byte("%PDF-1.7\nmine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadTwo, File: "late.pdf", Offset: sourceSniffBytes, Data: content[sourceSniffBytes:], Done: true}); !errors.Is(err, ErrSourceExists) {
		t.Fatalf("late: err = %v, want ErrSourceExists", err)
	}
	for file, want := range map[string]string{"paper.pdf": "%PDF-1.7\nold", "late.pdf": "%PDF-1.7\nmine"} {
		if got, _ := os.ReadFile(filepath.Join(dir, file)); string(got) != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
	if left := uploadLeftovers(t, dir); len(left) != 0 {
		t.Fatalf("leftover files %v", left)
	}
}

func TestAddSourceRefusesALinkedSourcesFolderOrPartialFile(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	outside := t.TempDir()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "a.txt", Data: []byte("hi"), Done: true}); !errors.Is(err, ErrSourceUnsupported) {
		t.Fatalf("linked folder: err = %v, want ErrSourceUnsupported", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote through the link: %v", entries)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A partial file swapped for a link is not written through.
	target := filepath.Join(outside, "target")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, sourceUploadPrefix+uploadOne)); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "a.txt", Offset: 0, Data: []byte("hi"), Done: true}); err == nil {
		t.Fatal("wrote to a linked partial file")
	}
	if got, _ := os.ReadFile(target); len(got) != 0 {
		t.Fatalf("target = %q", got)
	}
}

func TestAddSourceLimitsUploadsAtOnceAndClearsStaleOnes(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	start := func(upload, file string) error {
		_, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: upload, File: file, Data: pdfOf(sourceSniffBytes)})
		return err
	}
	for i, upload := range []string{uploadOne, uploadTwo, uploadThree} {
		if err := start(upload, string(rune('a'+i))+".pdf"); err != nil {
			t.Fatal(err)
		}
	}
	if err := start(uploadFour, "d.pdf"); !errors.Is(err, ErrSourceUploadsBusy) {
		t.Fatalf("fourth upload: err = %v, want ErrSourceUploadsBusy", err)
	}
	old := time.Now().Add(-2 * sourceUploadStale)
	if err := os.Chtimes(filepath.Join(dir, sourceUploadPrefix+uploadOne), old, old); err != nil {
		t.Fatal(err)
	}
	if err := start(uploadFour, "d.pdf"); err != nil {
		t.Fatalf("after one went stale: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, sourceUploadPrefix+uploadOne)); !os.IsNotExist(err) {
		t.Fatalf("stale partial file kept: %v", err)
	}
}

func TestAddSourceAnswersALastPieceSentAgainAsDone(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	content := pdfOf(sourceSniffBytes * 3)
	first := SourceChunk{Upload: uploadOne, File: "paper.pdf", Data: content[:sourceSniffBytes*2]}
	last := SourceChunk{Upload: uploadOne, File: "paper.pdf", Offset: sourceSniffBytes * 2, Data: content[sourceSniffBytes*2:], Done: true}
	for _, chunk := range []SourceChunk{first, last, last} {
		if _, err := folder.AddSource(context.Background(), name, chunk); err != nil {
			t.Fatalf("offset %d: %v", chunk.Offset, err)
		}
	}
	// A whole file in one piece, sent again after its answer was lost, is done too.
	whole := SourceChunk{Upload: uploadTwo, File: "notes.txt", Data: []byte("hello\n"), Done: true}
	for range 2 {
		if source, err := folder.AddSource(context.Background(), name, whole); err != nil || source.Size != 6 {
			t.Fatalf("whole file: source=%+v err=%v", source, err)
		}
	}
	// A different last piece for a file of the same name is still refused.
	other := last
	other.Data = bytes.Repeat([]byte("y"), len(last.Data))
	if _, err := folder.AddSource(context.Background(), name, other); !errors.Is(err, ErrSourceUploadLost) {
		t.Fatalf("other last piece: err = %v, want ErrSourceUploadLost", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "paper.pdf")); !bytes.Equal(got, content) {
		t.Fatal("paper.pdf changed")
	}
	if left := uploadLeftovers(t, dir); len(left) != 0 {
		t.Fatalf("leftover files %v", left)
	}
}
