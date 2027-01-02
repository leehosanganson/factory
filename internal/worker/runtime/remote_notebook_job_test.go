package runtime

import (
	"context"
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

// notebookTestFolder returns a projects folder holding one notebook and one
// plain versioned project, both ready.
func notebookTestFolder(t *testing.T) (string, string, string) {
	t.Helper()
	root := resolvedTempDir(t)
	folder, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	notebook, err := folder.NewNotebook(context.Background(), "Renovation plan", "blank")
	if err != nil {
		t.Fatal(err)
	}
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

func TestNotebookJobPromptCarriesPreambleAndShortID(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	runner := &notebookPromptRunner{}
	finished := runFolderTestJob(t, root, notebook, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, "", runner, resolvedTempDir(t))
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", finished.Status)
	}
	if len(runner.prompts) != 1 {
		t.Fatalf("prompts = %d, want 1", len(runner.prompts))
	}
	prompt := runner.prompts[0]
	if prompt != notebookTaskPrompt(notebookTestJobID, "Draft the kitchen section", nil) {
		t.Fatalf("prompt is not the notebook preamble plus the task:\n%s", prompt)
	}
	if !strings.Contains(prompt, "pages/0000000a-<short-name>.md") || !strings.Contains(prompt, "at most 60 characters") {
		t.Fatalf("preamble omits the page-name rule:\n%s", prompt)
	}
	if !strings.HasSuffix(prompt, "Draft the kitchen section") {
		t.Fatalf("prompt does not end with the person's request:\n%s", prompt)
	}
}

func TestNotebookFollowUpKeepsPreamble(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	runner := &notebookPromptRunner{}
	results := resolvedTempDir(t)
	first := runFolderTestJob(t, root, notebook, notebookTestJobID, notebookTestThreadID, 1, restserver.RemoteWorkerConfig{}, "", runner, results)
	second := runFolderTestJob(t, root, notebook, "0000000b-0000-4000-8000-000000000013", notebookTestThreadID, 2, restserver.RemoteWorkerConfig{}, "", runner, results)
	if len(runner.prompts) != 2 {
		t.Fatalf("statuses = %s, %s; prompts = %d, want 2", first.Status, second.Status, len(runner.prompts))
	}
	if !strings.Contains(runner.prompts[1], "You are a colleague working in this person's notebook.") || !strings.Contains(runner.prompts[1], "pages/0000000b-<short-name>.md") {
		t.Fatalf("follow-up prompt lost the notebook preamble or used the wrong job short ID:\n%s", runner.prompts[1])
	}
}

func TestNotebookJobSkipsChecksWithReason(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	config := restserver.RemoteWorkerConfig{VerificationChecks: [][]string{{"false"}}}
	finished := runFolderTestJob(t, root, notebook, notebookTestJobID, "", 0, config, restjobs.ProjectChecksWebsite, &notebookPromptRunner{}, resolvedTempDir(t))
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded: checks must not run", finished.Status)
	}
	if len(finished.Evidence.Checks) != 0 {
		t.Fatalf("notebook recorded checks: %+v", finished.Evidence.Checks)
	}
	if !containsLimitation(finished.Evidence.Limitations, restjobs.LimitationNotebookChecksSkipped) {
		t.Fatalf("limitations = %v, want the notebook skip reason", finished.Evidence.Limitations)
	}
	for _, limitation := range finished.Evidence.Limitations {
		if limitation == restjobs.LimitationNoProjectChecksFound || limitation == restjobs.LimitationNoChecksConfigured || limitation == skippedUnchanged {
			t.Fatalf("notebook reported a missing check run: %v", finished.Evidence.Limitations)
		}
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
	if notebookFolderProject(root, plain) {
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
	if !notebookFolderProject(root, notebook) {
		t.Fatal("a ready notebook was not detected")
	}
	if notebookFolderProject(root, plain) {
		t.Fatal("a plain project was detected as a notebook")
	}
	if notebookFolderProject(root, "missing") || notebookFolderProject(filepath.Join(root, "absent"), notebook) {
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
