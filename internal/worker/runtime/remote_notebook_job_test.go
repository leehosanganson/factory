package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	notebookTestJobID    = "0000000a-0000-4000-8000-000000000011"
	notebookTestThreadID = "00000000-0000-4000-8000-000000000012"
)

// notebookPromptRunner records each prompt and writes a page the checks can see.
type notebookPromptRunner struct {
	prompts []string
}

func (r *notebookPromptRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	r.prompts = append(r.prompts, task.Prompt)
	if err := os.WriteFile(filepath.Join(task.WorkDir, "index.html"), []byte("<p>ok</p>\n"), 0o600); err != nil {
		return harness.Reply{}, err
	}
	return harness.Reply{Text: "done"}, nil
}

// folderNotebookForTest makes a notebook kept in the projects folder, as an older Factory made them, and returns its
// name.
func folderNotebookForTest(t *testing.T, root, title string) string {
	t.Helper()
	folder, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	alias := strings.ReplaceAll(strings.ToLower(title), " ", "-")
	if err := folder.NewEmpty(t.Context(), alias); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(map[string]any{"kind": projectsfolder.NotebookKind, "title": title, "template": "blank", "version": 1})
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, alias, ".factory", "notebook.json"), string(meta), 0o644)
	newNotesFolder(t, root, title)
	return alias
}

// notebookTestFolder returns a projects folder holding one old folder notebook and one
// ready plain versioned project.
func notebookTestFolder(t *testing.T) (string, string, string) {
	t.Helper()
	root := resolvedTempDir(t)
	folder, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	notebook := folderNotebookForTest(t, root, "Renovation plan")
	if err := folder.NewEmpty(context.Background(), "site"); err != nil {
		t.Fatal(err)
	}
	return root, notebook, "site"
}

// runFolderTestJob runs one job against alias in root and returns what the
// Controller received as the job's finish.
func runFolderTestJob(t *testing.T, root, alias, jobID, threadID string, threadPosition int, config restserver.RemoteWorkerConfig, preset string, runner harness.Runner, results string) remoteWorkerFinish {
	t.Helper()
	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: alias}, ChecksPreset: preset, Job: remoteWorkerJob{ID: jobID}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository = alias
	claim.Job.Request.Task = "Draft the kitchen section"
	if threadID != "" {
		claim.Job.ThreadID = threadID
		claim.Job.ThreadPosition = threadPosition
	}
	return runFolderTestClaim(t, root, client, controller, claim, config, runner, results)
}

// runFolderTestClaim runs a prepared folder claim and returns what the Controller received as its finish.
func runFolderTestClaim(t *testing.T, root string, client *remoteWorkerClient, controller *folderTestController, claim remoteWorkerClaim, config restserver.RemoteWorkerConfig, runner harness.Runner, results string) remoteWorkerFinish {
	t.Helper()
	prepared, err := prepareFolderProject(context.Background(), root, claim.FolderProject.Alias)
	if err != nil {
		t.Fatal(err)
	}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config.ProjectsFolder = root
	config.CommitName, config.CommitEmail = folderCommitName, folderCommitEmail
	config.Limits = restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}
	ctx := context.Background()
	if err := runRemoteHarnessAttempt(ctx, ctx, func() {}, heartbeat, config, client, claim, runner, prepared, results, nil, ""); err != nil {
		t.Fatalf("folder attempt: %v", err)
	}
	return controller.finished
}

func TestNotebookPageRuleMatchesSlice(t *testing.T) {
	short := notebookTestJobID[:8]
	if !projectsfolder.ValidPagePath("pages/" + short + "-" + strings.Repeat("a", 60) + ".md") {
		t.Fatal("the longest allowed short name is refused by the page rule")
	}
	if !projectsfolder.ValidPagePath("pages/" + short + "-kitchen-costs.md") {
		t.Fatal("a normal preamble page name is refused by the page rule")
	}
}

// Only an older Controller hands out a notebook kept in the projects folder, or a combine. The Worker ends it at the start,
// and nothing in the projects folder changes.
func TestAFolderNotebookIsNeverRun(t *testing.T) {
	for name, combine := range map[string]bool{"notebook": false, "combine": true} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
			root, alias, site := notebookTestFolder(t)
			if combine {
				alias = site
			}
			before, refs := folderSnapshot(t, root), gitOutput(t, filepath.Join(root, alias), "show-ref")
			var controller agentGitController
			client := folderTestClient(&controller)
			claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: alias}, Job: remoteWorkerJob{ID: notebookTestJobID}, Attempt: remoteWorkerAttempt{JobID: notebookTestJobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: client.workerID, BootID: client.bootID}}
			if combine {
				claim.NotebookCombine = json.RawMessage(`{"source":"` + notebookTestJobID + `","request":"Draft"}`)
			}
			claim.Job.Request.Repository, claim.Job.Request.Task = alias, "Draft the kitchen section"
			ran := filepath.Join(resolvedTempDir(t), "ran")
			agent := filepath.Join(resolvedTempDir(t), "agent")
			mustWrite(t, agent, "#!/bin/sh\ntouch "+ran+"\n", 0o700)
			config := restserver.RemoteWorkerConfig{ProjectsFolder: root, CommitName: folderCommitName, CommitEmail: folderCommitEmail, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "pi", Executable: agent}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
			if err := runRemoteWorkerAttempt(t.Context(), config, client, claim); err != nil {
				t.Fatal(err)
			}
			if controller.finished.Status != restjobs.StatusFailed || controller.finished.Evidence.Failure != restjobs.FailureStart {
				t.Errorf("finished %+v, want a failure at the start", controller.finished)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the agent ran")
			}
			if folderSnapshot(t, root) != before || gitOutput(t, filepath.Join(root, alias), "show-ref") != refs {
				t.Error("the projects folder changed")
			}
		})
	}
}

// The dashboard's folder actions never set up, apply to or undo in an old folder notebook.
func TestFolderActionsNeverChangeAFolderNotebook(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	before := folderSnapshot(t, root)
	for _, kind := range []string{"setup", "apply", "undo"} {
		_, err := runFolderAction(t.Context(), root, folderActionDelivery{ID: kind, Kind: kind, Name: notebook, ShortID: "ab12cd34", ConfirmedBranch: "main"})
		if !errors.Is(err, projectsfolder.ErrFolderNotebook) {
			t.Errorf("%s: %v, want %v", kind, err, projectsfolder.ErrFolderNotebook)
		}
	}
	if folderSnapshot(t, root) != before {
		t.Error("the projects folder changed")
	}
}

// Notebook metadata that cannot be read counts as a notebook, so the claim is never run.
func TestUnreadableNotebookMetadataIsNeverRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	root, _, plain := notebookTestFolder(t)
	marker := filepath.Join(root, plain, ".factory")
	mustWrite(t, filepath.Join(marker, "notebook.json"), `{"kind":"notebook","title":"Site","template":"blank","version":1}`, 0o644)
	if err := os.Chmod(marker, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(marker, 0o755) })
	if !folderNotebook(root, plain) {
		t.Fatal("unreadable notebook metadata was taken for a plain project")
	}
	if folderNotebook(root, "missing") {
		t.Fatal("a missing folder was taken for a notebook")
	}
}

func TestPlainProjectWithCheckPresetStillRunsChecks(t *testing.T) {
	root, _, plain := notebookTestFolder(t)
	finished := runFolderTestJob(t, root, plain, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, restjobs.ProjectChecksWebsite, &notebookPromptRunner{}, resolvedTempDir(t))
	if len(finished.Evidence.Checks) != 1 || finished.Evidence.Checks[0].Name != restjobs.VerificationCheckWebsite || finished.Evidence.Checks[0].Outcome == restjobs.VerificationNotCompleted {
		t.Fatalf("plain project checks = %+v, want the website check to run", finished.Evidence.Checks)
	}
	if containsLimitation(finished.Evidence.Limitations, restjobs.LimitationNotebookChecksSkipped) {
		t.Fatalf("plain project recorded the notebook reason: %v", finished.Evidence.Limitations)
	}
}

func TestLookalikeProjectIsNotTreatedAsNotebook(t *testing.T) {
	root, _, plain := notebookTestFolder(t)
	project := filepath.Join(root, plain)
	if err := os.MkdirAll(filepath.Join(project, ".factory"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Notebook-looking, but the metadata names the wrong kind and version.
	if err := os.WriteFile(filepath.Join(project, ".factory", "notebook.json"), []byte(`{"kind":"notebook","title":"Fake","version":2}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	folderTestGit(t, project, "add", "--all")
	folderTestGit(t, project, "commit", "-q", "-m", "Looks like a notebook")
	if folderNotebook(root, plain) {
		t.Fatal("a project with malformed notebook metadata was treated as a notebook")
	}
	runner := &notebookPromptRunner{}
	finished := runFolderTestJob(t, root, plain, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, restjobs.ProjectChecksWebsite, runner, resolvedTempDir(t))
	if runner.prompts[0] != "Draft the kitchen section" {
		t.Fatalf("lookalike prompt changed:\n%s", runner.prompts[0])
	}
	if len(finished.Evidence.Checks) != 1 || finished.Evidence.Checks[0].Name != restjobs.VerificationCheckWebsite {
		t.Fatalf("lookalike project skipped its checks: %+v", finished.Evidence.Checks)
	}
}

func TestNotebookDetectionReadsOnlyTheProjectMetadata(t *testing.T) {
	root, notebook, plain := notebookTestFolder(t)
	if !folderNotebook(root, notebook) {
		t.Fatal("a ready notebook was not detected")
	}
	if folderNotebook(root, plain) {
		t.Fatal("a plain project was detected as a notebook")
	}
	if folderNotebook(root, "missing") || folderNotebook(filepath.Join(root, "absent"), notebook) {
		t.Fatal("a missing project or folder was detected as a notebook")
	}
}

func TestOrdinaryRepositoryJobPromptIsUnchanged(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initE2ERepository(t, root)
	runner := &notebookPromptRunner{}
	controller := &folderTestController{}
	recorder := httptest.NewServer(controller)
	defer recorder.Close()
	client := &remoteWorkerClient{baseURL: recorder.URL, client: recorder.Client(), secret: "test-secret"}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: notebookTestJobID}, Attempt: remoteWorkerAttempt{JobID: notebookTestJobID, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
	claim.Job.Request.Repository = "widget"
	claim.Job.Request.Task = "refactor the parser"
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config := restserver.RemoteWorkerConfig{CommitName: "Human Operator", CommitEmail: "human@example.test", Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 4096}}
	if err := runRemoteHarnessAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, runner, root, resolvedTempDir(t), client.publisher, ""); err != nil {
		t.Fatal(err)
	}
	if len(runner.prompts) != 1 || runner.prompts[0] != "refactor the parser" {
		t.Fatalf("repository job prompt = %q, want the task unchanged", runner.prompts)
	}
}
