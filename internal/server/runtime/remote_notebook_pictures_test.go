package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func testPNG(size int, mark string) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"+mark), bytes.Repeat([]byte("x"), size-8-len(mark))...)
}

const pictureUpload = "0123456789abcdef0123456789abcdef"

func checkListedPicture(t *testing.T, listed notebookResult, size int) {
	t.Helper()
	var data struct{ Pictures []projectsfolder.Picture }
	if err := json.Unmarshal(listed.Data, &data); !listed.OK || err != nil || len(data.Pictures) != 1 {
		t.Fatalf("list = %s, err = %v", listed.Data, err)
	}
	if picture := data.Pictures[0]; picture.File != "Kitchen plan.png" || picture.Size != int64(size) || picture.UpdatedAt.IsZero() {
		t.Fatalf("picture = %+v, want Kitchen plan.png with size %d and update time", picture, size)
	}
}

func TestPictureCallsAddListAndReadAPicture(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	call := func(kind string, args any) notebookResult {
		return deliverNow(t.Context(), root, notebookCallFor(t, "call", kind, notebook, args))
	}
	content := testPNG(projectsfolder.MaxPictureReadBytes+1000, "plan")
	size := 0
	for offset := 0; offset < len(content); offset += projectsfolder.MaxPictureChunkBytes {
		end := min(offset+projectsfolder.MaxPictureChunkBytes, len(content))
		size = end
		piece := call("add_picture", map[string]any{"upload": pictureUpload, "file": "Kitchen plan.png", "offset": offset, "data": content[offset:end], "done": end == len(content), "credits": ""})
		if !piece.OK || string(piece.Data) != fmt.Sprintf(`{"file":"Kitchen plan.png","size":%d}`, size) {
			t.Fatalf("piece at %d = %+v data = %s", offset, piece, piece.Data)
		}
	}
	checkListedPicture(t, call("list_pages", map[string]string{}), size)
	var read []byte
	for len(read) < size {
		piece := call("read_picture", map[string]any{"file": "Kitchen plan.png", "offset": len(read), "limit": projectsfolder.MaxPictureReadBytes})
		var data struct {
			Size int
			Hash string
			Data []byte
		}
		if err := json.Unmarshal(piece.Data, &data); !piece.OK || err != nil || data.Size != size || len(data.Hash) != 64 || len(data.Data) == 0 {
			t.Fatalf("piece at %d = %+v err = %v", len(read), piece, err)
		}
		read = append(read, data.Data...)
	}
	if !bytes.Equal(read, content) {
		t.Fatal("the pieces do not make the picture")
	}
	for _, refusal := range []struct {
		kind string
		args map[string]any
		code string
	}{
		{"add_picture", map[string]any{"upload": pictureUpload, "file": "../plan.png", "data": testPNG(100, ""), "done": true}, "invalid"},
		{"add_picture", map[string]any{"upload": pictureUpload, "file": "page.png", "data": []byte("<!doctype html>"), "done": true}, "invalid"},
		{"add_picture", map[string]any{"upload": pictureUpload, "file": "big.png", "offset": projectsfolder.MaxPictureBytes, "data": []byte("x"), "done": true}, "picture_too_large"},
		{"add_picture", map[string]any{"upload": strings.Repeat("a", 32), "file": "late.png", "offset": 10, "data": []byte("x"), "done": true}, "upload_lost"},
		{"read_picture", map[string]any{"file": "Missing.png", "limit": 10}, "not_found"},
		{"read_picture", map[string]any{"file": "welcome.md", "limit": 10}, "invalid"},
		{"read_picture", map[string]any{"file": "Kitchen plan.png", "limit": 10, "short_id": "0123abcd"}, "not_found"},
		{"read_picture", map[string]any{"file": "Kitchen plan.png", "limit": projectsfolder.MaxPictureReadBytes + 1}, "invalid"},
	} {
		if answer := call(refusal.kind, refusal.args); answer.OK || answer.Code != refusal.code || answer.Message == "" {
			t.Errorf("%s %v = %+v, want %s", refusal.kind, refusal.args["file"], answer, refusal.code)
		}
	}
	if aborted := call("abort_picture", map[string]any{"upload": pictureUpload}); !aborted.OK {
		t.Fatalf("abort = %+v", aborted)
	}
}

// An empty list is not the same as an old Worker, which sends no pictures at all.
func TestANotebookWithoutPicturesListsNone(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	listed := deliverNow(t.Context(), root, notebookCallFor(t, "call", "list_pages", notebook, map[string]string{}))
	if !listed.OK || !strings.Contains(string(listed.Data), `"pictures":[]`) {
		t.Fatalf("list = %s", listed.Data)
	}
}

func TestAnAgentsPicturesArePartOfItsResult(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	finished := runFolderTestJob(t, root, notebook, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, "", runnerFunc(func(task harness.Task) error {
		if !strings.Contains(task.Prompt, "PNG, JPEG, GIF or WebP") {
			t.Errorf("the agent is not told how to add a picture:\n%s", task.Prompt)
		}
		pages := filepath.Join(task.WorkDir, "pages")
		mustWrite(t, filepath.Join(pages, "0000000a-kitchen.md"), "# Kitchen\n\n![Kitchen plan](Kitchen%20plan.png)\n", 0o600)
		mustWrite(t, filepath.Join(pages, "Kitchen plan.png"), string(testPNG(5000, "plan")), 0o600)
		mustWrite(t, filepath.Join(pages, "Fake.png"), "<svg/>", 0o600)
		return nil
	}), resolvedTempDir(t))
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("status = %s", finished.Status)
	}
	args := map[string]string{"short_id": notebookTestJobID[:8], "request": "Draw"}
	review := deliverNow(t.Context(), root, notebookCallFor(t, "review", "review", notebook, args))
	var data projectsfolder.ReviewResult
	if err := json.Unmarshal(review.Data, &data); err != nil || len(data.Pages) != 3 {
		t.Fatalf("review = %s err = %v", review.Data, err)
	}
	for _, page := range data.Pages {
		if bad := page.Path == "pages/Fake.png"; page.Status != "added" || (page.Problem != "") != bad {
			t.Errorf("%s = %s, problem %q", page.Path, page.Status, page.Problem)
		}
	}
	if kept := deliverNow(t.Context(), root, notebookCallFor(t, "keep", "keep_supported", notebook, args)); !kept.OK {
		t.Fatalf("keep = %+v", kept)
	}
	checkListedPicture(t, deliverNow(t.Context(), root, notebookCallFor(t, "call", "list_pages", notebook, map[string]string{})), 5000)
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
	put("Fake.png", []byte("<html>"), 0)
	dir, _, err := prepareProjectNotes(t.Context(), root, notesClaim(site, 1, remoteWorkerNotebook{notebook, "House"}), resolvedTempDir(t))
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
		`could not copy every page and picture of the notebook "House"`,
	} {
		if !strings.Contains(string(index), want) {
			t.Errorf("the index lacks %q:\n%s", want, index)
		}
	}
	if strings.Contains(string(index), "Fake.png") {
		t.Errorf("a file that is not a picture is in the index:\n%s", index)
	}
}
