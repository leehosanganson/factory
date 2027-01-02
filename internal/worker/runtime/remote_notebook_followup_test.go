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

// followupRunner records what a follow-up's agent sees in its workspace and prompt.
type followupRunner struct {
	prompt, welcome, previous string
	resume                    bool
}

func (r *followupRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	r.prompt, r.resume = task.Prompt, task.Resume
	welcome, err := os.ReadFile(filepath.Join(task.WorkDir, "pages", "welcome.md"))
	if err != nil {
		return harness.Reply{}, err
	}
	r.welcome = string(welcome)
	if patch, err := os.ReadFile(filepath.Join(task.WorkDir, projectsfolder.FollowupDirName, "previous.diff")); err == nil {
		r.previous = string(patch)
	}
	if err := os.WriteFile(filepath.Join(task.WorkDir, "pages", "followup.md"), []byte("# Follow-up\n"), 0o600); err != nil {
		return harness.Reply{}, err
	}
	return harness.Reply{Text: "done"}, nil
}

// followupClaim is a follow-up in a notebook thread, second in its Thread, that builds on previous.
func followupClaim(jobID, notebook, previous, request string) remoteWorkerClaim {
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: notebook}, NotebookFollowup: &remoteWorkerNotebookFollowup{Previous: previous}, Job: remoteWorkerJob{ID: jobID, ThreadID: notebookTestJobID, ThreadPosition: 2}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository = notebook
	claim.Job.Request.Task = request
	return claim
}

// A follow-up starts from the notebook's current version in its own workspace, never from the
// retained thread workspace, and gets the earlier change as a patch.
func TestNotebookFollowupStartsFromTheCurrentNotebookInItsOwnWorkspace(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	first := &pageRunner{path: "pages/welcome.md", content: "# Welcome\n\nfirst\n"}
	if finished := runFolderTestJob(t, root, notebook, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, "", first, resolvedTempDir(t)); finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("first job status = %s", finished.Status)
	}
	ctx := context.Background()
	folder, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	welcome, _, err := folder.ReadPage(ctx, notebook, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, notebook, "pages/welcome.md", "# Welcome\n\nfrom you\n", welcome.Hash, projectsfolder.ActorYou, "Edit welcome"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, notebook)
	head := gitOutput(t, dir, "rev-parse", "HEAD")

	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
	runner := &followupRunner{}
	const request = "Add a follow-up page"
	claim := followupClaim(notebookCombineTestJobID, notebook, notebookTestJobID, request)
	claim.AgentPrompt = "\n\nSuccess criteria\nopen item \"Add a page\"\nFACTORY-CRITERIA-example"
	finished := runFolderTestClaim(t, root, client, controller, claim, restserver.RemoteWorkerConfig{}, runner, resolvedTempDir(t))
	if !strings.Contains(runner.prompt, claim.AgentPrompt) || gitOutput(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("the agent should see the criteria while its changes wait for approval")
	}
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("follow-up status = %s", finished.Status)
	}
	if runner.resume {
		t.Fatal("follow-up resumed the retained thread workspace")
	}
	if runner.welcome != "# Welcome\n\nfrom you\n" {
		t.Fatalf("follow-up started from welcome = %q, want the notebook's current version", runner.welcome)
	}
	if !strings.Contains(runner.previous, "+first") {
		t.Fatalf("earlier change patch = %q", runner.previous)
	}
	if !strings.Contains(runner.prompt, ".factory-followup/previous.diff") || !strings.Contains(runner.prompt, request) {
		t.Fatalf("prompt = %q", runner.prompt)
	}
	branch := "refs/heads/factory/" + notebookCombineTestJobID[:8]
	if parent := gitOutput(t, dir, "rev-parse", branch+"^"); parent != head {
		t.Fatalf("follow-up result is based on %s, want the notebook's current version %s", parent, head)
	}
	if tree := gitOutput(t, dir, "ls-tree", "-r", "--name-only", branch); strings.Contains(tree, projectsfolder.FollowupDirName) {
		t.Fatalf("helper file was committed: %s", tree)
	}
}

// A follow-up claim that names no valid earlier job, or no folder project, is refused before it runs.
func TestNotebookFollowupClaimIsCheckedBeforeItRuns(t *testing.T) {
	client := &remoteWorkerClient{folderProjects: true, workerID: "folder-worker", bootID: "folder-boot"}
	valid := followupClaim(notebookCombineTestJobID, "renovation-plan", notebookTestJobID, "Add more")
	if _, err := client.validateClaim(&valid); err != nil {
		t.Fatalf("valid follow-up refused: %v", err)
	}
	badPrevious := followupClaim(notebookCombineTestJobID, "renovation-plan", "not-a-job", "Add more")
	if _, err := client.validateClaim(&badPrevious); err == nil {
		t.Fatal("follow-up naming a bad earlier job was accepted")
	}
	noFolder := followupClaim(notebookCombineTestJobID, "renovation-plan", notebookTestJobID, "Add more")
	noFolder.FolderProject = nil
	if _, err := client.validateClaim(&noFolder); err == nil {
		t.Fatal("follow-up without a folder project was accepted")
	}
}

// A follow-up whose earlier change was discarded runs as a fresh start: no patch is carried over, and the
// prompt says the earlier change is no longer waiting, instead of failing the job.
func TestNotebookFollowupStartsFreshWhenTheEarlierChangeIsDiscarded(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	first := &pageRunner{path: "pages/welcome.md", content: "# Welcome\n\nfirst\n"}
	if finished := runFolderTestJob(t, root, notebook, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, "", first, resolvedTempDir(t)); finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("first job status = %s", finished.Status)
	}
	dir := filepath.Join(root, notebook)
	gitOutput(t, dir, "update-ref", "-d", "refs/heads/factory/"+notebookTestJobID[:8])

	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
	runner := &followupRunner{}
	const request = "Add a follow-up page"
	finished := runFolderTestClaim(t, root, client, controller, followupClaim(notebookCombineTestJobID, notebook, notebookTestJobID, request), restserver.RemoteWorkerConfig{}, runner, resolvedTempDir(t))
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("follow-up status = %s, want a fresh start to succeed", finished.Status)
	}
	if runner.previous != "" {
		t.Fatalf("a discarded change was carried over: %q", runner.previous)
	}
	if !strings.Contains(runner.prompt, request) || !strings.Contains(runner.prompt, "no longer waiting") || strings.Contains(runner.prompt, projectsfolder.FollowupDirName) {
		t.Fatalf("prompt = %q, want the fresh-start note and the request", runner.prompt)
	}
}

// promptRunner records the prompt an agent is given and changes nothing.
type promptRunner struct{ prompt string }

func (r *promptRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	r.prompt = task.Prompt
	return harness.Reply{Text: "done"}, nil
}

func TestPostgresFirstClaimAfterCancelStartsFresh(t *testing.T) {
	store := postgresWorkerStores(t)()
	root, _, site := notebookTestFolder(t)
	ticket, _, err := store.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: site, Task: "Draft", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	assign := func(key string) string {
		result, err := store.AssignThreadAgentAs(ticket.Thread.ID, key, "alice", false, restjobs.AgentAutomatic, true)
		if err != nil || result.Job == nil {
			t.Fatal(err)
		}
		return result.Job.ID
	}
	if _, err := store.Cancel(assign("first")); err != nil {
		t.Fatal(err)
	}
	assign("second")
	claim, err := store.ClaimRemoteAttempt(t.Context(), "claim", "worker", "boot", []string{site}, true)
	if err != nil {
		t.Fatal(err)
	}
	runner := &promptRunner{}
	if claim.ThreadPosition != 2 || claim.PriorWork {
		t.Fatalf("canceled first job: position %d, prior work %t", claim.ThreadPosition, claim.PriorWork)
	}
	wire := notesClaim(site, claim.ThreadPosition)
	wire.Job.ID, wire.Attempt.JobID, wire.Job.ThreadID = claim.Job.ID, claim.Job.ID, claim.ThreadID
	wire.PriorWork = &claim.PriorWork
	finish := runNotesClaim(t, root, resolvedTempDir(t), wire, runner)
	if finish.Status != restjobs.StatusSucceeded || runner.prompt == "" {
		t.Fatalf("second run: %s", finish.Status)
	}
}

func TestNotebookAgentComment(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	runner := &promptRunner{}
	claim := notesClaim(notebook, 1)
	claim.Job.Comments = &restjobs.TicketComments{Notes: []restjobs.PromptComment{{Author: "Product (agent, for Writer)", Role: "agent", Body: "Check dates"}}}
	claim.AgentPrompt = "Choose by name"
	runNotesClaim(t, root, resolvedTempDir(t), claim, runner)
	if !strings.Contains(runner.prompt, "Check dates") || !strings.Contains(runner.prompt, claim.AgentPrompt) {
		t.Fatal("hand-off missing")
	}
}

// A notebook agent can read comments but cannot ask a question in the notebook.
func TestNotebookHandOffPromptHasNoAskInstruction(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	runner := &promptRunner{}
	finished := runFolderTestJob(t, root, notebook, notebookCombineTestJobID, notebookTestJobID, 1, restserver.RemoteWorkerConfig{}, "", runner, resolvedTempDir(t))
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("hand-off status = %s", finished.Status)
	}
	if want := notebookTaskPrompt(notebookCombineTestJobID, "Draft the kitchen section", nil); runner.prompt != want {
		t.Fatalf("prompt = %q, want the notebook preamble and request only", runner.prompt)
	}
}
