package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const folderTestJobID = "00000000-0000-4000-8000-000000000003"

// folderTestGit runs git in dir with a fixed identity and returns its trimmed output.
func folderTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@localhost"}, args...)
	output, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// folderTestRoot returns a projects folder with one versioned, ready project named site.
func folderTestRoot(t *testing.T) (string, string) {
	t.Helper()
	root := resolvedTempDir(t)
	folder, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.NewEmpty(context.Background(), "site"); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(root, "site")
}

// folderTestJobClone makes a job's working copy of project with one new file committed.
func folderTestJobClone(t *testing.T, project, file string) (string, string) {
	t.Helper()
	job := filepath.Join(t.TempDir(), "job")
	if output, err := exec.Command("git", "clone", "-q", project, job).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(job, file), []byte("result\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	folderTestGit(t, job, "add", "--all")
	folderTestGit(t, job, "commit", "-q", "-m", "Result")
	return job, folderTestGit(t, job, "rev-parse", "HEAD")
}

// folderTestController answers every Worker call with the finish-style JSON and
// records the job's finish and any folder sync.
type folderTestController struct {
	mu       sync.Mutex
	paths    []string
	finished remoteWorkerFinish
}

func (c *folderTestController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paths = append(c.paths, r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	if filepath.Base(r.URL.Path) == "finish" {
		_ = json.NewDecoder(r.Body).Decode(&c.finished)
	}
	_, _ = w.Write([]byte(`{"status":"finished"}`))
}

func TestFolderJobStoresResultAsBranchWithoutZip(t *testing.T) {
	root, project := folderTestRoot(t)
	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: "site"}, Job: remoteWorkerJob{ID: folderTestJobID}, Attempt: remoteWorkerAttempt{JobID: folderTestJobID, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository = "site"
	claim.Job.Request.Task = "add a result file"
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config := restserver.RemoteWorkerConfig{ProjectsFolder: root, CommitName: folderCommitName, CommitEmail: folderCommitEmail, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}

	prepared, err := prepareFolderProject(context.Background(), root, "site")
	if err != nil {
		t.Fatal(err)
	}
	if prepared != project {
		t.Fatalf("prepared %q, want %q", prepared, project)
	}
	ctx := context.Background()
	err = runRemoteHarnessAttempt(ctx, ctx, func() {}, heartbeat, config, client, claim, remoteFileRunner{}, prepared, resolvedTempDir(t), nil, "")
	if err != nil {
		t.Fatalf("folder attempt: %v", err)
	}
	if controller.finished.Status != restjobs.StatusSucceeded || controller.finished.Publication != nil {
		t.Fatalf("finish = %+v, want succeeded with no publication", controller.finished)
	}
	for _, path := range controller.paths {
		if strings.Contains(path, "download") {
			t.Fatalf("folder job uploaded a zip: %v", controller.paths)
		}
	}
	short := folderTestJobID[:8]
	if got := folderTestGit(t, project, "rev-parse", "--verify", "refs/heads/factory/"+short); got == "" {
		t.Fatal("result branch missing from the project")
	}
	if subject := folderTestGit(t, project, "log", "-1", "--format=%an <%ae>", "factory/"+short); subject != "Factory <factory@localhost>" {
		t.Fatalf("result author = %q, want Factory", subject)
	}
	if pending := client.takeFolderPublished(); len(pending) != 1 || pending[0].Project != "site" || pending[0].JobID != folderTestJobID {
		t.Fatalf("published queue = %+v", pending)
	}
	if _, err := os.Stat(filepath.Join(project, "verified-result")); err == nil {
		t.Fatal("result was applied to the checkout before Apply")
	}
}

func TestFolderActionsSetUpApplyAndUndo(t *testing.T) {
	ctx := context.Background()
	root := resolvedTempDir(t)
	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain, "notes.txt"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if message, err := runFolderAction(ctx, root, folderActionDelivery{ID: "a", Kind: "setup", Name: "plain"}); err != nil || message == "" {
		t.Fatalf("setup: %q %v", message, err)
	}
	if _, err := os.Stat(filepath.Join(plain, ".git")); err != nil {
		t.Fatal("setup did not create version control")
	}

	_, project := folderTestRoot(t)
	projectRoot := filepath.Dir(project)
	job, commit := folderTestJobClone(t, project, "result.txt")
	if err := publishFolderResult(ctx, projectRoot, "site", job, commit, folderTestJobID); err != nil {
		t.Fatalf("publish: %v", err)
	}
	short := folderTestJobID[:8]
	if _, err := runFolderAction(ctx, projectRoot, folderActionDelivery{ID: "b", Kind: "apply", Name: "site", ShortID: short}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "result.txt")); err != nil {
		t.Fatal("apply did not bring the result into the checkout")
	}
	if _, err := runFolderAction(ctx, projectRoot, folderActionDelivery{ID: "c", Kind: "apply", Name: "site", ShortID: short}); err == nil {
		t.Fatal("second apply was not refused")
	}
	if _, err := runFolderAction(ctx, projectRoot, folderActionDelivery{ID: "d", Kind: "undo", Name: "site", ShortID: short}); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("undo did not remove the result")
	}
}

func TestFolderSyncLoopReportsStateAndRunsSetUp(t *testing.T) {
	root := resolvedTempDir(t)
	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain, "notes.txt"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const actionID = "0123456789abcdef0123456789abcdef"
	var mu sync.Mutex
	var bodies []string
	var sent bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, string(body))
		w.Header().Set("Content-Type", "application/json")
		if !sent {
			sent = true
			_, _ = w.Write([]byte(`{"refresh":false,"actions":[{"id":"` + actionID + `","kind":"setup","name":"plain"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"refresh":false,"actions":[]}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "sync-worker", bootID: "sync-boot"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		runFolderSync(ctx, restserver.RemoteWorkerConfig{ProjectsFolder: root}, client)
		close(done)
	}()

	deadline := time.Now().Add(20 * time.Second)
	for {
		mu.Lock()
		reported := len(bodies) >= 2 && strings.Contains(bodies[len(bodies)-1], `"ok":true`)
		mu.Unlock()
		if reported || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) < 2 {
		t.Fatalf("sync posted %d times, want at least 2", len(bodies))
	}
	if !strings.Contains(bodies[0], `"name":"plain"`) || !strings.Contains(bodies[0], `"state":"needs_version_control"`) {
		t.Fatalf("first report does not list the unversioned folder: %s", bodies[0])
	}
	if !strings.Contains(bodies[len(bodies)-1], `"id":"`+actionID+`"`) || !strings.Contains(bodies[len(bodies)-1], `"ok":true`) {
		t.Fatalf("action result not reported: %s", bodies[len(bodies)-1])
	}
	if _, err := os.Stat(filepath.Join(plain, ".git")); err != nil {
		t.Fatal("set up action did not version the folder")
	}
}

func TestFolderClaimRefusedWhenProjectIsNotReady(t *testing.T) {
	root, project := folderTestRoot(t)
	if err := os.WriteFile(filepath.Join(project, ".env"), []byte("TOKEN=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	folderTestGit(t, project, "add", "-f", ".env")
	folderTestGit(t, project, "commit", "-q", "-m", "Oops")
	if _, err := prepareFolderProject(context.Background(), root, "site"); err == nil {
		t.Fatal("a project that tracks a secret was prepared for a job")
	}

	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareFolderProject(context.Background(), root, "plain"); err == nil {
		t.Fatal("an unversioned project was prepared for a job")
	}
}

func TestFolderClaimNeedsTheCapability(t *testing.T) {
	const secret = "folder-worker-secret-0123456789abcdef"
	claimJSON := `"folder_project":{"alias":"site"}`
	claim, err := gitLinkClaimClient(t, &gitLinkFakeController{secret: secret, project: claimJSON}, false).claim(context.Background(), "folder-claim-1")
	if err == nil {
		t.Fatalf("folder claim accepted without folder_projects: %+v", claim)
	}
	client := gitLinkClaimClient(t, &gitLinkFakeController{secret: secret, project: claimJSON}, false)
	client.folderProjects = true
	claim, err = client.claim(context.Background(), "folder-claim-2")
	if err != nil || claim == nil || claim.FolderProject == nil || claim.FolderProject.Alias != "site" {
		t.Fatalf("folder claim with the capability: %+v %v", claim, err)
	}
}

// folderEditRunner edits the ticket's workspace; a nil edit only answers.
type folderEditRunner struct{ edit func(dir string) error }

func (r folderEditRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	if r.edit == nil {
		return harness.Reply{Text: "answer"}, nil
	}
	return harness.Reply{Text: "changed"}, r.edit(task.WorkDir)
}

// A follow-up works on top of the ticket's earlier change, so its saved branch holds both and its
// list of changes names both: what a person reviews is what Approve applies.
func TestFolderFollowUpListsEveryChangeItsBranchApplies(t *testing.T) {
	ctx := context.Background()
	root, project := folderTestRoot(t)
	results := resolvedTempDir(t)
	const threadID = "00000000-0000-4000-8000-0000000000bb"
	ids := []string{"10000000-0000-4000-8000-000000000001", "20000000-0000-4000-8000-000000000002", "30000000-0000-4000-8000-000000000003", "40000000-0000-4000-8000-000000000004"}
	write := func(name, text string) func(string) error {
		return func(dir string) error { return os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600) }
	}
	run := func(position int, edit func(string) error) string {
		t.Helper()
		id := ids[position-1]
		controller := &folderTestController{}
		server := httptest.NewServer(controller)
		defer server.Close()
		client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
		claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: "site"}, Job: remoteWorkerJob{ID: id, ThreadID: threadID, ThreadPosition: position}, Attempt: remoteWorkerAttempt{JobID: id, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
		claim.Job.Request.Repository, claim.Job.Request.Task = "site", "change the site"
		heartbeat := make(chan remoteHeartbeatResult, 1)
		heartbeat <- remoteHeartbeatResult{}
		config := restserver.RemoteWorkerConfig{ProjectsFolder: root, CommitName: folderCommitName, CommitEmail: folderCommitEmail, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
		if err := runRemoteHarnessAttempt(ctx, ctx, func() {}, heartbeat, config, client, claim, folderEditRunner{edit}, project, results, nil, ""); err != nil {
			t.Fatalf("run %d: %v", position, err)
		}
		if controller.finished.Status != restjobs.StatusSucceeded {
			t.Fatalf("run %d finished %+v", position, controller.finished)
		}
		var listed []string
		for _, change := range controller.finished.Evidence.Changes {
			listed = append(listed, change.Path)
		}
		return strings.Join(listed, " ")
	}
	branchDiff := func(position int) string {
		t.Helper()
		return strings.Join(strings.Fields(folderTestGit(t, project, "diff", "--name-only", "HEAD...factory/"+ids[position-1][:8])), " ")
	}
	if got := run(1, write("one.txt", "1\n")); got != "one.txt" {
		t.Fatalf("first change lists %q", got)
	}
	if got := run(2, nil); got != "" {
		t.Fatalf("an answer lists %q", got)
	}
	if got := run(3, write("two.txt", "2\n")); got != "one.txt two.txt" || got != branchDiff(3) {
		t.Fatalf("second change lists %q, its branch applies %q", got, branchDiff(3))
	}
	// Taking everything back is still a newer change, never an answer that leaves the earlier one waiting.
	if got := run(4, func(dir string) error {
		return errors.Join(os.Remove(filepath.Join(dir, "one.txt")), os.Remove(filepath.Join(dir, "two.txt")))
	}); got != "one.txt two.txt" || branchDiff(4) != "" {
		t.Fatalf("taking the changes back lists %q, its branch applies %q", got, branchDiff(4))
	}
}
