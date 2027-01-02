package restapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const transferPath = "/v1/folder/notebooks/plan/move"

type transferFixture struct {
	*noteServer
	folder *projectsfolder.Folder
	dir    string
	reader projectsfolder.MoveReader
	before func(projectsfolder.MoveRequest)
	alter  func(*projectsfolder.MoveList)
	// refuse makes the Worker say that the folder holds no notebook.
	refuse bool
}

func newTransfer(t *testing.T) *transferFixture {
	store, db := newPostgresAPIDatabase(t, 5, restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	s := &noteServer{t: t, store: store, db: db, handler: newPostgresRemoteWorkerHandler(t, store)}
	return newTransferOn(s)
}

func newTransferOn(s *noteServer) *transferFixture {
	t := s.t
	s.report("plan")
	s.handler.config.FileStore = filestore.NewFolder(t.TempDir())
	root := t.TempDir()
	f, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	s.check(err)
	s.check(f.NewNotebookNamed(t.Context(), "plan", "Plan", "blank"))
	x := &transferFixture{noteServer: s, folder: f, dir: filepath.Join(root, "plan")}
	t.Cleanup(serveNotebookWorker(s.handler, x.answer))
	return x
}
func (x *transferFixture) write(path, body string) {
	file := filepath.Join(x.dir, path)
	x.check(os.MkdirAll(filepath.Dir(file), 0755))
	x.check(os.WriteFile(file, []byte(body), 0600))
}
func (x *transferFixture) answer(op notebookOpDeliver) (any, bool) {
	ctx := x.t.Context()
	var q projectsfolder.MoveRequest
	var result any
	var err error
	switch op.Kind {
	case "move_list", "move_read":
		if err = json.Unmarshal(op.Args, &q); err != nil {
			break
		}
		if x.before != nil {
			x.before(q)
		}
		if x.refuse {
			notebookWorkerSync(x.handler, notebookResultDTO{ID: op.ID, Code: "not_found"})
			return nil, false
		}
		if op.Kind == "move_list" {
			page, e := x.reader.List(ctx, x.folder, "plan", q)
			if x.alter != nil {
				x.alter(&page)
			}
			result, err = page, e
		} else {
			result, err = x.reader.Read(ctx, x.folder, "plan", q)
		}
	case "read_page":
		p, text, e := x.folder.ReadPage(ctx, "plan", welcomePath)
		err = e
		result = map[string]any{"content": text, "page": p}
	case "save_page":
		var in struct {
			Content string
			Base    string `json:"base_hash"`
		}
		if err = json.Unmarshal(op.Args, &in); err != nil {
			break
		}
		result, err = x.folder.SavePage(ctx, "plan", welcomePath, in.Content, in.Base, projectsfolder.ActorYou, "Save")
	case "discard":
		result = map[string]any{}
	default:
		x.t.Errorf("unexpected call %s", op.Kind)
	}
	if errors.Is(err, projectsfolder.ErrPageChanged) {
		notebookWorkerSync(x.handler, notebookResultDTO{ID: op.ID, Code: "page_changed"})
		return nil, false
	}
	if err != nil {
		x.t.Error(err)
	}
	return result, true
}

// settle waits for the move at work.
func (x *transferFixture) settle() {
	x.handler.notebooks.move.Lock()
	defer x.handler.notebooks.move.Unlock()
}

// run lets the server look at the folder as if its next try were due.
func (x *transferFixture) run(state, reason string) {
	x.t.Helper()
	f, n := x.handler.folders, x.handler.notebooks
	f.mu.Lock()
	f.settling = time.Time{}
	f.mu.Unlock()
	n.mu.Lock()
	n.tries = nil
	n.mu.Unlock()
	x.handler.moveFolders()
	x.settle()
	x.shows(state, reason)
}
func (x *transferFixture) shows(state, reason string) {
	x.t.Helper()
	body := x.want(200, "", "GET", transferPath, "")
	var result transferStatus
	x.check(json.Unmarshal([]byte(body), &result))
	if result.State != state || result.Message != reason {
		x.t.Fatalf("got %s, want %s %s", body, state, reason)
	}
}

func TestPostgresNotebookTransfer(t *testing.T) {
	x := newTransfer(t)
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = x.dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	x.write("pages/old.png", "\x89PNG\r\n\x1a\nold")
	for i := range 66 {
		if i == 1 {
			x.check(os.Remove(filepath.Join(x.dir, "pages/old.png")))
		}
		x.write("pages/a.md", fmt.Sprint(i))
		git("add", "-A")
		git("commit", "-qm", "version")
	}
	x.write("pages/a.md", "outside")
	x.write("sources/menu.txt", "lunch")
	picture := "\x89PNG\r\n\x1a\n" + strings.Repeat("p", (10<<20)-8)
	x.write("pages/large.png", picture)
	x.check(x.store.SaveLivePageComment("plan", "pages/a.md", "comment", json.RawMessage(`{"body":"why"}`)))
	x.write(welcomePath, "abc")
	live := x.editor()
	live.handler.folders.sync(moveReport("worker-one", "boot-one"))
	x.handler.live = live.handler.live
	t.Cleanup(serveNotebookWorker(live.handler, x.answer))
	snap := live.open("alice")
	live.mustStep("alice", snap, 0, "first", `[3,[0,"!"]]`)
	starts := 0
	x.before = func(q projectsfolder.MoveRequest) {
		if q.Head != "" {
			return
		}
		starts++
		if starts == 2 {
			live.mustStep("alice", snap, 1, "during", `[4,[0,"?"]]`)
			x.handler.moveFolders() // the next report of the Worker
			if _, err := x.handler.pages.Save(t.Context(), "plan", welcomePath, "wrong", "", ""); !errors.Is(err, errNotebookMoving) {
				t.Errorf("write: %v", err)
			}
		}
	}
	x.run("folder", moveTyping)
	live.clock.Advance(liveTypingQuiet)
	snap = live.open("alice")
	x.run("database", "")
	if starts != 3 {
		t.Fatal(starts)
	}
	x.saved(welcomePath, "abc!")
	if after := live.open("alice"); after.Text != "abc!?" {
		t.Fatal(after.Text)
	}
	n, text, err := x.store.ReadNote(t.Context(), "plan", "pages/a.md")
	x.check(err)
	if text != "outside" || n.Version != 67 {
		t.Fatal(text, n.Version)
	}
	comments, err := x.store.ListLivePageComments("plan", liveNotePrefix+n.ID)
	x.check(err)
	if len(comments) != 1 {
		t.Fatal(comments)
	}
	for kind, data := range map[string][2]string{restjobs.NotePicture: {"large.png", picture}, restjobs.NoteSource: {"menu.txt", "lunch"}} {
		b, err := x.handler.readNoteFile(t.Context(), "plan", kind, data[0])
		x.check(err)
		if string(b) != data[1] {
			t.Fatal(kind)
		}
	}
	var count int
	x.check(x.db.QueryRow(`SELECT count(*) FROM factory_note_files WHERE name='old.png' AND state='deleted'`).Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
	// The folder stays, and what happens there never reaches the database again.
	x.write("pages/a.md", "old computer")
	x.handler.folders.sync(moveReport("worker-one", "boot-after"))
	x.run("database", "")
	x.saved("pages/a.md", "outside")
	wantError := x.store.GuardWorkerWrite(t.Context(), "plan", func() { t.Error("the folder took a save") })
	if !errors.Is(wantError, restjobs.ErrNotebookNotOnWorker) {
		t.Fatal(wantError)
	}
}

func TestPostgresNotebookTransferBlockers(t *testing.T) {
	x := newTransfer(t)
	for _, reason := range []string{projectsfolder.MoveLarge, projectsfolder.MoveUnfinished, projectsfolder.ErrSecretsTracked.Error(), projectsfolder.ErrUnsafeGitConfig.Error(), "Factory cannot move notes from a SHA-256 repository.", moveFailed, "Review the waiting changes first.", moveUpdate} {
		x.alter = func(page *projectsfolder.MoveList) {
			switch reason {
			case moveUpdate:
				page.Items[0].Version = nil
			case "Review the waiting changes first.":
				page.Waiting = []string{"12345678"}
			default:
				page.Blockers = []string{reason}
			}
		}
		x.run("folder", reason)
		x.check(x.store.GuardWorkerWrite(t.Context(), "plan", func() {}))
	}
	x.alter = nil
	x.handler.folders.sync(moveReport("other", "boot-two"))
	x.run("folder", moveDuplicate)
}

func TestPostgresNotebookTransferChanges(t *testing.T) {
	for _, step := range []string{"copy", "verify", "late", "boot", "duplicate", "away", "first away", "read away", "verify away", "late away", "boot sync", "outside"} {
		t.Run(step, func(t *testing.T) {
			x := newTransfer(t)
			if step == "read away" {
				x.write("sources/book.txt", strings.Repeat("x", 600<<10))
			}
			starts := 0
			x.before = func(q projectsfolder.MoveRequest) {
				if q.Head == "" {
					starts++
				}
				if step == "first away" && starts == 1 || step == "late away" && starts == 3 || step == "verify away" && q.Verify || step == "read away" && q.Head != "" && !q.Verify {
					x.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
				}
				if step == "outside" && q.Verify {
					x.write("another.txt", "other")
				}
				if starts == 2 && q.Head == "" {
					switch step {
					case "copy":
						x.write("pages/a.md", "drained")
					case "boot sync":
						x.handler.syncNotebooks(notebookSyncRequest{WorkerID: "worker-one", BootID: "new"})
					case "boot":
						x.handler.folders.sync(moveReport("worker-one", "new"))
					case "duplicate":
						x.handler.folders.sync(moveReport("other", "boot-two"))
						x.handler.folders.sync(folderSyncRequest{WorkerID: "other", BootID: "boot-two"})
					case "away":
						x.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
					}
				}
				if step == "verify" && q.Verify || step == "late" && starts == 3 {
					x.write("pages/a.md", "late")
				}
			}
			switch step {
			case "copy":
				x.run("database", "")
				x.saved("pages/a.md", "drained")
			case "outside":
				x.run("folder", "Save or remove your changes to these files first.")
			case "late", "late away":
				x.run("database", moveLate)
			case "duplicate":
				x.run("folder", moveDuplicate)
			case "away", "first away", "verify away", "read away":
				x.run("folder", moveAway)
			default:
				x.run("folder", moveChanged)
			}
			if step != "copy" && step != "late" && step != "late away" {
				x.check(x.store.GuardWorkerWrite(t.Context(), "plan", func() {}))
			}
		})
	}
}
