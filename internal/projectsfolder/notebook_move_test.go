package projectsfolder

import (
	"crypto/sha256"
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

func TestMoveProblems(t *testing.T) {
	for _, problem := range []string{"odd", "link", "history", "unsafe", "old", "secret", "upload", "outside", "large"} {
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
				if err != nil || len(list.Blockers) != 0 || len(list.Skipped) != 1 {
					t.Fatalf("%+v %v", list, err)
				}
				return
			}
			if problem == "odd" && !slices.Contains(list.Unreadable, odd) {
				t.Fatalf("name lost: %+v", list)
			}
			if err == nil && len(list.Blockers) == 0 {
				t.Fatalf("not blocked: %+v", list)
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
