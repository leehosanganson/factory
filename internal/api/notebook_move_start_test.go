package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// moveBench is a server that finds a notebook in a Worker's folder, with a clock that the test moves on.
type moveBench struct {
	*transferFixture
	store *transferStore
	clock *manualLiveClock
	asked int
	log   *moveLog
}

type moveLog struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *moveLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

// lines gives what the log says of notebooks since the last call.
func (l *moveLog) lines() (lines []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for line := range strings.Lines(l.text.String()) {
		if _, text, ok := strings.Cut(strings.TrimSpace(line), "notebook: "); ok {
			lines = append(lines, text)
		}
	}
	l.text.Reset()
	return lines
}

func newMoveBench(t *testing.T) *moveBench {
	x, store := newMemoryTransfer(t)
	b := &moveBench{transferFixture: x, store: store, clock: &manualLiveClock{now: time.Now()}, log: &moveLog{}}
	x.before = func(projectsfolder.MoveRequest) { b.asked++ }
	f, n := x.handler.folders, x.handler.notebooks
	f.mu.Lock()
	f.now = b.clock.Now
	f.mu.Unlock()
	n.mu.Lock()
	n.now = b.clock.Now
	n.mu.Unlock()
	log.SetOutput(b.log)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return b
}

// report is one report of a Worker through the address that Workers use. It waits for a move that it starts.
func (b *moveBench) report(request folderSyncRequest) {
	b.t.Helper()
	body, err := json.Marshal(request)
	b.check(err)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/worker/folder/sync", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	b.handler.remoteFolderSync(w, r)
	if w.Code != 200 {
		b.t.Fatal(w.Code, w.Body)
	}
	b.settle()
}

// pass moves the clock on. The Worker asked for work in between.
func (b *moveBench) pass(pause time.Duration) {
	b.clock.Advance(pause)
	notebookWorkerSync(b.handler)
}

// after lets time pass and the Worker report again.
func (b *moveBench) after(pause time.Duration) {
	b.t.Helper()
	b.pass(pause)
	b.report(moveReport("worker-one", "boot-one"))
}

func (b *moveBench) says(want ...string) {
	b.t.Helper()
	got := b.log.lines()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		b.t.Fatalf("log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// waits is the log line of a notebook that stays.
func waits(reason string) string { return `"plan" stays in its folder for now: "` + reason + `"` }

const planMoved = `"plan" moved from its folder into the database: 1 notes, 1 versions, 1 files, 0 older versions skipped`

func (b *moveBench) content() string {
	var all strings.Builder
	b.check(filepath.WalkDir(b.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		all.WriteString(path + "\x00" + string(data) + "\x00")
		return err
	}))
	return all.String()
}

func TestMoveStartsByItself(t *testing.T) {
	b := newMoveBench(t)
	before := b.content()
	b.after(0)
	b.shows("database", "")
	b.says(planMoved)
	if b.content() != before {
		t.Fatal("the folder changed")
	}
	// The folder is still reported. It is never read again.
	b.asked = 0
	for range 3 {
		b.after(moveMaxPause)
	}
	b.report(moveReport("worker-one", "boot-later"))
	if b.asked > 0 || b.store.home != "database" {
		t.Fatal(b.asked, b.store.home)
	}
	b.says()
	if code := b.ask("POST", transferPath, "").Code; code < 400 {
		t.Fatal("somebody can still start a move:", code)
	}
}

// Each reason is in the log once, the pause between tries grows, and a new start of the Worker does not wait for it.
func TestMovePause(t *testing.T) {
	b := newMoveBench(t)
	b.alter = func(page *projectsfolder.MoveList) { page.Waiting = []string{"0123456789abcdef"} }
	b.after(0)
	b.says(waits("Review the waiting changes first."))
	for _, minutes := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		b.asked = 0
		b.after(minutes*time.Minute - time.Second)
		if b.asked > 0 {
			t.Fatalf("tried again before %d minutes", minutes)
		}
		b.after(time.Second)
		if b.asked == 0 {
			t.Fatalf("not tried again after %d minutes", minutes)
		}
	}
	b.says()
	b.alter = func(page *projectsfolder.MoveList) { page.Blockers = []string{projectsfolder.MoveLarge} }
	b.after(moveMaxPause)
	b.says(waits(projectsfolder.MoveLarge))
	b.shows("folder", projectsfolder.MoveLarge)
	b.alter = nil
	b.pass(moveMinPause)
	b.report(moveReport("worker-one", "boot-two"))
	b.shows("folder", moveChanged) // Its other calls still come from the old start.
}

type reviewedJob struct{ restjobs.Manager }

func (reviewedJob) Get(id string) (restjobs.Snapshot, error) {
	return restjobs.Snapshot{ID: id, Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "plan"}}, nil
}

// After somebody keeps or discards a result, the notebook does not wait for the long pause.
func TestMoveAfterReview(t *testing.T) {
	b := newMoveBench(t)
	b.alter = func(page *projectsfolder.MoveList) { page.Waiting = []string{"0123456789abcdef"} }
	for range 8 {
		b.after(moveMaxPause)
	}
	b.alter = nil
	b.after(moveMinPause)
	b.shows("folder", "Review the waiting changes first.")
	b.handler.manager = reviewedJob{b.handler.manager}
	b.want(200, "", "POST", "/v1/folder/notebooks/plan/results/"+folderTestJobID+"/discard", "")
	b.after(0)
	b.shows("folder", "Review the waiting changes first.")
	b.after(moveMinPause)
	b.shows("database", "")
}

// What the server sees by itself costs the Worker nothing, and the move follows within a minute after it ends.
func TestMoveWaits(t *testing.T) {
	for _, tt := range []struct {
		name, reason string
		set          func(b *moveBench) (end func())
		pause        time.Duration
	}{
		{"no file store", moveStorage, func(b *moveBench) func() {
			files := b.handler.config.FileStore
			b.handler.config.FileStore = nil
			return func() { b.handler.config.FileStore = files }
		}, moveMinPause},
		{"an agent works", projectsfolder.MoveUnfinished, func(b *moveBench) func() {
			manager := b.handler.manager
			b.handler.manager = moveJobs{manager}
			return func() { b.handler.manager = manager }
		}, moveMinPause},
		{"an upload", projectsfolder.MoveUnfinished, func(b *moveBench) func() {
			id := noteUploadID{"plan", "source", "alice", "one"}
			_, err := b.handler.noteUploads.piece(id, notePieceInput{File: "a.txt", Data: []byte("a")})
			b.check(err)
			return func() {
				_, err := b.handler.noteUploads.piece(id, notePieceInput{Abort: true})
				b.check(err)
			}
		}, moveMinPause},
		{"two Workers", moveDuplicate, func(b *moveBench) func() {
			b.handler.folders.sync(moveReport("worker-two", "boot-two"))
			return func() { b.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two"}) }
		}, moveDuplicatePause},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := newMoveBench(t)
			end := tt.set(b)
			b.after(0)
			b.shows("folder", tt.reason)
			b.says(waits(tt.reason))
			if tt.pause == moveMinPause {
				b.after(moveMinPause)
				b.says()
			}
			if b.asked > 0 {
				t.Fatal("the Worker was asked")
			}
			end()
			b.after(tt.pause - time.Second)
			b.shows("folder", tt.reason)
			b.after(time.Second)
			if tt.reason == moveDuplicate {
				b.after(moveMinPause) // The look just before the end counts.
			}
			b.shows("database", "")
			b.says(planMoved)
		})
	}
}

// One of two Workers restarts just when the pause ends. Its notes may be the newer ones, so nothing moves.
func TestMoveDuplicateRestart(t *testing.T) {
	b := newMoveBench(t)
	b.handler.folders.sync(moveReport("worker-two", "boot-two"))
	b.after(0)
	b.after(moveDuplicatePause - folderReportTTL)
	b.report(moveReport("worker-two", "boot-two"))
	b.after(folderReportTTL + time.Second)
	b.shows("folder", moveDuplicate)
	if b.asked > 0 {
		t.Fatal("moved while the other Worker restarted")
	}
	b.after(moveDuplicatePause)
	b.shows("database", "")
}

// Two Workers have it while it waits for something else, or while another notebook moves. That counts as well.
func TestMoveDuplicateUnseen(t *testing.T) {
	for _, busy := range []bool{false, true} {
		b := newMoveBench(t)
		b.handler.folders.sync(moveReport("worker-two", "boot-two"))
		if busy {
			b.handler.notebooks.move.Lock()
		} else {
			b.store.failing = "lock"
		}
		b.handler.folders.sync(moveReport("worker-one", "boot-one"))
		if busy {
			b.handler.moveFolders()
			b.handler.notebooks.move.Unlock()
		} else {
			b.after(0)
		}
		b.pass(folderReportTTL + time.Second)
		b.after(moveDuplicatePause - 2*folderReportTTL)
		if b.asked > 0 || b.store.home != "" {
			t.Fatal("moved too early", busy)
		}
		b.after(2 * folderReportTTL)
		b.shows("database", "")
	}
}

func TestMoveWorkerAway(t *testing.T) {
	b := newMoveBench(t)
	other := folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two"}
	b.pass(folderReportTTL + time.Second)
	b.report(other)
	b.shows("folder", moveAway)
	b.says(waits(moveAway))
	b.pass(moveMinPause)
	b.report(other)
	b.says()
	b.after(moveMinPause)
	b.shows("database", "")
}

// A new server first hears from every compute: two can have the same notebook.
func TestMoveAfterStart(t *testing.T) {
	b := newMoveBench(t)
	b.handler.folders.settling = b.clock.Now().Add(folderSettle)
	b.after(folderReportTTL)
	b.shows("folder", "")
	b.after(folderSettle)
	b.shows("database", "")
}

// editing opens a note of the folder in a browser.
func (b *moveBench) editing() *liveHarness {
	b.write(welcomePath, "abc")
	live := newFolderLiveHarness(b.t, "")
	live.handler.pages, b.handler.live = b.handler.pages, live.handler.live
	return live
}

func TestMoveWaitsForTyping(t *testing.T) {
	b := newMoveBench(t)
	live := b.editing()
	live.mustStep("alice", live.open("alice"), 0, "first", `[3,[0,"!"]]`)
	b.after(0)
	b.shows("folder", moveTyping)
	if b.asked > 0 {
		t.Fatal("the Worker was asked")
	}
	// Somebody starts again while Factory reads the folder.
	live.clock.Advance(liveTypingQuiet)
	snap := live.open("alice")
	b.before = func(projectsfolder.MoveRequest) {
		live.mustStep("alice", snap, 1, "second", `[4,[0,"?"]]`)
		b.before = nil
	}
	b.after(moveMinPause)
	b.shows("folder", moveTyping)
	// The page stays open and nobody types.
	live.clock.Advance(liveTypingQuiet)
	live.open("alice")
	b.after(moveMaxPause)
	b.shows("database", "")
	if text, err := os.ReadFile(filepath.Join(b.dir, welcomePath)); err != nil || string(text) != "abc!?" {
		t.Fatalf("moved without the last words: %q %v", text, err)
	}
	if live.handler.live.lookup("plan", welcomePath) != nil {
		t.Fatal("the page of the folder is still open")
	}
}

type unsavedPages struct{ notebookPages }

func (unsavedPages) Save(context.Context, string, string, string, string, string) (json.RawMessage, error) {
	return nil, errors.New("the disk is full")
}

// The words in an open page cannot be saved, so the notebook stays where they are.
func TestMoveKeepsUnsavedWords(t *testing.T) {
	b := newMoveBench(t)
	live := b.editing()
	live.mustStep("alice", live.open("alice"), 0, "first", `[3,[0,"!"]]`)
	live.handler.pages = unsavedPages{live.handler.pages}
	b.handler.pages = live.handler.pages
	live.clock.Advance(liveTypingQuiet)
	b.after(0)
	b.shows("folder", moveUnsaved)
	if b.store.home != "" || live.handler.live.lookup("plan", welcomePath) == nil {
		t.Fatal("the words are gone")
	}
}

// A folder that Factory cannot use does not say that it is a notebook. Only for a notebook the log says why it waits.
func TestMoveBlockedFolder(t *testing.T) {
	blocked := moveReport("worker-one", "boot-one")
	blocked.Projects[0] = FolderProject{Name: "plan", State: string(projectsfolder.StateSecretsTracked), Reason: "Stop tracking them."}
	b := newMoveBench(t)
	b.report(blocked)
	b.shows("folder", "Stop tracking them.")
	b.says(waits("Stop tracking them."))
	b.after(moveMinPause)
	b.shows("database", "")

	b = newMoveBench(t)
	b.refuse = true
	b.report(blocked)
	b.pass(moveMinPause)
	b.report(blocked)
	b.says()
	if b.asked != 1 {
		t.Fatal("asked", b.asked)
	}
	// Without an answer of the database it may still be an ordinary folder.
	b.store.failing = "lock"
	b.pass(moveMaxPause)
	b.report(blocked)
	if b.says(); b.store.failing != "" || b.asked != 1 {
		t.Fatal("not tried", b.asked)
	}
	code := moveReport("worker-one", "boot-one")
	code.Projects[0].Kind = ""
	b.pass(moveMaxPause)
	b.report(code)
	if b.asked != 1 || b.store.home != "" {
		t.Fatal("an ordinary project was moved")
	}
}

// In the database nobody could rename the notebook any more.
func TestMoveNameTaken(t *testing.T) {
	b := newMoveBench(t)
	b.handler.config.RepositoryAliases = map[string]struct{}{"plan": {}}
	b.after(0)
	b.shows("folder", moveTaken)
}

func TestMoveOneAtATime(t *testing.T) {
	b := newMoveBench(t)
	two := moveReport("worker-one", "boot-one")
	two.Projects = append(two.Projects, FolderProject{Name: "garden", State: "ready", Kind: projectsfolder.NotebookKind})
	b.handler.folders.sync(two)
	first, ok := b.handler.nextMove()
	b.pass(time.Second)
	second, more := b.handler.nextMove()
	if !ok || !more || first.Name == second.Name {
		t.Fatal(first, second)
	}
	if third, ok := b.handler.nextMove(); ok {
		t.Fatal("tried again at once", third)
	}
	b.handler.notebooks.move.Lock()
	b.pass(moveMaxPause)
	b.handler.moveFolders()
	b.handler.notebooks.move.Unlock()
	if b.asked > 0 {
		t.Fatal("two moves at once")
	}
}

// Another server on the same database moves a notebook. This one neither moves it too nor throws the copy away.
func TestMoveOtherServer(t *testing.T) {
	b := newMoveBench(t)
	b.store.other, b.store.home = true, "worker"
	b.after(0)
	b.handler.recoverTransfers()
	if b.store.home != "worker" || b.asked > 0 {
		t.Fatal("touched the copy of another server")
	}
	b.handler.notebooks.setTransfer("plan", transferStatus{State: "folder", Message: moveTyping})
	b.shows("copying", "")
	live := b.editing()
	live.open("alice")
	b.store.other, b.store.home = false, "database"
	b.after(moveMinPause)
	if live.handler.live.lookup("plan", welcomePath) != nil {
		t.Fatal("the page of the folder is still open")
	}
	b.shows("database", "")
	b.says()

	// That server died instead.
	b = newMoveBench(t)
	b.store.home = "worker"
	b.after(0)
	if b.store.home != "" {
		t.Fatal("the copy stays for ever")
	}
	b.after(moveMinPause)
	b.shows("database", "")
}

// The answer of the last step never came, and the database did not answer either.
func TestMoveUnknownEnd(t *testing.T) {
	b := newMoveBench(t)
	b.after(0)
	b.log.lines()
	b.handler.notebooks.setTransfer("plan", transferStatus{State: "unknown", Message: moveStopped})
	b.after(moveMaxPause)
	b.says(`"plan" is in the database`)
	b.shows("database", "")
}

func TestMoveNeedsPostgres(t *testing.T) {
	b := newMoveBench(t)
	b.handler.notes = nil
	b.after(0)
	b.after(moveMaxPause)
	b.shows("folder", "")
	b.says()
	if b.asked > 0 {
		t.Fatal("the Worker was asked")
	}
}

func TestMovedFolderLeftOut(t *testing.T) {
	shown := func(b *moveBench) string {
		b.t.Helper()
		var states []string
		for _, project := range b.handler.folderStatus().Projects {
			states = append(states, project.Name+" "+project.State)
		}
		return strings.Join(states, ",")
	}
	b := newMoveBench(t)
	if got := shown(b); got != "plan ready" {
		t.Fatal(got)
	}
	b.after(0)
	if got := shown(b); got != "" {
		t.Fatal("the old folder is still shown:", got)
	}
	blocked := moveReport("worker-one", "boot-one")
	blocked.Projects[0] = FolderProject{Name: "plan", State: string(projectsfolder.StateTooLarge)}
	b.report(blocked)
	if got := shown(b); got != "" {
		t.Fatal("the old folder is shown once it is blocked:", got)
	}
	code := moveReport("worker-one", "boot-one")
	code.Projects[0].Kind = ""
	b.report(code)
	if got := shown(b); got != "plan rename" {
		t.Fatal("another project with this name:", got)
	}
	b.report(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	b.report(moveReport("worker-two", "boot-two"))
	if got := shown(b); got != "plan rename" {
		t.Fatal("a notebook of another compute:", got)
	}
	// Nobody but an administrator learns why a notebook waits.
	w := httptest.NewRecorder()
	b.handler.ServeAsDashboardSubmitter(w, httptest.NewRequest("GET", transferPath, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
