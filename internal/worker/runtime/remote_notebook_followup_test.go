package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// followupTestJobID is the follow-up's ID in these tests.
const followupTestJobID = "0000000b-0000-4000-8000-000000000012"

// followupClaim is a follow-up in a notebook thread, second in its Thread, that builds on previous.
func followupClaim(jobID, notebook, previous, request string) remoteWorkerClaim {
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: notebook}, NotebookFollowup: &remoteWorkerNotebookFollowup{Previous: previous}, Job: remoteWorkerJob{ID: jobID, ThreadID: notebookTestJobID, ThreadPosition: 2}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository = notebook
	claim.Job.Request.Task = request
	return claim
}

// A follow-up claim that names no valid earlier job, or no folder project, is refused before it runs.
func TestNotebookFollowupClaimIsCheckedBeforeItRuns(t *testing.T) {
	client := &remoteWorkerClient{folderProjects: true, workerID: "folder-worker", bootID: "folder-boot"}
	valid := followupClaim(followupTestJobID, "renovation-plan", notebookTestJobID, "Add more")
	if _, err := client.validateClaim(&valid); err != nil {
		t.Fatalf("valid follow-up refused: %v", err)
	}
	badPrevious := followupClaim(followupTestJobID, "renovation-plan", "not-a-job", "Add more")
	if _, err := client.validateClaim(&badPrevious); err == nil {
		t.Fatal("follow-up naming a bad earlier job was accepted")
	}
	noFolder := followupClaim(followupTestJobID, "renovation-plan", notebookTestJobID, "Add more")
	noFolder.FolderProject = nil
	if _, err := client.validateClaim(&noFolder); err == nil {
		t.Fatal("follow-up without a folder project was accepted")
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

func TestAgentCommentIsInThePrompt(t *testing.T) {
	root, _, site := notebookTestFolder(t)
	runner := &promptRunner{}
	claim := notesClaim(site, 1)
	claim.Job.Comments = &restjobs.TicketComments{Notes: []restjobs.PromptComment{{Author: "Product (agent, for Writer)", Role: "agent", Body: "Check dates"}}}
	claim.AgentPrompt = "Choose by name"
	runNotesClaim(t, root, resolvedTempDir(t), claim, runner)
	if !strings.Contains(runner.prompt, "Check dates") || !strings.Contains(runner.prompt, claim.AgentPrompt) {
		t.Fatal("hand-off missing")
	}
}
