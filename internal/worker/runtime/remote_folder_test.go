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
	folder, err := openProjectsFolder(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.Publish(ctx, "site", job, commit, folderTestJobID[:8]); err != nil {
		t.Fatalf("publish: %v", err)
	}
	short := folderTestJobID[:8]
	open := folderTestGit(t, project, "branch", "--show-current")
	if _, err := runFolderAction(ctx, projectRoot, folderActionDelivery{ID: "b", Kind: "apply", Name: "site", ShortID: short, ConfirmedBranch: open}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "result.txt")); err != nil {
		t.Fatal("apply did not bring the result into the checkout")
	}
	applied := folderTestGit(t, project, "rev-parse", "HEAD")
	if message, err := runFolderAction(ctx, projectRoot, folderActionDelivery{ID: "c", Kind: "apply", Name: "site", ShortID: short, ConfirmedBranch: open}); err != nil || message != "These changes are already in site." {
		t.Fatalf("second apply: %q %v", message, err)
	}
	if folderTestGit(t, project, "rev-parse", "HEAD") != applied {
		t.Fatal("second apply changed the project")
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

// The person who approves a change reads this error, so it must not name the Worker's folder.
func TestFolderActionWithoutTheFolderSaysWhoToAsk(t *testing.T) {
	_, err := runFolderAction(context.Background(), filepath.Join(t.TempDir(), "missing"), folderActionDelivery{Kind: "apply", Name: "site", ShortID: "11111111"})
	if want := "Factory cannot reach this project now. Ask an admin to check that Factory's helper is running."; err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestFolderStartAgainAfterStopBeforeFinish(t *testing.T) {
	root, project := folderTestRoot(t)
	results := resolvedTempDir(t)
	controller := &folderTestController{}
	client := &remoteWorkerClient{baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{controller}}, folderProjects: true}
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: "site"}, Job: remoteWorkerJob{ID: folderTestJobID, ThreadID: notebookTestThreadID, ThreadPosition: 1}, Attempt: remoteWorkerAttempt{JobID: folderTestJobID}}
	claim.Job.Request.Repository, claim.Job.Request.Task = "site", "save draft"
	config := restserver.RemoteWorkerConfig{ProjectsFolder: root, CommitName: folderCommitName, CommitEmail: folderCommitEmail, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	// Stop the Worker when it stops the heartbeat, just before sending finish.
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	if err := runRemoteHarnessAttempt(ctx, ctx, stop, heartbeat, config, client, claim, folderEditRunner{writeEdit("draft", "kept")}, project, results, nil, ""); err != nil || controller.finished.Status != "" {
		t.Fatalf("stop: %v %s", err, controller.finished.Status)
	}
	first := folderTestGit(t, project, "rev-parse", "factory/"+folderTestJobID[:8])
	const next = "0000000b-0000-4000-8000-000000000013"
	second := runFolderTestJob(t, root, "site", next, notebookTestThreadID, 2, restserver.RemoteWorkerConfig{}, "", folderEditRunner{}, results)
	if second.Status != restjobs.StatusSucceeded || changedPaths(second.Evidence.Changes) != "draft" || folderTestGit(t, project, "rev-parse", "factory/"+next[:8]) != first {
		t.Fatalf("retry: %s %v", second.Status, second.Evidence.Changes)
	}
	action := folderActionDelivery{Kind: "apply", Name: "site", ShortID: next[:8]}
	if _, err := runFolderAction(t.Context(), root, action); err != nil {
		t.Fatal(err)
	}
	head := folderTestGit(t, project, "rev-parse", "HEAD")
	if folderTestGit(t, project, "show", "HEAD:draft") != "kept" {
		t.Fatal("missing draft")
	}
	action.ShortID = folderTestJobID[:8]
	if _, err := runFolderAction(t.Context(), root, action); err != nil || folderTestGit(t, project, "rev-parse", "HEAD") != head {
		t.Fatalf("duplicate approval: %v", err)
	}
}

func TestFolderStartAgainPublishesKeptCommitOnOriginalBranch(t *testing.T) {
	for _, blocked := range []string{"refs/factory/from", "refs/heads/factory"} {
		root, project := folderTestRoot(t)
		results := resolvedTempDir(t)
		start := folderTestGit(t, project, "branch", "--show-current")
		lock := filepath.Join(project, ".git", blocked, folderTestJobID[:8]+".lock")
		if err := os.MkdirAll(filepath.Dir(lock), 0700); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, lock, "busy", 0600)
		first := runFolderTestJob(t, root, "site", folderTestJobID, notebookTestThreadID, 1, restserver.RemoteWorkerConfig{}, "", folderEditRunner{writeEdit("draft", "kept")}, results)
		if first.Status != restjobs.StatusFailed || first.Evidence.Failure != restjobs.FailureSave || folderTestGit(t, project, "branch", "--list", "factory/"+folderTestJobID[:8]) != "" {
			t.Errorf("%s: %v %v", blocked, first.Status, first.Evidence.Failure)
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		folderTestGit(t, project, "switch", "-qc", "other")
		const next = "0000000b-0000-4000-8000-000000000013"
		second := runFolderTestJob(t, root, "site", next, notebookTestThreadID, 2, restserver.RemoteWorkerConfig{}, "", folderEditRunner{}, results)
		if second.Status != restjobs.StatusSucceeded || changedPaths(second.Evidence.Changes) != "draft" {
			t.Errorf("retry: %s %v", second.Status, second.Evidence.Changes)
			continue
		}
		if got := folderTestGit(t, project, "show", "factory/"+next[:8]+":draft"); got != "kept" {
			t.Fatal(got)
		}
		_, err := runFolderAction(t.Context(), root, folderActionDelivery{Kind: "apply", Name: "site", ShortID: next[:8]})
		var mismatch *projectsfolder.BranchMismatch
		if !errors.As(err, &mismatch) || mismatch.Expected != start {
			t.Fatalf("follow-up forgot start: %v", err)
		}
	}
}

func TestFolderApplyOnAnotherBranchNeedsConfirmation(t *testing.T) {
	ctx := context.Background()
	_, project := folderTestRoot(t)
	projectRoot := filepath.Dir(project)
	start := folderTestGit(t, project, "symbolic-ref", "--short", "HEAD")
	folder, err := openProjectsFolder(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	before, err := folder.ProjectHead(ctx, "site")
	if err != nil {
		t.Fatal(err)
	}
	origin, err := folder.WorkspaceStart(ctx, "site", folderTestJobID, folderTestGit(t, project, "rev-parse", "HEAD"), before)
	if err != nil {
		t.Fatal(err)
	}
	job, commit := folderTestJobClone(t, project, "result.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, folderTestJobID[:8], origin); err != nil {
		t.Fatal(err)
	}
	folderTestGit(t, project, "checkout", "-q", "-b", "other")
	apply := folderActionDelivery{ID: "a", Kind: "apply", Name: "site", ShortID: folderTestJobID[:8]}
	_, err = runFolderAction(ctx, projectRoot, apply)
	var mismatch *projectsfolder.BranchMismatch
	if !errors.As(err, &mismatch) || mismatch.Open != "other" || mismatch.Expected != start {
		t.Fatalf("apply on another branch: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(project, "result.txt")); !os.IsNotExist(statErr) {
		t.Fatal("a refused apply changed the project")
	}
	apply.ConfirmedBranch = "other"
	if _, err := runFolderAction(ctx, projectRoot, apply); err != nil {
		t.Fatalf("apply anyway: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(project, "result.txt")); statErr != nil {
		t.Fatal("apply anyway did not bring the result")
	}
}

func TestFolderSyncFallbackKeepsRefusal(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req folderSyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Results[0].OK || !strings.Contains(req.Results[0].Message, "other") {
			t.Error("missing refusal")
		}
		if calls == 1 {
			if !req.BranchChecks || req.Results[0].Mismatch == nil {
				t.Error("missing branch fields")
			}
			w.WriteHeader(400)
			return
		}
		if req.BranchChecks || req.Results[0].Mismatch != nil {
			t.Error("old controller cannot read branch fields")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test"}
	mismatch := &projectsfolder.BranchMismatch{Open: "other", Expected: "main"}
	if _, err := c.folderSync(t.Context(), folderSyncRequest{Results: []folderResult{{Message: mismatch.Error(), Mismatch: mismatch}}}); err != nil {
		t.Fatal(err)
	}
}

func TestCodeFolderCommitTime(t *testing.T) {
	root, dir := folderTestRoot(t)
	want, err := time.Parse(time.RFC3339, folderTestGit(t, dir, "show", "-s", "--format=%cI", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "unversioned"), 0700); err != nil {
		t.Fatal(err)
	}
	reports, _ := scanProjectsFolder(t.Context(), root)
	body, err := json.Marshal(reports)
	if err != nil || len(reports) != 2 || reports[0].Name != "site" || !reports[0].UpdatedAt.Equal(want) || strings.Count(string(body), `"updated_at"`) != 1 {
		t.Fatalf("reports = %s, want only site dated %s: %v", body, want, err)
	}
}

func TestOlderControllerStillGetsBranchChecksWithoutCodeTimes(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var request folderSyncRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.BranchChecks || len(request.Projects) != 1 {
			t.Errorf("bad sync: %+v, %v", request, err)
			w.WriteHeader(500)
			return
		}
		if calls == 3 && !request.Projects[0].UpdatedAt.IsZero() {
			t.Error("retried commit times during the pause")
		}
		if calls == 4 && request.Projects[0].UpdatedAt.IsZero() {
			t.Error("updated Controller did not receive a commit time")
		}
		if calls == 1 && !request.Projects[0].UpdatedAt.IsZero() {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test"}
	request := folderSyncRequest{Projects: []folderReport{{Name: "site", UpdatedAt: time.Now()}}}
	for range 2 {
		if _, err := client.folderSync(t.Context(), request); err != nil {
			t.Fatal(err)
		}
	}
	client.codeTimesRejected.Store(time.Now().Add(-createdAgentsPause).Unix())
	if _, err := client.folderSync(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if calls != 4 || request.Projects[0].UpdatedAt.IsZero() {
		t.Fatalf("expected one retry and unchanged source report, got %d calls and %+v", calls, request)
	}
}
