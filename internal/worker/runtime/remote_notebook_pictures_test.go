package runtime

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPNG(size int, mark string) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"+mark), bytes.Repeat([]byte("x"), size-8-len(mark))...)
}

func TestProjectNotesHoldTheirPicturesWithinALimit(t *testing.T) {
	root, notebook, site := notebookTestFolder(t)
	writeNote(t, root, notebook, "Kitchen.md", "![Plan](Plan%20&%20cost.png)", 1)
	put := func(file string, content []byte, age int) {
		path := filepath.Join(root, notebook, "pages", file)
		mustWrite(t, path, string(content), 0o600)
		changed := time.Now().Add(-time.Duration(age) * time.Hour)
		if err := os.Chtimes(path, changed, changed); err != nil {
			t.Fatal(err)
		}
	}
	put("Plan & cost.png", testPNG(1000, "plan"), 0)
	for i := range 4 {
		put(fmt.Sprintf("Photo %d.png", i), testPNG(9<<20, fmt.Sprint(i)), i+1)
	}
	claim := notesClaim(site, 1, remoteWorkerNotebook{notebook, "House"})
	serveNotes(t, root, &claim)
	dir, _, err := prepareProjectNotes(t.Context(), claim, resolvedTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, notebook, "Plan & cost.png")); err != nil || !bytes.Equal(got, testPNG(1000, "plan")) {
		t.Fatalf("the picture beside its page = %d bytes, err = %v", len(got), err)
	}
	pictures, _ := filepath.Glob(filepath.Join(dir, notebook, "*.png"))
	if len(pictures) != 4 {
		t.Fatalf("pictures in the copy = %q", pictures)
	}
	index, _ := os.ReadFile(filepath.Join(dir, projectNotesIndex))
	for _, want := range []string{
		`<picture notebook="House" file="` + notebook + `/Plan & cost.png"`,
		`Pictures left out: "` + notebook + `/Photo 3.png". The copy holds at most 100 pictures and 32 MiB of them.`,
	} {
		if !strings.Contains(string(index), want) {
			t.Errorf("the index lacks %q:\n%s", want, index)
		}
	}
}
