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

// notebookCombineTestJobID is the combine job's ID in these tests. Its short ID names its branch.
const notebookCombineTestJobID = "0000000b-0000-4000-8000-000000000012"

// pageRunner writes one page in the job's workspace and records the helper files it found there.
type pageRunner struct {
	path, content string
	prompts       []string
	helpers       map[string]string
}

func (r *pageRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	r.prompts = append(r.prompts, task.Prompt)
	r.helpers = map[string]string{}
	entries, err := os.ReadDir(filepath.Join(task.WorkDir, projectsfolder.CombineDirName))
	if err != nil && !os.IsNotExist(err) {
		return harness.Reply{}, err
	}
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(task.WorkDir, projectsfolder.CombineDirName, entry.Name()))
		if err != nil {
			return harness.Reply{}, err
		}
		r.helpers[entry.Name()] = string(content)
	}
	if r.path != "" {
		target := filepath.Join(task.WorkDir, filepath.FromSlash(r.path))
		if err := os.WriteFile(target, []byte(r.content), 0o600); err != nil {
			return harness.Reply{}, err
		}
	}
	return harness.Reply{Text: "done"}, nil
}

// clashingNotebook returns a folder whose notebook has a result that changes pages/welcome.md,
// and a notebook edit to the same page made after that result.
func clashingNotebook(t *testing.T) (string, string) {
	t.Helper()
	root, notebook, _ := notebookTestFolder(t)
	original := &pageRunner{path: "pages/welcome.md", content: "# Welcome\n\nfrom the job\n"}
	finished := runFolderTestJob(t, root, notebook, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, "", original, resolvedTempDir(t))
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("original job status = %s", finished.Status)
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
	return root, notebook
}

// combineClaim is a combine claim for the notebook that names the original job's result.
func combineClaim(jobID, notebook, original, request string) remoteWorkerClaim {
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: notebook}, NotebookCombine: &remoteWorkerNotebookCombine{Result: original, Request: request}, Job: remoteWorkerJob{ID: jobID}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository = notebook
	claim.Job.Request.Task = request
	return claim
}

// runCombineTestJob runs a combine claim against notebook in root and returns the Controller's finish.
func runCombineTestJob(t *testing.T, root, notebook, jobID, original, request string, runner harness.Runner) remoteWorkerFinish {
	t.Helper()
	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
	return runFolderTestClaim(t, root, client, controller, combineClaim(jobID, notebook, original, request), restserver.RemoteWorkerConfig{}, runner, resolvedTempDir(t))
}

func TestNotebookCombineJobWritesHelpersAndCommitsOnlyTheCombinedPage(t *testing.T) {
	root, notebook := clashingNotebook(t)
	runner := &pageRunner{path: "pages/welcome.md", content: "# Welcome\n\nboth\n"}
	finished := runCombineTestJob(t, root, notebook, notebookCombineTestJobID, notebookTestJobID, "Draft the kitchen section", runner)
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("combine job status = %s", finished.Status)
	}
	if len(runner.prompts) != 1 || !strings.Contains(runner.prompts[0], projectsfolder.CombineDirName+"/") || !strings.HasSuffix(runner.prompts[0], "Draft the kitchen section") {
		t.Fatalf("prompt = %q", runner.prompts)
	}
	wantHelpers := map[string]string{"welcome.yours.md": "# Welcome\n\nfrom you\n", "welcome.factory.md": "# Welcome\n\nfrom the job\n", "request.md": "Draft the kitchen section"}
	for file, content := range wantHelpers {
		if runner.helpers[file] != content {
			t.Fatalf("helper %s = %q, want %q (helpers %v)", file, runner.helpers[file], content, runner.helpers)
		}
	}
	dir := filepath.Join(root, notebook)
	branch := "refs/heads/factory/" + notebookCombineTestJobID[:8]
	if got := gitOutput(t, dir, "show", branch+":pages/welcome.md"); got != "# Welcome\n\nboth\n" {
		t.Fatalf("combined page = %q", got)
	}
	if tree := gitOutput(t, dir, "ls-tree", "-r", "--name-only", branch); strings.Contains(tree, projectsfolder.CombineDirName) {
		t.Fatalf("helper files were committed: %s", tree)
	}
}

func TestNotebookCombineClaimIsCheckedBeforeItRuns(t *testing.T) {
	client := &remoteWorkerClient{folderProjects: true, workerID: "folder-worker", bootID: "folder-boot"}
	cases := []struct {
		name  string
		claim func() remoteWorkerClaim
		ok    bool
	}{
		{"valid", func() remoteWorkerClaim {
			return combineClaim(notebookCombineTestJobID, "renovation-plan", notebookTestJobID, "Draft the kitchen section")
		}, true},
		{"without a folder project", func() remoteWorkerClaim {
			claim := combineClaim(notebookCombineTestJobID, "renovation-plan", notebookTestJobID, "Draft")
			claim.FolderProject = nil
			return claim
		}, false},
		{"result is not a job ID", func() remoteWorkerClaim {
			return combineClaim(notebookCombineTestJobID, "renovation-plan", "not-a-job", "Draft")
		}, false},
		{"empty request", func() remoteWorkerClaim {
			return combineClaim(notebookCombineTestJobID, "renovation-plan", notebookTestJobID, "")
		}, false},
	}
	for _, tc := range cases {
		claim := tc.claim()
		_, err := client.validateClaim(&claim)
		if (err == nil) != tc.ok {
			t.Fatalf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestNotebookCombineCheckAnswersWhetherTheResultClashes(t *testing.T) {
	ctx := context.Background()
	short := notebookTestJobID[:8]

	root, notebook := clashingNotebook(t)
	checked := deliverNow(ctx, root, notebookCallFor(t, "k1", "combine_check", notebook, map[string]string{"short_id": short}))
	if !checked.OK {
		t.Fatalf("clashing check = %+v", checked)
	}

	root, notebook, _ = notebookTestFolder(t)
	extra := &pageRunner{path: "pages/" + short + "-extra.md", content: "# Extra\n"}
	if finished := runFolderTestJob(t, root, notebook, notebookTestJobID, "", 0, restserver.RemoteWorkerConfig{}, "", extra, resolvedTempDir(t)); finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("original job status = %s", finished.Status)
	}
	clean := deliverNow(ctx, root, notebookCallFor(t, "k2", "combine_check", notebook, map[string]string{"short_id": short}))
	if clean.OK || clean.Code != "no_clash" || clean.Message != projectsfolder.ErrNoClash.Error() {
		t.Fatalf("no clash check = %+v", clean)
	}
}

func TestNotebookCombinePromptNamesTheHelperFiles(t *testing.T) {
	prompt := notebookCombinePrompt("Draft the kitchen section")
	for _, want := range []string{projectsfolder.CombineDirName + "/", "<page>.before.md", "request.md", "pages/<page>.md", "Draft the kitchen section"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lacks %q: %s", want, prompt)
		}
	}
}
