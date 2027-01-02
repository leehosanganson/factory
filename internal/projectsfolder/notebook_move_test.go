package projectsfolder

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func moveFixture(t *testing.T) (*Folder, string, string) {
	t.Helper()
	f := openFolder(t, t.TempDir(), plentyLimits())
	name := "check"
	dir := filepath.Join(f.Root(), name)
	if err := f.writeNotebookFiles(t.Context(), dir, "Check", "blank", nil); err != nil {
		t.Fatal(err)
	}
	return f, name, dir
}

func moveTree(t *testing.T, dir string) map[string]string {
	result := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		result[path] = "dir"
		if !e.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			result[path] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestMoveEmpty(t *testing.T) {
	f, name, _ := moveFixture(t)
	var reader MoveReader
	list, err := reader.List(t.Context(), f, name, MoveRequest{})
	if err != nil || !ValidVersionID(list.Head) || len(list.Items) != 0 || len(list.Blockers) != 0 || list.More {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestMoveHistory(t *testing.T) {
	f, name, dir := moveFixture(t)
	ctx := t.Context()
	commit := func() { testGit(t, dir, "add", "-A"); testGit(t, dir, "commit", "-m", "version") }
	page := "pages/Café plan.md"
	for i := range 65 {
		writeFile(t, filepath.Join(dir, page), fmt.Sprint(i))
		commit()
	}
	main := testGit(t, dir, "branch", "--show-current")
	testGit(t, dir, "checkout", "-b", "other")
	writeFile(t, filepath.Join(dir, "pages/other.md"), "side")
	commit()
	testGit(t, dir, "checkout", main)
	testGit(t, dir, "rm", page)
	commit()
	testGit(t, dir, "merge", "--no-ff", "-m", "join", "other")
	writeFile(t, filepath.Join(dir, page), "again")
	writeFile(t, filepath.Join(dir, "pages/old.png"), "\x89PNG\r\n\x1a\n"+strings.Repeat("x", 512<<10))
	commit()
	testGit(t, dir, "rm", "pages/old.png")
	commit()
	writeFile(t, filepath.Join(dir, page), "outside")
	writeFile(t, filepath.Join(dir, "sources/menu.txt"), "upload")
	before := moveTree(t, dir)
	var reader MoveReader
	var req MoveRequest
	var texts []string
	pages, pictures, uploads := 0, 0, 0
	for {
		list, err := reader.List(ctx, f, name, req)
		if err != nil || len(list.Blockers) > 0 || len(list.Skipped) > 0 {
			t.Fatalf("%v %v %v", err, list.Blockers, list.Skipped)
		}
		pages++
		req.Head = list.Head
		for _, item := range list.Items {
			if item.Path == page && (item.Version == nil || item.Version.Time.IsZero() || item.Version.ID != item.Commit || item.Commit != "" && item.Version.Description != "version") {
				t.Fatalf("history metadata: %+v", item.Version)
			}
			if item.Removed {
				if item.Path == page {
					texts = append(texts, "removed")
				}
			} else {
				var data []byte
				for len(data) < item.Size {
					req.Offset = len(data)
					piece, err := reader.Read(ctx, f, name, req)
					if err != nil || len(piece.Data) == 0 || len(piece.Data) > 512<<10 || fmt.Sprintf("%x", sha256.Sum256(piece.Data)) != piece.SHA256 {
						t.Fatalf("piece for %v: %v", item, err)
					}
					data = append(data, piece.Data...)
				}
				if fmt.Sprintf("%x", sha256.Sum256(data)) != item.SHA256 {
					t.Fatal(item)
				}
				switch item.Path {
				case page:
					texts = append(texts, string(data))
				case "pages/old.png":
					pictures++
				case "sources/menu.txt":
					uploads++
				case "pages/other.md":
					if string(data) != "side" {
						t.Fatal(item)
					}
				default:
					t.Fatal(item)
				}
			}
			req.Index++
			req.Offset = 0
		}
		if !list.More {
			break
		}
	}
	if pages < 2 || pictures != 1 || uploads != 1 || len(texts) != 68 || texts[0] != "0" || !slices.Equal(texts[64:], []string{"64", "removed", "again", "outside"}) {
		t.Fatalf("%d pages, %d pictures, %d uploads: %v", pages, pictures, uploads, texts)
	}
	if !maps.Equal(before, moveTree(t, dir)) {
		t.Fatal("the check changed the folder")
	}
}

func TestMoveMergeHead(t *testing.T) {
	for _, tc := range []struct{ first, second, result string }{
		{"X", "Y", "X"}, {"Y", "X", "X"}, {"X", "Y", "Y"}, {"Y", "X", "Y"},
		{"", "Y", "Y"}, {"Y", "", "Y"}, {"", "Y", ""}, {"Y", "", ""},
	} {
		t.Run(fmt.Sprintf("%s+%s=%s", tc.first, tc.second, tc.result), func(t *testing.T) {
			f, name, dir := moveFixture(t)
			const path = "pages/x.md"
			save := func(text string) {
				if text == "" {
					testGit(t, dir, "rm", path)
				} else {
					writeFile(t, filepath.Join(dir, path), text)
					testGit(t, dir, "add", path)
				}
				testGit(t, dir, "commit", "-m", "change")
			}
			save("base")
			testGit(t, dir, "branch", "side")
			save(tc.first)
			testGit(t, dir, "checkout", "side")
			save(tc.second)
			testGit(t, dir, "checkout", "main")
			testGit(t, dir, "merge", "--no-commit", "-s", "ours", "side")
			if tc.result != tc.first {
				testGit(t, dir, "restore", "--source=side", "--staged", "--worktree", path)
			}
			testGit(t, dir, "commit", "-m", "merge")
			var reader MoveReader
			list, err := reader.List(t.Context(), f, name, MoveRequest{})
			if err != nil || len(list.Blockers) != 0 || len(list.Items) < 3 {
				t.Fatalf("%+v %v", list, err)
			}
			last := list.Items[len(list.Items)-1]
			if last.Path != path || last.Commit == "" || last.Removed != (tc.result == "") || !last.Removed && last.SHA256 != moveHash([]byte(tc.result)) {
				t.Fatalf("want HEAD %q, got %+v", tc.result, last)
			}
		})
	}
}

func TestMoveRemovedUnsupported(t *testing.T) {
	f, name, dir := moveFixture(t)
	for _, path := range []string{"pages/notes.txt", "pages/sub/a.md"} {
		writeFile(t, filepath.Join(dir, path), "ignored")
	}
	testGit(t, dir, "add", "pages")
	testGit(t, dir, "commit", "-m", "add")
	testGit(t, dir, "rm", "-r", "pages")
	testGit(t, dir, "commit", "-m", "remove")
	var reader MoveReader
	list, err := reader.List(t.Context(), f, name, MoveRequest{})
	if err != nil || len(list.Blockers) != 0 || len(list.Skipped) != 4 || len(list.Items) != 4 || slices.ContainsFunc(list.Items, func(i MoveItem) bool { return !i.Skipped }) {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestMoveProblems(t *testing.T) {
	for problem, want := range map[string]string{
		"odd": moveUnreadable, "link": moveUnreadable,
		"history": "", "old": "",
		"unsafe": unsafeGitConfigReason, "secret": ErrSecretsTracked.Error(),
		"upload": MoveUnfinished, "large": MoveLarge,
		"outside": "Save or remove your changes to these files first.",
		"sha256":  "Factory cannot move notes from a SHA-256 repository.",
	} {
		t.Run(problem, func(t *testing.T) {
			f, name, dir := moveFixture(t)
			page := "pages/plan.md"
			odd := "pages/plan \"東京\"\n.md"
			switch problem {
			case "odd":
				writeFile(t, filepath.Join(dir, odd), "text")
				testGit(t, dir, "add", odd)
				testGit(t, dir, "commit", "-m", "odd")
			case "link":
				if err := os.Symlink("../.git/config", filepath.Join(dir, page)); err != nil {
					t.Fatal(err)
				}
			case "history":
				head := testGit(t, dir, "rev-parse", "HEAD")
				if err := os.Remove(filepath.Join(dir, ".git/objects", head[:2], head[2:])); err != nil {
					t.Fatal(err)
				}
			case "sha256":
				if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
					t.Fatal(err)
				}
				testGit(t, dir, "init", "--object-format=sha256")
				testGit(t, dir, "add", "-A")
				testGit(t, dir, "commit", "-m", "sha256")
			case "unsafe":
				testGit(t, dir, "config", "core.hooksPath", "bad")
			case "old":
				writeFile(t, filepath.Join(dir, page), "\x00")
				testGit(t, dir, "add", page)
				testGit(t, dir, "commit", "-m", "binary")
				writeFile(t, filepath.Join(dir, page), "valid")
			case "secret":
				writeFile(t, filepath.Join(dir, ".env"), "fixture")
				testGit(t, dir, "add", "-f", ".env")
				testGit(t, dir, "commit", "-m", "tracked")
			case "upload":
				writeFile(t, filepath.Join(dir, "sources/.upload-123"), "partial")
			case "outside":
				writeFile(t, filepath.Join(dir, "outside"), "changed")
			case "large":
				for i := range MaxNotebookPages + 1 {
					writeFile(t, filepath.Join(dir, fmt.Sprintf("pages/%d.md", i)), "text")
				}
			}
			var reader MoveReader
			list, err := reader.List(t.Context(), f, name, MoveRequest{})
			if problem == "old" {
				if err != nil || len(list.Blockers) != 0 || !slices.Equal(list.Skipped, []string{list.Head + ":" + page}) {
					t.Fatalf("%+v %v", list, err)
				}
				return
			}
			if problem == "odd" && !slices.Contains(list.Unreadable, odd) {
				t.Fatalf("name lost: %+v", list)
			}
			if problem == "history" {
				if err != ErrUnsupportedLayout {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err != nil || !slices.Equal(list.Blockers, []string{want}) {
				t.Fatalf("want %q, got %v, %v", want, list.Blockers, err)
			}
		})
	}
}

func TestMoveRejectsForeignHistory(t *testing.T) {
	f, name, dir := moveFixture(t)
	testGit(t, dir, "checkout", "-b", "unrelated")
	writeFile(t, filepath.Join(dir, "pages/other.md"), "not in notebook history")
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-m", "other")
	other := testGit(t, dir, "rev-parse", "HEAD")
	testGit(t, dir, "checkout", "main")
	var reader MoveReader
	list, err := reader.List(t.Context(), f, name, MoveRequest{})
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	if _, err := reader.List(t.Context(), f, name, MoveRequest{Head: other}); err == nil {
		t.Fatal("accepted another branch")
	}
	if _, err := reader.Read(t.Context(), f, name, MoveRequest{Head: other}); err == nil {
		t.Fatal("read another branch")
	}
}

func TestMoveWaiting(t *testing.T) {
	f, name, dir := resultFixture(t)
	publishTestResult(t, dir, "aaaaaaaa", editWelcomeAndAddNew(t, dir))
	var reader MoveReader
	list, err := reader.List(t.Context(), f, name, MoveRequest{})
	if err != nil || !slices.Equal(list.Waiting, []string{"aaaaaaaa"}) || len(list.Blockers) == 0 {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestMoveDisappearingGitEntry(t *testing.T) {
	visit := moveGitEntry(t.Context(), ".git")
	path := ".git/objects/ab"
	if err := visit(path, nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}); err != nil {
		t.Fatal(err)
	}
	if visit(path, nil, fs.ErrPermission) != ErrUnsupportedLayout || visit(".git", nil, fs.ErrNotExist) != ErrUnsupportedLayout {
		t.Fatal("ignored missing repository or permission failure")
	}
}

func TestMoveInlineBudget(t *testing.T) {
	f, name, dir := moveFixture(t)
	for i := range 6 {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("pages/%d.md", i)), strings.Repeat("a", MaxPageBytes))
	}
	var reader MoveReader
	var q MoveRequest
	for {
		list, err := reader.List(t.Context(), f, name, q)
		raw, _ := json.Marshal(list)
		if err != nil || len(raw) > 768<<10 || len(list.Items) == 0 {
			t.Fatalf("page %d bytes, %v", len(raw), err)
		}
		for _, item := range list.Items {
			if len(item.Data) != MaxPageBytes || moveHash(item.Data) != item.SHA256 {
				t.Fatal("missing or corrupt inline text")
			}
		}
		q.Head = list.Head
		q.Index += len(list.Items)
		if !list.More {
			break
		}
	}
	if q.Index != 6 {
		t.Fatal(q.Index)
	}
}

func TestMoveWorkingBatches(t *testing.T) {
	f, name, dir := moveFixture(t)
	for _, path := range []string{"pages/a.png", "pages/b.png"} {
		writeFile(t, filepath.Join(dir, path), "\x89PNG\r\n\x1a\n"+strings.Repeat("x", 8<<20))
	}
	var reader MoveReader
	var q MoveRequest
	for _, verify := range []bool{false, true} {
		q.Verify = verify
		list, err := reader.List(t.Context(), f, name, q)
		if err != nil || !list.Pending {
			t.Fatalf("verify=%v: want another batch: %v", verify, err)
		}
		q.Head = list.Head
		for list.Pending || list.More {
			list, err = reader.List(t.Context(), f, name, q)
			if err != nil {
				t.Fatal(err)
			}
			q.Index += len(list.Items)
		}
		if q.Index != 2 || list.Verified != verify {
			t.Fatalf("%+v %v", q, list)
		}
	}
}

func TestMoveChanged(t *testing.T) {
	f, name, dir := moveFixture(t)
	path := filepath.Join(dir, "sources/menu.txt")
	writeFile(t, path, "first")
	var reader MoveReader
	list, err := reader.List(t.Context(), f, name, MoveRequest{})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	writeFile(t, path, "other")
	for _, index := range []int{-1, 0, 1} {
		if _, err := reader.Read(t.Context(), f, name, MoveRequest{Head: list.Head, Index: index}); err == nil {
			t.Fatal("read changed or unlisted file")
		}
	}
}
