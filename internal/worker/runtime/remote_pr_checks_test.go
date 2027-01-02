package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// pagesRunner writes two linked HTML pages into the worktree, as an agent
// would when it builds a small website.
type pagesRunner struct{}

func (pagesRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	pages := map[string]string{
		"index.html": `<html><body><a href="about.html">About</a></body></html>`,
		"about.html": `<html><body><p>About</p></body></html>`,
	}
	for name, body := range pages {
		if err := os.WriteFile(filepath.Join(task.WorkDir, name), []byte(body), 0o600); err != nil {
			return harness.Reply{}, err
		}
	}
	return harness.Reply{Text: "built the pages"}, nil
}

// runPullRequestChecks runs one publishing harness attempt with the given
// project checks preset and returns the pull request the Worker opened.
func runPullRequestChecks(t *testing.T, preset string, runner harness.Runner) restprovider.PublishRequest {
	t.Helper()
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("site\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "README.md"}, {"commit", "-q", "-m", "readme"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if filepath.Base(r.URL.Path) == "provider-intent" {
			_, _ = w.Write([]byte(`{"status":"recorded"}`))
			return
		}
		var finished remoteWorkerFinish
		_ = json.NewDecoder(r.Body).Decode(&finished)
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	t.Cleanup(server.Close)
	publisher := &remotePublisherFake{}
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: publisher}
	claim := remoteWorkerClaim{ChecksPreset: preset, Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000003"}, Attempt: remoteWorkerAttempt{JobID: "00000000-0000-4000-8000-000000000003", Generation: 1, OwnerToken: strings.Repeat("cc", 32), WorkerID: "worker-a", BootID: "boot-a"}}
	claim.Job.Request.Repository = "widget"
	claim.Job.Request.Task = "build the pages"
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config := restserver.RemoteWorkerConfig{CommitName: "Human Operator", CommitEmail: "human@example.test", Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
	if err := runRemoteHarnessAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, runner, root, resolvedTempDir(t), client.publisher, ""); err != nil {
		t.Fatal(err)
	}
	if publisher.calls != 1 {
		t.Fatalf("publication calls = %d, want 1", publisher.calls)
	}
	return publisher.last
}

func TestWebsiteCheckPullRequestNamesTheCheck(t *testing.T) {
	got := runPullRequestChecks(t, restjobs.ProjectChecksWebsite, pagesRunner{})
	if !strings.Contains(got.Summary, "- ✅ `Website pages and links (2 pages)` passed\n") {
		t.Fatalf("pull request does not name the website check:\n%s", got.Summary)
	}
	if strings.Contains(got.Summary, "`` ") || strings.Contains(got.Summary, "Test the change yourself") {
		t.Fatalf("pull request has an empty check name or a no-check line:\n%s", got.Summary)
	}
}

func TestCheckItMyselfPullRequestSaysTheOwnerChoseIt(t *testing.T) {
	got := runPullRequestChecks(t, restjobs.ProjectChecksNone, pagesRunner{})
	if !strings.Contains(got.Summary, "## Checks\n\nThe project owner chose to check this change themselves. Test the change yourself before merging.\n") {
		t.Fatalf("pull request does not explain the owner's choice:\n%s", got.Summary)
	}
	if strings.Contains(got.Summary, "configured") || strings.Contains(got.Summary, "No checks are set up") {
		t.Fatalf("pull request blames configuration for a deliberate choice:\n%s", got.Summary)
	}
}

func TestWebsitePresetWithoutPagesSaysNoWebPagesWereFound(t *testing.T) {
	got := runPullRequestChecks(t, restjobs.ProjectChecksWebsite, remoteFileRunner{})
	if !strings.Contains(got.Summary, "## Checks\n\nFactory found no web pages (.html files) to check. Test the change yourself before merging.\n") {
		t.Fatalf("pull request does not explain the missing pages:\n%s", got.Summary)
	}
}
