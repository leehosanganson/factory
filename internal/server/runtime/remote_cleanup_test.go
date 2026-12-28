package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// cleanupTicketID is the ticket of runScriptAttempt.
const cleanupTicketID = "00000000-0000-4000-8000-000000000010"

// cleanupFixture is a Worker with its own state folder, and a Controller that says every ticket is finished.
type cleanupFixture struct {
	project, base, threads, dir, worktree string
	config                                restserver.RemoteWorkerConfig
	client                                *remoteWorkerClient
	sent                                  []string
	status                                int
	body                                  string // replaces the answer when set
	asked                                 int
	onAsk                                 func(int)
}

func newCleanupFixture(t *testing.T) *cleanupFixture {
	t.Helper()
	f := &cleanupFixture{project: resolvedTempDir(t), status: http.StatusOK, sent: []string{}}
	initE2ERepository(t, f.project)
	t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
	base, err := serverResultsBase()
	if err != nil {
		t.Fatal(err)
	}
	f.base = base
	f.threads = filepath.Join(base, aliasDirectory("widget"), "threads")
	f.dir = filepath.Join(f.threads, cleanupTicketID)
	f.worktree = filepath.Join(f.dir, "worktree")
	f.config = restserver.RemoteWorkerConfig{WorkspaceRetention: "0"}
	completed := time.Now().Add(-time.Hour)
	f.client = &remoteWorkerClient{workerID: "worker", baseURL: "http://controller.test", secret: "made-up-secret", client: &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/worker/cleanup" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		f.asked++
		if f.onAsk != nil {
			f.onAsk(f.asked)
		}
		w.WriteHeader(f.status)
		if f.status != http.StatusOK {
			return
		}
		if f.body != "" {
			_, _ = io.WriteString(w, f.body)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"thread_id": cleanupTicketID, "repository": "widget", "sent_commits": f.sent, "completed_at": completed})
	})}}}
	return f
}

// run is one run of the ticket. Runs count from 0.
func (f *cleanupFixture) run(t *testing.T, number int, script string, publisher restprovider.Publisher) *agentGitController {
	t.Helper()
	c := &agentGitController{delivery: true, secretCheck: true}
	if len(f.sent) > 0 {
		c.published = f.sent[len(f.sent)-1]
	}
	runScriptAttempt(t, c, number, scriptAgent{script: script}, []string{"true"}, f.project, f.base, publisher)
	return c
}

// send is a run whose work arrives, and the Controller knows it.
func (f *cleanupFixture) send(t *testing.T, number int, script string) {
	t.Helper()
	c := f.run(t, number, script, barePublisher{})
	if p := c.finished.Publication; p == nil || p.Outcome == nil {
		t.Fatalf("the work was not sent: %s", c.finishBody)
	}
	f.sent = append(f.sent, c.finished.Publication.Outcome.Commit)
}

func (f *cleanupFixture) sweep(t *testing.T, keep bool, reason string) {
	t.Helper()
	f.client.sweepTickets(t.Context(), f.config)
	_, err := os.Lstat(f.dir)
	if keep && err != nil {
		t.Fatalf("%s: the copy was removed: %v", reason, err)
	}
	if !keep && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s: the copy was kept: %v", reason, err)
	}
}

func TestCleanupMergedTicket(t *testing.T) {
	f := newCleanupFixture(t)
	bare := localPush(t, f.project)
	outside := resolvedTempDir(t)
	mustWrite(t, filepath.Join(outside, "mine"), "mine", 0o600)
	f.send(t, 0, "echo one > one; echo cache > .gitignore")
	f.send(t, 1, "echo two > two; mkdir -p cache/deep; echo x > cache/deep/x; ln -s '"+outside+"' cache/link; chmod 500 cache/deep")
	project := folderSnapshot(t, f.project)
	f.sweep(t, false, "merged")
	left, err := os.ReadDir(f.threads)
	if err != nil || len(left) != 1 || left[0].Name() != cleanupTicketID+".removed" {
		t.Fatalf("left behind: %v %v", left, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "mine")); err != nil {
		t.Fatalf("followed a link out of the copy: %v", err)
	}
	if folderSnapshot(t, f.project) != project {
		t.Fatal("changed the person's project")
	}
	for i, id := range []string{cleanupTicketID, "00000000-0000-4000-8000-000000000011"} {
		if got := folderTestGit(t, bare, "rev-parse", restprovider.JobBranch(id)); got != f.sent[i] {
			t.Fatalf("sent branch is %s, want %s", got, f.sent[i])
		}
	}
}

func TestCleanupCompletedTicketWithoutChanges(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "true", nil)
	f.config.WorkspaceRetention = ""
	f.sweep(t, true, "within the default waiting time")
	f.config.WorkspaceRetention = "2h"
	f.sweep(t, true, "within the waiting time")
	f.config.WorkspaceRetention = "30m"
	f.sweep(t, false, "after the waiting time")
}

func TestCleanupKeepsUnsentWork(t *testing.T) {
	commit := []string{"-c", "user.name=a", "-c", "user.email=a@example.invalid", "commit", "-qm", "work"}
	for name, leave := range map[string]func(t *testing.T, f *cleanupFixture){
		"files of a failed run": func(t *testing.T, f *cleanupFixture) { f.run(t, 1, "echo draft > draft; exit 1", barePublisher{}) },
		"a failed push": func(t *testing.T, f *cleanupFixture) {
			f.run(t, 1, "echo two > two", &remotePublisherFake{err: os.ErrPermission})
		},
		"a push without a clear answer": func(t *testing.T, f *cleanupFixture) {
			// It arrived, but the Controller does not know.
			f.run(t, 1, "echo two > two", barePublisher{})
		},
		"a possible secret": func(t *testing.T, f *cleanupFixture) {
			c := f.run(t, 1, "echo ghp_"+strings.Repeat("aB3dE6gH9", 4)+" > two", barePublisher{})
			if c.finished.Publication == nil || c.finished.Publication.Held == nil {
				t.Fatalf("not held: %s", c.finishBody)
			}
		},
		"a stopped push that waits": func(t *testing.T, f *cleanupFixture) {
			mustWrite(t, filepath.Join(f.dir, "held-"+strings.Repeat("a", 64)), "{}", 0o600)
		},
		"a commit": func(t *testing.T, f *cleanupFixture) {
			mustWrite(t, filepath.Join(f.worktree, "two"), "two", 0o600)
			testGit(t, f.worktree, "add", "-A")
			testGit(t, f.worktree, commit...)
		},
		"a commit on another branch": func(t *testing.T, f *cleanupFixture) {
			head := folderTestGit(t, f.worktree, "rev-parse", "HEAD")
			testGit(t, f.worktree, "switch", "-qc", "side")
			mustWrite(t, filepath.Join(f.worktree, "two"), "two", 0o600)
			testGit(t, f.worktree, "add", "-A")
			testGit(t, f.worktree, commit...)
			testGit(t, f.worktree, "switch", "-q", "--detach", head)
		},
		"a stash": func(t *testing.T, f *cleanupFixture) {
			mustWrite(t, filepath.Join(f.worktree, "one"), "changed", 0o600)
			testGit(t, f.worktree, "-c", "user.name=a", "-c", "user.email=a@example.invalid", "stash", "-q")
		},
		"a staged file": func(t *testing.T, f *cleanupFixture) {
			mustWrite(t, filepath.Join(f.worktree, "two"), "two", 0o600)
			testGit(t, f.worktree, "add", "two")
			if err := os.Remove(filepath.Join(f.worktree, "two")); err != nil {
				t.Fatal(err)
			}
		},
		"a change hidden from the index": func(t *testing.T, f *cleanupFixture) {
			testGit(t, f.worktree, "update-index", "--assume-unchanged", "one")
			mustWrite(t, filepath.Join(f.worktree, "one"), "changed", 0o600)
		},
		"a repository inside": func(t *testing.T, f *cleanupFixture) {
			testGit(t, f.worktree, "init", "-q", "inner")
			mustWrite(t, filepath.Join(f.worktree, "inner", "two"), "two", 0o600)
		},
		"a damaged copy": func(t *testing.T, f *cleanupFixture) {
			mustWrite(t, filepath.Join(f.dir, ".source-revision.json"), "{", 0o600)
		},
		"a copy whose Git folder is a link": func(t *testing.T, f *cleanupFixture) {
			moved := filepath.Join(resolvedTempDir(t), "git")
			if err := os.Rename(filepath.Join(f.worktree, ".git"), moved); err != nil {
				t.Fatal(err)
			}
			mustSymlink(t, moved, filepath.Join(f.worktree, ".git"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			localPush(t, f.project)
			f.send(t, 0, "echo one > one")
			leave(t, f)
			before := folderSnapshot(t, f.dir)
			f.sweep(t, true, name)
			if folderSnapshot(t, f.dir) != before {
				t.Fatal("changed a copy that stays")
			}
		})
	}
}

// Another Worker did the ticket's last work. The Controller's commits are not in this copy.
func TestCleanupTwoWorkers(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "echo draft > draft; exit 1", nil)
	f.sent = []string{strings.Repeat("a", 40)}
	f.sweep(t, true, "unsent work of the first Worker")
	if err := os.Remove(filepath.Join(f.worktree, "draft")); err != nil {
		t.Fatal(err)
	}
	f.sweep(t, false, "nothing of its own")
}

func TestCleanupKeepsWithoutAClearAnswer(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "true", nil)
	second := filepath.Join(f.threads, "00000000-0000-4000-8000-0000000000ff")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	// 204 is an unknown or unfinished ticket. 404 is a Controller from before this question.
	for status, asks := range map[int]int{204: 2, 404: 1, 401: 1, 429: 1, 500: 1, 503: 1} {
		f.status, f.asked = status, 0
		f.sweep(t, true, http.StatusText(status))
		if f.asked != asks {
			t.Fatalf("%d: asked %d times, want %d", status, f.asked, asks)
		}
	}
	f.status = http.StatusOK
	for _, body := range []string{
		`{}`, `[]`, `not JSON`,
		`{"thread_id":"` + cleanupTicketID + `","repository":"widget","sent_commits":[]}`,
		`{"thread_id":"` + cleanupTicketID + `","repository":"widget","completed_at":"2020-01-01T00:00:00Z"}`,
		`{"thread_id":"` + cleanupTicketID + `","repository":"other","sent_commits":[],"completed_at":"2020-01-01T00:00:00Z"}`,
		`{"thread_id":"../x","repository":"widget","sent_commits":[],"completed_at":"2020-01-01T00:00:00Z"}`,
		`{"thread_id":"` + cleanupTicketID + `","repository":"widget","sent_commits":[],"completed_at":"2020-01-01T00:00:00Z","new":1}`,
	} {
		f.body = body
		f.sweep(t, true, body)
	}
	f.client.client = &http.Client{Transport: failingTransport{}}
	f.sweep(t, true, "no connection")
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline")
}

func TestCleanupKeepsReopenedOrRunningTicket(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "true", nil)
	f.onAsk = func(n int) {
		if n == 2 {
			f.status = http.StatusNoContent
		}
	}
	f.sweep(t, true, "reopened between the two questions")
	if f.asked != 2 {
		t.Fatalf("asked %d times", f.asked)
	}
	f.onAsk, f.status = nil, http.StatusOK
	lock := ticketLock(cleanupTicketID)
	lock.RLock()
	f.sweep(t, true, "running")
	lock.RUnlock()
	other := ticketLock("00000000-0000-4000-8000-0000000000ff")
	other.RLock()
	defer other.RUnlock()
	f.sweep(t, false, "another ticket runs")
}

func TestReopenedTicketKeepsItsCopyUntilRemoval(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "echo kept > notes; exit 1", nil)
	f.status = http.StatusNoContent
	f.sweep(t, true, "open again")
	if c := f.run(t, 1, "test -f notes", nil); c.finished.Status != "succeeded" {
		t.Fatalf("the next run lost the copy: %s", c.finishBody)
	}
}

// A run that starts during the removal waits for it. It then starts from the project of today, and its work is checked
// and sent, although the commit sent earlier is not in the new copy.
func TestRunDuringRemovalStartsFresh(t *testing.T) {
	f := newCleanupFixture(t)
	bare := localPush(t, f.project)
	f.send(t, 0, "echo one > one")
	mustWrite(t, filepath.Join(f.project, "today"), "today", 0o600)
	folderTestGit(t, f.project, "add", "today")
	folderTestGit(t, f.project, "commit", "-qm", "today")
	testGit(t, f.project, "push", "-q", bare, "HEAD:refs/heads/main")
	done := make(chan *agentGitController, 1)
	f.onAsk = func(n int) {
		if n != 2 {
			return
		}
		go func() { done <- f.run(t, 1, "test -f today && ! test -f one && echo two > two", barePublisher{}) }()
		select {
		case c := <-done:
			t.Error("a run did not wait for the removal")
			done <- c
		case <-time.After(300 * time.Millisecond):
		}
	}
	f.client.sweepTickets(t.Context(), f.config)
	c := <-done
	if p := c.finished.Publication; p == nil || p.Outcome == nil {
		t.Fatalf("the reopened ticket did not send its work: %s", c.finishBody)
	}
	id := "00000000-0000-4000-8000-000000000011"
	if files := folderTestGit(t, bare, "ls-tree", "--name-only", restprovider.JobBranch(id)); !strings.Contains(files, "today") || !strings.Contains(files, "two") {
		t.Fatalf("sent files: %s", files)
	}
	if _, err := os.Lstat(filepath.Join(f.threads, cleanupTicketID+".removed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the mark stayed: %v", err)
	}
	// The next run continues from the new copy.
	f.sent = []string{c.finished.Publication.Outcome.Commit}
	f.send(t, 2, "test -f two && echo three > three")
}

// A copy that is missing for another reason may have held work, so the run fails as before.
func TestMissingCopyWithoutRemovalStillFails(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "true", nil)
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	if c := f.run(t, 1, "true", nil); c.finished.Status != "failed" {
		t.Fatalf("started without the ticket's files: %s", c.finishBody)
	}
}

func TestCleanupAfterBeingOffline(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "true", nil)
	// An earlier removal was interrupted.
	half := filepath.Join(f.threads, ".removing-00000000-0000-4000-8000-0000000000ff")
	if err := os.MkdirAll(filepath.Join(half, "worktree"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	done := make(chan struct{})
	go func() { defer close(done); f.client.cleanTickets(ctx, f.config) }()
	for ctx.Err() == nil {
		if _, err := os.Lstat(f.dir); errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Error("the copy stayed after the Worker came back")
	}
	stop()
	<-done
	if _, err := os.Lstat(half); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the interrupted removal was not finished: %v", err)
	}
}

func TestCleanupFollowsNoLinks(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "true", nil)
	moved := filepath.Join(resolvedTempDir(t), "copy")
	if err := os.Rename(f.dir, moved); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, moved, f.dir)
	mustSymlink(t, moved, filepath.Join(f.threads, ".removing-00000000-0000-4000-8000-0000000000ff"))
	before := folderSnapshot(t, moved)
	f.sweep(t, true, "a link in place of the copy")
	if folderSnapshot(t, moved) != before {
		t.Fatal("followed a link")
	}
	// The same for the folder that holds the copies.
	if err := os.Remove(f.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, f.dir); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(resolvedTempDir(t), "threads")
	if err := os.Rename(f.threads, elsewhere); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, elsewhere, f.threads)
	f.sweep(t, true, "a link in place of the folder")
}

// A result in the projects folder is safe once the person's own project has it, and only while it does.
func TestCleanupFolderProject(t *testing.T) {
	f := newCleanupFixture(t)
	root, project := folderTestRoot(t)
	f.project, f.config.ProjectsFolder = project, root
	f.body = `{"thread_id":"` + cleanupTicketID + `","repository":"site","sent_commits":[],"completed_at":"2020-01-01T00:00:00Z"}`
	f.run(t, 0, "true", nil)
	site := filepath.Join(f.base, aliasDirectory("site"), "threads")
	if err := os.Rename(filepath.Dir(f.threads), filepath.Dir(site)); err != nil {
		t.Fatal(err)
	}
	f.threads, f.dir, f.worktree = site, filepath.Join(site, cleanupTicketID), filepath.Join(site, cleanupTicketID, "worktree")
	mustWrite(t, filepath.Join(f.worktree, "result"), "result", 0o600)
	testGit(t, f.worktree, "add", "-A")
	testGit(t, f.worktree, "-c", "user.name=a", "-c", "user.email=a@example.invalid", "commit", "-qm", "result")
	commit := folderTestGit(t, f.worktree, "rev-parse", "HEAD")
	f.sweep(t, true, "not in the project")
	folder, err := openProjectsFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.Publish(t.Context(), "site", f.worktree, commit, cleanupTicketID[:8]); err != nil {
		t.Fatal(err)
	}
	branch := folderTestGit(t, project, "for-each-ref", "--format=%(refname:short)", "--points-at", commit, "refs/heads")
	folderTestGit(t, project, "branch", "-D", branch)
	f.sweep(t, true, "the person deleted the branch")
	folderTestGit(t, project, "branch", branch, commit)
	mustWrite(t, filepath.Join(project, "mine"), "mine", 0o600)
	before := folderSnapshot(t, project)
	f.sweep(t, false, "in the project")
	if folderSnapshot(t, project) != before {
		t.Fatal("changed the person's project")
	}
}

// A follow-up of a notebook ticket has a copy named by its job. The ticket's lock still counts.
func TestCleanupCopyNamedByJob(t *testing.T) {
	f := newCleanupFixture(t)
	f.run(t, 0, "true", nil)
	const ticket = "00000000-0000-4000-8000-0000000000ee"
	f.body = `{"thread_id":"` + ticket + `","repository":"widget","sent_commits":[],"completed_at":"2020-01-01T00:00:00Z"}`
	lock := ticketLock(ticket)
	lock.RLock()
	f.sweep(t, true, "the ticket runs")
	lock.RUnlock()
	f.sweep(t, false, "the ticket is finished")
}

// Sending work again uses the copy, so it waits for the lock like a run does.
func TestDeliveryWaitsForRemoval(t *testing.T) {
	f := newCleanupFixture(t)
	task := `{"task":{"job_id":"` + cleanupTicketID + `","version":1,"owner_token":"` + strings.Repeat("a", 64) + `","check":true,"commit":"` + strings.Repeat("a", 40) + `","text":{},"policy":{}},"alias":"widget","thread_id":"` + cleanupTicketID + `","token":""}`
	answered := make(chan struct{}, 1)
	f.client.publisher = &lookupPublisher{}
	calls := 0
	f.client.client = &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			_, _ = io.WriteString(w, task)
			return
		}
		answered <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	})}}
	lock := ticketLock(cleanupTicketID)
	lock.Lock()
	done := make(chan struct{})
	go func() { defer close(done); f.client.takeDelivery(t.Context(), f.config) }()
	select {
	case <-answered:
		t.Error("the delivery did not wait")
	case <-time.After(300 * time.Millisecond):
	}
	lock.Unlock()
	<-done
	if len(answered) == 0 && !t.Failed() {
		t.Fatal("the delivery did not run after the removal")
	}
}
