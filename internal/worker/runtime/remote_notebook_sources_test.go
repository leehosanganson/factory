package runtime

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// sourceRunner records the prompts the agent is given.
type sourceRunner struct {
	prompts []string
}

func (r *sourceRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	r.prompts = append(r.prompts, task.Prompt)
	return harness.Reply{Text: "done"}, nil
}

// Only a run on notes has sources or web research. Any other run with them fails before its agent runs.
func TestSourcesOnAPlainProjectFailTheJob(t *testing.T) {
	root, _, plain := notebookTestFolder(t)
	for name, research := range map[string]bool{"sources": false, "web research": true} {
		controller := &folderTestController{}
		server := httptest.NewServer(controller)
		client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
		claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: plain}, Job: remoteWorkerJob{ID: notebookTestJobID, ThreadID: notebookTestThreadID, ThreadPosition: 1}, Attempt: remoteWorkerAttempt{JobID: notebookTestJobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
		claim.Job.Request.Repository, claim.Job.Request.Task = plain, "Summarise the paper"
		if research {
			claim.Job.Request.WebResearch = true
		} else {
			claim.Job.Request.Sources = []string{"paper.pdf"}
		}
		runner := &sourceRunner{}
		finished := runFolderTestClaim(t, root, client, controller, claim, restserver.RemoteWorkerConfig{}, runner, resolvedTempDir(t))
		server.Close()
		if finished.Status != restjobs.StatusFailed || len(runner.prompts) != 0 {
			t.Errorf("%s: status = %s, prompts = %d; want failed before the agent ran", name, finished.Status, len(runner.prompts))
		}
	}
}

func TestNotebookPromptWithoutSourcesIsUnchanged(t *testing.T) {
	if strings.Contains(notebookTaskPrompt(notebookTestJobID, "x", nil), projectsfolder.SourcesWorkDirName) {
		t.Fatal("a hand-off without sources mentions the sources folder")
	}
}
